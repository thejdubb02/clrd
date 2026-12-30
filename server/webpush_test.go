package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// TestPushEncryptRFC8291 is the worked example of RFC 8291 section 5.
func TestPushEncryptRFC8291(t *testing.T) {
	d := func(s string) []byte {
		b, err := b64.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	as, err := ecdh.P256().NewPrivateKey(d("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := encryptPush([]byte("When I grow up, I want to be a watermelon"),
		d("BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"),
		d("BTBZMqHH6r4Tts7J_aSIgg"), as, d("DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	want := d("DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml" +
		"mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT" +
		"pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN")
	if !bytes.Equal(got, want) {
		t.Fatalf("body\n got %s\nwant %s", b64.EncodeToString(got), b64.EncodeToString(want))
	}
}

// decryptPush is the browser's side of encryptPush.
func decryptPush(t *testing.T, body []byte, ua *ecdh.PrivateKey, auth []byte) []byte {
	t.Helper()
	salt, n := body[:16], int(body[20])
	asPub := body[21 : 21+n]
	as, err := ecdh.P256().NewPublicKey(asPub)
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := ua.ECDH(as)
	ikm, _ := hkdf.Key(sha256.New, secret, auth, "WebPush: info\x00"+string(ua.PublicKey().Bytes())+string(asPub), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+n:], nil)
	if err != nil || len(plain) == 0 || plain[len(plain)-1] != 2 {
		t.Fatalf("decrypt: %v %q", err, plain)
	}
	return plain[:len(plain)-1]
}

type gotPush struct {
	h    http.Header
	body []byte
}

func TestWebPush(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()
	got := make(chan gotPush, 10)
	status := 201
	svc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- gotPush{r.Header.Clone(), b}
		w.WriteHeader(status)
	}))
	defer svc.Close()

	phone := mkToken(t, s, "phone", []string{ScopeRead}, []string{"alerts"})
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)

	// The real client never reaches a loopback push service.
	target := pushTarget{endpoint: svc.URL, p256dh: b64.EncodeToString(ua.PublicKey().Bytes()), auth: b64.EncodeToString(auth)}
	if _, err := s.push(ctx, target, []byte("{}"), &Notification{ID: "x"}); !errors.Is(err, errBlocked) {
		t.Fatalf("loopback endpoint: %v", err)
	}
	s.pushHTTP = svc.Client()
	sub := map[string]any{"endpoint": svc.URL + "/sub/1", "keys": map[string]any{"p256dh": b64.EncodeToString(ua.PublicKey().Bytes()), "auth": b64.EncodeToString(auth)}}
	for _, bad := range []map[string]any{
		{"endpoint": "http://push.example/1", "keys": sub["keys"]},
		{"endpoint": sub["endpoint"], "keys": map[string]any{"p256dh": b64.EncodeToString(auth), "auth": b64.EncodeToString(auth)}},
		{"endpoint": sub["endpoint"], "keys": map[string]any{"p256dh": sub["keys"].(map[string]any)["p256dh"], "auth": b64.EncodeToString(auth[:15])}},
	} {
		if code, out := call(t, ts, "PUT", "/api/v1/push", phone, bad); code != 400 {
			t.Fatalf("bad subscription %v: %d %v", bad, code, out)
		}
	}
	ci := mkToken(t, s, "ci", []string{ScopePublish}, nil)
	if code, _ := call(t, ts, "PUT", "/api/v1/push", ci, sub); code != 403 {
		t.Fatalf("publish-only token subscribed: %d", code)
	}
	if code, _ := call(t, ts, "DELETE", "/api/v1/push", ci, nil); code != 403 {
		t.Fatalf("publish-only token unsubscribed: %d", code)
	}
	if code, out := call(t, ts, "PUT", "/api/v1/push", phone, sub); code != 204 {
		t.Fatalf("subscribe: %d %v", code, out)
	}
	code, info := call(t, ts, "GET", "/api/v1/push", phone, nil)
	if code != 200 || info["subscribed"] != true {
		t.Fatalf("get: %d %v", code, info)
	}

	// pushes runs the worker over what is queued and returns what arrived.
	pushes := func() []gotPush {
		t.Helper()
		for len(s.pushq) > 0 {
			s.sendPushes(ctx, <-s.pushq)
		}
		var out []gotPush
		for len(got) > 0 {
			out = append(out, <-got)
		}
		return out
	}
	publish := func(body map[string]any) map[string]any {
		t.Helper()
		code, n := call(t, ts, "POST", "/api/v1/notifications", admin, body)
		if code != 200 && code != 201 {
			t.Fatalf("publish: %d %v", code, n)
		}
		return n
	}
	pushes()

	n := publish(map[string]any{"topic": "alerts", "title": "Disk", "message": "full", "priority": 5})
	ps := pushes()
	if len(ps) != 1 {
		t.Fatalf("pushes: %d", len(ps))
	}
	p := ps[0]
	var m pushMsg
	if err := json.Unmarshal(decryptPush(t, p.body, ua, auth), &m); err != nil {
		t.Fatal(err)
	}
	if m.Type != EventCreated || m.ID != n["id"] || m.Title != "Disk" || m.Message != "full" || m.Topic != "alerts" {
		t.Fatalf("payload: %+v", m)
	}
	if p.h.Get("Content-Encoding") != "aes128gcm" || p.h.Get("TTL") == "" || p.h.Get("Urgency") != "high" || p.h.Get("Topic") != n["id"] {
		t.Fatalf("headers: %v", p.h)
	}
	// The VAPID token is signed by the key GET gives, for the service's origin.
	a, ok := strings.CutPrefix(p.h.Get("Authorization"), "vapid t=")
	jwt, k, ok2 := strings.Cut(a, ", k=")
	if !ok || !ok2 || k != info["public_key"] {
		t.Fatalf("authorization: %q", p.h.Get("Authorization"))
	}
	parts := strings.Split(jwt, ".")
	kb, _ := b64.DecodeString(k)
	x, y := elliptic.Unmarshal(elliptic.P256(), kb)
	sig, _ := b64.DecodeString(parts[2])
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(parts) != 3 || x == nil || len(sig) != 64 ||
		!ecdsa.Verify(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("vapid signature does not verify")
	}
	var claims map[string]any
	cb, _ := b64.DecodeString(parts[1])
	json.Unmarshal(cb, &claims)
	if claims["aud"] != svc.URL || claims["sub"] == "" {
		t.Fatalf("claims: %v", claims)
	}

	// The same rules as the inbox ringing: a topic it may not read, a send to
	// other devices, a silence and a scheduled send push nothing.
	publish(map[string]any{"topic": "secret", "message": "m"})
	publish(map[string]any{"topic": "alerts", "message": "m", "devices": []string{"admin"}})
	publish(map[string]any{"topic": "alerts", "message": "m", "snooze_until": time.Now().Add(time.Hour).Format(time.RFC3339)})
	_, sl := call(t, ts, "POST", "/api/v1/silences", admin, map[string]any{"topic": "alerts", "for": "1h"})
	publish(map[string]any{"topic": "alerts", "message": "m"})
	if ps := pushes(); len(ps) != 0 {
		t.Fatalf("pushed %d that should not ring", len(ps))
	}
	if code, _ := call(t, ts, "DELETE", "/api/v1/silences/"+sl["id"].(string), admin, nil); code != 204 && code != 200 {
		t.Fatalf("unsilence: %d", code)
	}

	// A message too big for one push is cut to fit, on a rune boundary.
	publish(map[string]any{"topic": "alerts", "title": "big", "message": strings.Repeat("é<", 3000)})
	ps = pushes()
	if len(ps) != 1 || len(ps[0].body) > 4096 {
		t.Fatalf("big push: %d", len(ps))
	}
	json.Unmarshal(decryptPush(t, ps[0].body, ua, auth), &m)
	if m.Title != "big" || m.Message == "" || !utf8.ValidString(m.Message) {
		t.Fatalf("big payload: title %q message %d bytes", m.Title, len(m.Message))
	}

	// Title-only topic (#1053): message body and unused metadata never leave the server,
	// and Title is always non-empty so pre-upgrade workers never fetch the full notification.
	call(t, ts, "PUT", "/api/v1/settings", admin, map[string]any{"topic_title_only": map[string]any{"alerts": true}})
	publish(map[string]any{"topic": "alerts", "title": "Secret alert", "message": "sensitive body", "tags": []string{"priv"}, "click": "https://secret.example"})
	ps = pushes()
	if len(ps) != 1 {
		t.Fatalf("title-only push: %d", len(ps))
	}
	m = pushMsg{}
	json.Unmarshal(decryptPush(t, ps[0].body, ua, auth), &m)
	if !m.TitleOnly || m.Title != "Secret alert" || m.Topic != "alerts" || m.Message != "" || len(m.Tags) != 0 || m.Click != "" {
		t.Fatalf("title-only payload leaked body or metadata: %+v", m)
	}
	// Untitled notification on a title-only topic sets Title to the topic name and omits body.
	publish(map[string]any{"topic": "alerts", "message": "only body"})
	ps = pushes()
	if len(ps) != 1 {
		t.Fatalf("title-only untitled push: %d", len(ps))
	}
	m = pushMsg{}
	json.Unmarshal(decryptPush(t, ps[0].body, ua, auth), &m)
	if !m.TitleOnly || m.Title != "alerts" || m.Topic != "alerts" || m.Message != "" {
		t.Fatalf("title-only untitled payload: %+v", m)
	}
	// Oversized titles (including JSON-escaped characters that expand past raw byte length)
	// must cut to a safe UTF-8 prefix and never fall back to the topic name (#1053).
	for _, longTitle := range []string{
		strings.Repeat("é", 4000),
		strings.Repeat("<", 1000),
		"prefix " + strings.Repeat("\"", 3000),
	} {
		publish(map[string]any{"topic": "alerts", "title": longTitle, "message": "secret"})
		ps = pushes()
		if len(ps) != 1 || len(ps[0].body) > 4096 {
			t.Fatalf("title-only oversized push: %d (len=%d)", len(ps), len(ps[0].body))
		}
		m = pushMsg{}
		json.Unmarshal(decryptPush(t, ps[0].body, ua, auth), &m)
		if !m.TitleOnly || m.Title == "" || m.Title == "alerts" || !strings.HasPrefix(longTitle, m.Title) || !utf8.ValidString(m.Title) || m.Message != "" {
			t.Fatalf("title-only oversized payload: title=%q (len=%d) valid=%v msg=%q", m.Title, len(m.Title), utf8.ValidString(m.Title), m.Message)
		}
	}
	call(t, ts, "PUT", "/api/v1/settings", admin, map[string]any{"topic_title_only": map[string]any{"alerts": false}})

	// A 500 records a Web Push failure for delivery health (#661), while a 410
	// drops the stale subscription without counting as a failure.
	status = 500
	publish(map[string]any{"topic": "alerts", "message": "m"})
	if len(pushes()) != 1 {
		t.Fatal("no push before the 500")
	}
	var fails int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM push_failures WHERE topic = 'alerts'`).Scan(&fails); err != nil || fails != 1 {
		t.Fatalf("push_failures after 500: %v %d, want 1", err, fails)
	}

	// A 410 drops the subscription.
	status = 410
	publish(map[string]any{"topic": "alerts", "message": "m"})
	if len(pushes()) != 1 {
		t.Fatal("no push before the 410")
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM push_failures WHERE topic = 'alerts'`).Scan(&fails); err != nil || fails != 1 {
		t.Fatalf("push_failures after 410: %v %d, want 1", err, fails)
	}
	if _, info := call(t, ts, "GET", "/api/v1/push", phone, nil); info["subscribed"] != false {
		t.Fatal("a 410 kept the subscription")
	}

	// DELETE and revoking the token both drop it.
	status = 201
	call(t, ts, "PUT", "/api/v1/push", phone, sub)
	// An expired token gets no pushes, though its row and subscription stay (#846).
	s.db.Exec(`UPDATE tokens SET expires_at = ? WHERE name = 'phone'`, ms(time.Now().Add(-time.Second)))
	publish(map[string]any{"topic": "alerts", "message": "m"})
	if len(pushes()) != 0 {
		t.Fatal("pushed to an expired token")
	}
	s.db.Exec(`UPDATE tokens SET expires_at = NULL WHERE name = 'phone'`)
	if code, _ := call(t, ts, "DELETE", "/api/v1/push", phone, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if _, info := call(t, ts, "GET", "/api/v1/push", phone, nil); info["subscribed"] != false {
		t.Fatal("DELETE kept the subscription")
	}
	call(t, ts, "PUT", "/api/v1/push", phone, sub)
	tok := s.lookupToken(ctx, phone)
	if err := s.DeleteToken(ctx, tok.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	s.db.QueryRow(`SELECT COUNT(*) FROM push_subs`).Scan(&left)
	if left != 0 {
		t.Fatalf("revoked token kept %d subscriptions", left)
	}
}

// TestWebPushHiddenWhileWaiting: a device that hides the card while its send
// waits for a slot gets no push (#777).
func TestWebPushHiddenWhileWaiting(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()
	arrived, release := make(chan string, 9), make(chan struct{})
	svc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- r.URL.Path
		<-release
		w.WriteHeader(201)
	}))
	defer svc.Close()
	var once sync.Once
	defer once.Do(func() { close(release) }) // before Close, which waits for the handlers
	s.pushHTTP = svc.Client()
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	waiting := map[string]string{} // endpoint path to token id, until its send starts
	for i := range 9 {             // eight fill every slot; the ninth waits
		tok := mkToken(t, s, fmt.Sprintf("p%d", i), []string{ScopeRead}, nil)
		sub := map[string]any{"endpoint": fmt.Sprintf("%s/sub/%d", svc.URL, i), "keys": map[string]any{"p256dh": b64.EncodeToString(ua.PublicKey().Bytes()), "auth": b64.EncodeToString(auth)}}
		if code, _ := call(t, ts, "PUT", "/api/v1/push", tok, sub); code != 204 {
			t.Fatalf("subscribe %d: %d", i, code)
		}
		waiting[fmt.Sprintf("/sub/%d", i)] = s.lookupToken(ctx, tok).ID
	}
	_, n := call(t, ts, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "alerts", "message": "m"})
	e := <-s.pushq
	done := make(chan struct{})
	go func() { s.sendPushes(ctx, e); close(done) }()
	for range 8 {
		select {
		case p := <-arrived:
			delete(waiting, p)
		case <-time.After(5 * time.Second):
			t.Fatal("eight sends did not start")
		}
	}
	for _, id := range waiting { // the one still waiting for a slot
		s.db.Exec(`INSERT INTO hidden (token_id, notification_id) VALUES (?, ?)`, id, n["id"])
	}
	once.Do(func() { close(release) })
	<-done
	if len(arrived) != 0 {
		t.Fatalf("pushed to %v after it hid the card", <-arrived)
	}
}

// TestWebPushEndpointOwner: a token that knows another owner's endpoint
// cannot take it over, but the owner and its own browsers can save it again (#866).
func TestWebPushEndpointOwner(t *testing.T) {
	s, ts, _ := newTest(t)
	ctx := context.Background()
	sub := func() map[string]any {
		ua, _ := ecdh.P256().GenerateKey(rand.Reader)
		auth := make([]byte, 16)
		rand.Read(auth)
		return map[string]any{"endpoint": "https://push.example/sub/a", "keys": map[string]any{"p256dh": b64.EncodeToString(ua.PublicKey().Bytes()), "auth": b64.EncodeToString(auth)}}
	}
	row := func() (tok, auth string) {
		t.Helper()
		if err := s.db.QueryRow(`SELECT token_id, auth FROM push_subs WHERE endpoint = 'https://push.example/sub/a'`).Scan(&tok, &auth); err != nil {
			t.Fatal(err)
		}
		return
	}
	a := mkToken(t, s, "a", []string{ScopeRead}, nil)
	b := mkToken(t, s, "b", []string{ScopeRead}, nil)
	aID := s.lookupToken(ctx, a).ID
	if code, out := call(t, ts, "PUT", "/api/v1/push", a, sub()); code != 204 {
		t.Fatalf("a subscribes: %d %v", code, out)
	}
	_, aAuth := row()
	if code, out := call(t, ts, "PUT", "/api/v1/push", b, sub()); code != 409 {
		t.Fatalf("b took a's endpoint: %d %v", code, out)
	}
	if id, auth := row(); id != aID || auth != aAuth {
		t.Fatalf("a's row changed: %s %s", id, auth)
	}
	if _, info := call(t, ts, "GET", "/api/v1/push", b, nil); info["subscribed"] != false {
		t.Fatal("b subscribed after a 409")
	}

	// A saving again with new keys still works.
	again := sub()
	if code, out := call(t, ts, "PUT", "/api/v1/push", a, again); code != 204 {
		t.Fatalf("a saves again: %d %v", code, out)
	}
	if id, auth := row(); id != aID || auth != again["keys"].(map[string]any)["auth"] {
		t.Fatalf("a's new keys not saved: %s %s", id, auth)
	}

	// A browser signed in under a takes the endpoint over from a.
	browser := mkToken(t, s, "browser", []string{ScopeRead}, nil)
	bID := s.lookupToken(ctx, browser).ID
	if _, err := s.db.Exec(`INSERT INTO sessions (token_id, parent_id) VALUES (?, ?)`, bID, aID); err != nil {
		t.Fatal(err)
	}
	if code, out := call(t, ts, "PUT", "/api/v1/push", browser, sub()); code != 204 {
		t.Fatalf("a's browser saves a's endpoint: %d %v", code, out)
	}
	if id, _ := row(); id != bID {
		t.Fatalf("endpoint held by %s, want a's browser", id)
	}
}
