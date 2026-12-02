package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A token made with expires works until then; at that moment its open
// WebSocket and SSE streams close, with no event to wake them, and every
// request, its browsers' included, is 401 (#846).
func TestTokenExpiryCutsAccess(t *testing.T) {
	s, ts, admin := newTest(t)
	code, out := call(t, ts, "POST", "/api/v1/tokens", admin, map[string]any{"name": "short", "scopes": []string{"read", "publish"}, "expires": "3s"})
	if code != 200 || out["expires_at"] == nil {
		t.Fatalf("create: %d %v", code, out)
	}
	raw := out["token"].(string)
	if code, _ := call(t, ts, "POST", "/api/v1/notifications", raw, map[string]any{"topic": "infra", "title": "before"}); code != 200 {
		t.Fatalf("publish before expiry: %d", code)
	}
	_, _, cookie := signIn(t, ts, `{"token":"`+raw+`"}`, firefoxLinux, nil)
	if cookie == nil || withCookie(t, ts, "GET", "/api/v1/topics", cookie) != 200 {
		t.Fatal("sign-in before expiry")
	}
	ws := dialWS(t, ts.URL, raw, 0)
	ws.until(func(m msg) bool { return m.Type == "ready" })
	session := dialWS(t, ts.URL, cookie.Value, 0)
	session.until(func(m msg) bool { return m.Type == "ready" })
	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/events/sse", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	br := bufio.NewReader(res.Body)
	for line := ""; !strings.Contains(line, `"ready"`); {
		if line, err = br.ReadString('\n'); err != nil {
			t.Fatalf("sse before ready: %v", err)
		}
	}

	// Nothing is published and the 30s ping is far off: only the expiry can close these.
	for name, c := range map[string]*wsClient{"token": ws, "browser": session} {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		var ce websocket.CloseError
		err := error(nil)
		for err == nil { // skip device-list changes the other streams opening sent
			_, _, err = c.c.Read(ctx)
		}
		if !errors.As(err, &ce) || ce.Reason != "token revoked" {
			t.Fatalf("%s stream at expiry: %v", name, err)
		}
		cancel()
	}
	done := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, br); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sse at expiry: %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("sse still open after expiry")
	}
	if code, _ := call(t, ts, "POST", "/api/v1/notifications", raw, map[string]any{"topic": "infra", "title": "after"}); code != 401 {
		t.Fatalf("publish after expiry: %d", code)
	}
	if code, _ := call(t, ts, "GET", "/api/v1/topics", raw, nil); code != 401 {
		t.Fatalf("read after expiry: %d", code)
	}
	if withCookie(t, ts, "GET", "/api/v1/topics", cookie) != 401 {
		t.Fatal("browser outlives the token it signed in with")
	}
	if code, _, _ := signIn(t, ts, `{"token":"`+raw+`"}`, firefoxLinux, nil); code != 401 {
		t.Fatalf("sign-in after expiry: %d", code)
	}
	if s.lookupToken(context.Background(), raw) != nil {
		t.Fatal("expired token still looks up")
	}
}

// A link approved before the approving token expired gives the phone
// nothing once it has: the claim is 401, not a token for a dead chain (#1032).
func TestTokenExpiryAtLinkClaim(t *testing.T) {
	s, ts, admin := newTest(t)
	_, out := call(t, ts, "POST", "/api/v1/tokens", admin, map[string]any{"name": "linker", "scopes": []string{"read"}, "expires": "1h"})
	raw := out["token"].(string)
	c := linkStart(t, ts, raw)
	if code, _ := linkClaim(t, ts.URL, c, phoneSecret); code != 202 {
		t.Fatalf("claim: %d", code)
	}
	if code, _ := call(t, ts, "POST", "/api/v1/link/"+c+"/approve", raw, nil); code != 200 {
		t.Fatalf("approve: %d", code)
	}
	if _, err := s.db.Exec(`UPDATE tokens SET expires_at = ? WHERE name = 'linker'`, ms(time.Now().Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	if code, out := linkClaim(t, ts.URL, c, phoneSecret); code != 401 {
		t.Fatalf("claim after the approver expired: %d %v, want 401", code, out)
	}
}

// An ntfy WebSocket closes at expiry with the reason the native one gives (#1032).
func TestTokenExpiryNtfyWebSocket(t *testing.T) {
	_, ts, admin := newTest(t)
	_, out := call(t, ts, "POST", "/api/v1/tokens", admin, map[string]any{"name": "short", "scopes": []string{"read"}, "expires": "3s"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/alerts/ws?auth="+basicAuthParam(out["token"].(string)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	var ce websocket.CloseError
	for err == nil { // the open event, then nothing until expiry
		_, _, err = c.Read(ctx)
	}
	if !errors.As(err, &ce) || ce.Reason != "token revoked" {
		t.Fatalf("ntfy stream at expiry: %v", err)
	}
}

// Without expires a token is as before: expires_at null, never cut. A bad
// or past expiry is refused, and an RFC 3339 time is kept as given.
func TestTokenExpiryInput(t *testing.T) {
	_, ts, admin := newTest(t)
	code, out := call(t, ts, "POST", "/api/v1/tokens", admin, map[string]any{"name": "forever", "scopes": []string{"read"}})
	if v, ok := out["expires_at"]; code != 200 || !ok || v != nil {
		t.Fatalf("no expiry: %d %v", code, out)
	}
	for _, bad := range []string{"soon", "-1h", "0s", "2001-01-01T00:00:00Z"} {
		if code, _ := call(t, ts, "POST", "/api/v1/tokens", admin, map[string]any{"name": "x", "scopes": []string{"read"}, "expires": bad}); code != 400 {
			t.Fatalf("expires %q: %d", bad, code)
		}
	}
	at := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	if _, out := call(t, ts, "POST", "/api/v1/tokens", admin, map[string]any{"name": "dated", "scopes": []string{"read"}, "expires": at}); out["expires_at"] != at {
		t.Fatalf("dated: %v, want %s", out["expires_at"], at)
	}
	_, list := call(t, ts, "GET", "/api/v1/tokens", admin, nil)
	for _, tk := range list["tokens"].([]any) {
		if m := tk.(map[string]any); m["name"] == "dated" && m["expires_at"] != at {
			t.Fatalf("listed: %v", m)
		}
	}
}
