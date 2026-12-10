package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Issue #1012: a signed-out browser or phone is reconnected into its old row
// by a full sign-in of that row's owner. The row keeps its id, name and
// settings, gets a fresh secret, and never gains a thing.

// reconnectIn signs in with tok and asks to reconnect device id.
func reconnectIn(t *testing.T, ts *httptest.Server, tok, id string) (int, map[string]any, *http.Cookie) {
	t.Helper()
	return signIn(t, ts, fmt.Sprintf(`{"token":%q,"reconnect":%q}`, tok, id), firefoxLinux, nil)
}

func countTokens(t *testing.T, s *Server) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tokens`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// namedIn signs a browser in with tok under name and returns its id and cookie.
func namedIn(t *testing.T, ts *httptest.Server, tok, name string) (string, *http.Cookie) {
	t.Helper()
	code, out, c := signIn(t, ts, fmt.Sprintf(`{"token":%q,"name":%q}`, tok, name), firefoxLinux, nil)
	if code != 200 || c == nil {
		t.Fatalf("sign in %s: %d %v", name, code, out)
	}
	return out["id"].(string), c
}

func TestReconnectKeepsRow(t *testing.T) {
	s, ts, _ := newTest(t)
	laptop := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	other := mkToken(t, s, "other", []string{ScopeRead}, nil)
	id, old := namedIn(t, ts, laptop, "Kitchen")
	s.db.Exec(`INSERT INTO push_subs (endpoint, token_id, p256dh, auth, created_at) VALUES ('https://push.example/1', ?, 'k', 'a', 0)`, id)
	n, seq := countTokens(t, s), s.CurrentSeq()
	ws := dialWS(t, ts.URL, laptop, seq)
	ws.until(func(m msg) bool { return m.Type == "ready" })

	code, out, fresh := reconnectIn(t, ts, laptop, id)
	if code != 200 || out["id"] != id || out["name"] != "Kitchen" || fresh == nil || fresh.Value == old.Value {
		t.Fatalf("reconnect: %d %v", code, out)
	}
	if c := withCookie(t, ts, "GET", "/api/v1/devices", old); c != 401 {
		t.Fatalf("old secret after reconnect: %d, want 401", c)
	}
	if c := withCookie(t, ts, "GET", "/api/v1/devices", fresh); c != 200 {
		t.Fatalf("new secret: %d", c)
	}
	if got := countTokens(t, s); got != n {
		t.Fatalf("tokens %d, want %d: a reconnect adds no row", got, n)
	}
	var subs int
	s.db.QueryRow(`SELECT COUNT(*) FROM push_subs WHERE token_id = ?`, id).Scan(&subs)
	if subs != 0 {
		t.Fatalf("old web push kept: %d", subs)
	}
	// An event in the sync log, for the owner's devices only.
	_, ev := call(t, ts, "GET", fmt.Sprintf("/api/v1/events?since=%d", seq), laptop, nil)
	evs := ev["events"].([]any)
	if len(evs) != 1 {
		t.Fatalf("owner events: %v", ev)
	}
	e := evs[0].(map[string]any)
	if e["type"] != "device" || e["action"] != "reconnected" || e["id"] != id || e["seq"].(float64) <= float64(seq) {
		t.Fatalf("device event: %v", e)
	}
	if _, ev := call(t, ts, "GET", fmt.Sprintf("/api/v1/events?since=%d", seq), other, nil); len(ev["events"].([]any)) != 0 {
		t.Fatalf("another owner sees the reconnect: %v", ev)
	}
	if m := ws.until(func(m msg) bool { return m.Type == "device" }); m.Seq <= seq {
		t.Fatalf("stream event seq %d", m.Seq)
	}
	_, log := call(t, ts, "GET", "/api/v1/devices/log", laptop, nil)
	if l := log["events"].([]any)[0].(map[string]any); l["action"] != "reconnected" || l["device_id"] != id {
		t.Fatalf("device log: %v", l)
	}
}

func TestReconnectNeverRaisesApprove(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()
	laptop := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	lp := s.lookupToken(ctx, laptop)
	id, _ := namedIn(t, ts, laptop, "Kitchen")
	set := func(id, v string) {
		t.Helper()
		if code, out := call(t, ts, "PUT", "/api/v1/devices/"+id+"/approve", admin, map[string]any{"approve": v}); code != 200 {
			t.Fatalf("set %s %s: %d %v", id, v, code, out)
		}
	}
	approve := func(id string) string {
		t.Helper()
		v, err := approveOf(ctx, s.db, id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	// The row was lowered: an allowed token does not raise it.
	set(id, ApproveDenied)
	if code, out, _ := reconnectIn(t, ts, laptop, id); code != 200 || out["approve"] != ApproveDenied || approve(id) != ApproveDenied {
		t.Fatalf("reconnect raised a denied row: %d %v", code, out)
	}
	// The token was lowered: the row inherits the token's setting.
	set(id, ApproveAllowed)
	set(lp.ID, ApproveAsk)
	if code, out, _ := reconnectIn(t, ts, laptop, id); code != 200 || out["approve"] != ApproveAsk || approve(id) != ApproveAsk {
		t.Fatalf("reconnect kept more than the token: %d %v", code, out)
	}
	// A denied script reconnecting its own raised browser stays denied.
	_, script, err := s.CreateToken(ctx, "script", ApproveDenied, []string{ScopeRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := namedIn(t, ts, script, "Script browser")
	set(sb, ApproveAllowed)
	if code, out, _ := reconnectIn(t, ts, script, sb); code != 200 || approve(sb) != ApproveDenied {
		t.Fatalf("script raised itself by reconnect: %d %v", code, out)
	}
}

func TestReconnectRefusals(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()
	user := func(name string, toks ...string) {
		t.Helper()
		_, u := call(t, ts, "POST", "/api/v1/users", admin, map[string]any{"name": name})
		for _, raw := range toks {
			if code, out := call(t, ts, "PUT", "/api/v1/tokens/"+s.lookupToken(ctx, raw).ID+"/user", admin, map[string]any{"user": u["id"]}); code != 200 {
				t.Fatalf("assign: %d %v", code, out)
			}
		}
	}
	laptop := mkToken(t, s, "ann laptop", []string{ScopeRead}, nil)
	_, script, _ := s.CreateToken(ctx, "ann script", ApproveDenied, []string{ScopeRead}, nil)
	bob := mkToken(t, s, "bob laptop", []string{ScopeRead}, nil)
	user("ann", laptop, script)
	user("bob", bob)
	b, bc := namedIn(t, ts, laptop, "Ann browser")
	sb, _ := namedIn(t, ts, script, "Script browser")
	phone := s.lookupToken(ctx, linkPhone(t, ts, laptop)).ID

	n := countTokens(t, s)
	for _, c := range []struct {
		name, tok, id string
		want          int
	}{
		{"script into the user's browser", script, b, 409},
		{"script into the user's phone", script, phone, 409},
		{"user into the script's browser", laptop, sb, 409},
		{"another user", bob, b, 404},
		{"the admin", admin, b, 409},
	} {
		if code, out, _ := reconnectIn(t, ts, c.tok, c.id); code != c.want {
			t.Errorf("%s: %d %v, want %d", c.name, code, out, c.want)
		}
	}
	// A phone is reconnected where it is linked: the same refusal there.
	lc := linkStart(t, ts, script)
	linkClaim(t, ts.URL, lc, phoneSecret)
	if code, out := call(t, ts, "POST", "/api/v1/link/"+lc+"/approve", script, map[string]any{"reconnect": phone}); code != 409 {
		t.Errorf("script link into the user's phone: %d %v, want 409", code, out)
	}
	unchanged(t, s, ts, n, bc)
}

// unchanged fails if a refused reconnect added or dropped a token, or signed
// the browser with cookie bc out.
func unchanged(t *testing.T, s *Server, ts *httptest.Server, n int, bc *http.Cookie) {
	t.Helper()
	if got := countTokens(t, s); got != n {
		t.Fatalf("a refused reconnect left %d tokens, want %d", got, n)
	}
	if c := withCookie(t, ts, "GET", "/api/v1/devices", bc); c != 200 {
		t.Fatalf("a refused reconnect signed the browser out: %d", c)
	}
}

func TestReconnectSelfAndBusy(t *testing.T) {
	s, ts, _ := newTest(t)
	ctx := context.Background()
	laptop := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	lp := s.lookupToken(ctx, laptop)
	b, bc := namedIn(t, ts, laptop, "Kitchen")
	busy, busyC := namedIn(t, ts, laptop, "Den")
	namedIn(t, ts, busyC.Value, "Under the den") // signed in with the den's own secret: hangs under it
	live, liveC := namedIn(t, ts, laptop, "Hall")
	dialWS(t, ts.URL, liveC.Value, 0).until(func(m msg) bool { return m.Type == "ready" })
	phone := s.lookupToken(ctx, linkPhone(t, ts, laptop)).ID

	n := countTokens(t, s)
	for _, c := range []struct{ name, tok, id string }{
		{"itself", bc.Value, b},
		{"a row others hang under", laptop, busy},
		{"a connected row", laptop, live},
		{"a typed-in token", bc.Value, lp.ID},
		{"a phone, from a browser sign-in", laptop, phone},
		{"an unknown id", laptop, "nope"},
	} {
		if code, out, _ := reconnectIn(t, ts, c.tok, c.id); code != 409 && code != 404 {
			t.Errorf("%s: %d %v, want a refusal", c.name, code, out)
		}
	}
	unchanged(t, s, ts, n, bc)

	// A parent deleted by a racing unlink or relink: no move under it.
	if _, _, err := s.reconnect(ctx, lp, lp, "gone", false, deviceInfo{reconnect: b}); err == nil {
		t.Fatal("reconnected under a parent that does not exist")
	}
	unchanged(t, s, ts, n, bc)
}

// The list says which rows can be reconnected, and the link and pair
// approvals take the choice.
func TestReconnectByLinkAndPair(t *testing.T) {
	s, ts, _ := newTest(t)
	ctx := context.Background()
	laptop := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	b, _ := namedIn(t, ts, laptop, "Kitchen")
	phoneRaw := linkPhone(t, ts, laptop)
	phone := s.lookupToken(ctx, phoneRaw).ID

	ds := devicesOf(t, ts, laptop) // by name
	if ds["Kitchen"]["can_reconnect"] != true || ds["Pixel 9"]["can_reconnect"] != true || ds["laptop"]["can_reconnect"] != false {
		t.Fatalf("can_reconnect: %v", ds)
	}

	// The phone: the browser that approves picks the old row.
	n := countTokens(t, s)
	lc := linkStart(t, ts, laptop)
	linkClaim(t, ts.URL, lc, otherSecret)
	if code, out := call(t, ts, "POST", "/api/v1/link/"+lc+"/approve", laptop, map[string]any{"reconnect": phone}); code != 200 {
		t.Fatalf("link approve: %d %v", code, out)
	}
	code, out := linkClaim(t, ts.URL, lc, otherSecret)
	if code != 200 || s.lookupToken(ctx, out["token"].(string)).ID != phone || s.lookupToken(ctx, phoneRaw) != nil {
		t.Fatalf("phone reconnect: %d %v", code, out)
	}

	// A browser by pairing: the approver picks the old row.
	pc := browser(t)
	_, p, _ := pairSend(t, pc, "POST", ts.URL+"/api/v1/pair", "", nil)
	pairCode := p["code"].(string)
	if code, out, _ := pairSend(t, browser(t), "POST", ts.URL+"/api/v1/pair/"+pairCode+"/approve", laptop, map[string]any{"reconnect": b}); code != 200 {
		t.Fatalf("pair approve: %d %v", code, out)
	}
	if code, out, _ := pairSend(t, pc, "POST", ts.URL+"/api/v1/pair/claim", "", map[string]string{"code": pairCode}); code != 200 {
		t.Fatalf("pair claim: %d %v", code, out)
	}
	if _, me, _ := pairSend(t, pc, "GET", ts.URL+"/api/v1/devices?all=1", "", nil); !hasThis(me, b) {
		t.Fatalf("paired browser is not the old row: %v", me)
	}
	if got := countTokens(t, s); got != n {
		t.Fatalf("tokens %d, want %d", got, n)
	}
}

// hasThis reports whether a device list marks id as the asker.
func hasThis(list map[string]any, id string) bool {
	ds, _ := list["devices"].([]any)
	for _, d := range ds {
		if m := d.(map[string]any); m["id"] == id && m["this"] == true {
			return true
		}
	}
	return false
}

// The /pair page, opened by a signed-in phone camera, offers the signed-out
// browsers and its form takes the pick.
func TestReconnectPairPage(t *testing.T) {
	s, ts, _ := newTest(t)
	laptop := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	b, _ := namedIn(t, ts, laptop, "Kitchen")
	pc := browser(t)
	_, p, _ := pairSend(t, pc, "POST", ts.URL+"/api/v1/pair", "", nil)
	c := p["code"].(string)
	if _, _, page := pairSend(t, browser(t), "GET", ts.URL+"/pair?c="+c, laptop, nil); !strings.Contains(page, `<option value="`+b+`">Kitchen (`) {
		t.Fatalf("no Kitchen on the page: %s", page)
	}
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/pair/"+c+"/approve", strings.NewReader(url.Values{"reconnect": {b}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+laptop)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 200 {
		t.Fatalf("form approve: %v %v", res, err)
	}
	pairSend(t, pc, "POST", ts.URL+"/api/v1/pair/claim", "", map[string]string{"code": c})
	if _, me, _ := pairSend(t, pc, "GET", ts.URL+"/api/v1/devices?all=1", "", nil); !hasThis(me, b) {
		t.Fatalf("paired browser is not the old row: %v", me)
	}
}

// Two picks of one name read differently (#1018): by browser and system, and
// by when each was last seen, or linked if never.
func TestReconnectAgainLabel(t *testing.T) {
	linked := time.Date(2026, 2, 3, 10, 0, 0, 0, time.UTC)
	seen := time.Date(2026, 3, 4, 11, 30, 0, 0, time.FixedZone("x", 3600))
	for _, c := range []struct {
		d    LinkedDevice
		want string
	}{
		{LinkedDevice{Name: "Firefox", LinkedAt: linked}, "Firefox (linked Feb 3 2026, 10:00 UTC)"},
		{LinkedDevice{Name: "Firefox", Detail: "Firefox 121 on Linux", LinkedAt: linked, LastSeenAt: &seen}, "Firefox (Firefox 121 on Linux, seen Mar 4 2026, 10:30 UTC)"},
	} {
		if got := c.d.AgainLabel(); got != c.want {
			t.Errorf("AgainLabel = %q, want %q", got, c.want)
		}
	}
}

// The web sign-in form posts reconnect as a form field (#1016): same path,
// same row kept, old secret ended, and the form still redirects.
func TestReconnectSignInForm(t *testing.T) {
	s, ts, _ := newTest(t)
	laptop := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	id, old := namedIn(t, ts, laptop, "Kitchen")
	n := countTokens(t, s)
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/session", strings.NewReader(url.Values{"token": {laptop}, "reconnect": {id}, "next": {"/app"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", firefoxLinux)
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var fresh *http.Cookie
	for _, k := range res.Cookies() {
		if k.Name == sessionCookie {
			fresh = k
		}
	}
	if res.StatusCode != 303 || fresh == nil {
		t.Fatalf("form reconnect: %d %v", res.StatusCode, fresh)
	}
	if c := withCookie(t, ts, "GET", "/api/v1/devices", old); c != 401 {
		t.Fatalf("old secret after form reconnect: %d, want 401", c)
	}
	if tok := s.lookupToken(context.Background(), fresh.Value); tok == nil || tok.ID != id {
		t.Fatalf("new cookie is not the old row %s: %v", id, tok)
	}
	if got := countTokens(t, s); got != n {
		t.Fatalf("tokens %d, want %d: a form reconnect adds no row", got, n)
	}
}

// Issue #1014: the token tree moves to another user between a pair approve
// and the browser's claim. The reconnect's device event goes to the new
// owner's log, read in the same transaction as the row, not the old one's.
func TestReconnectEventFollowsReassign(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()
	user := func(name string) string {
		_, u := call(t, ts, "POST", "/api/v1/users", admin, map[string]any{"name": name})
		return u["id"].(string)
	}
	attach := func(raw, uid string) {
		if c, out := call(t, ts, "PUT", "/api/v1/tokens/"+s.lookupToken(ctx, raw).ID+"/user", admin, map[string]any{"user": uid}); c != 200 {
			t.Fatalf("attach: %d %v", c, out)
		}
	}
	ann, bob := user("ann"), user("bob")
	laptop := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	annDesk := mkToken(t, s, "ann desk", []string{ScopeRead}, nil)
	bobDesk := mkToken(t, s, "bob desk", []string{ScopeRead}, nil)
	attach(laptop, ann)
	attach(annDesk, ann)
	attach(bobDesk, bob)
	b, _ := namedIn(t, ts, laptop, "Kitchen")

	pc := browser(t)
	_, p, _ := pairSend(t, pc, "POST", ts.URL+"/api/v1/pair", "", nil)
	code := p["code"].(string)
	if c, out, _ := pairSend(t, browser(t), "POST", ts.URL+"/api/v1/pair/"+code+"/approve", laptop, map[string]any{"reconnect": b}); c != 200 {
		t.Fatalf("pair approve: %d %v", c, out)
	}
	attach(laptop, bob) // mid-pairing
	seq := s.CurrentSeq()
	if c, out, _ := pairSend(t, pc, "POST", ts.URL+"/api/v1/pair/claim", "", map[string]string{"code": code}); c != 200 {
		t.Fatalf("pair claim: %d %v", c, out)
	}
	deviceEvents := func(raw string) []any {
		_, ev := call(t, ts, "GET", fmt.Sprintf("/api/v1/events?since=%d", seq), raw, nil)
		var out []any
		for _, e := range ev["events"].([]any) {
			if e.(map[string]any)["type"] == "device" {
				out = append(out, e)
			}
		}
		return out
	}
	if evs := deviceEvents(bobDesk); len(evs) != 1 || evs[0].(map[string]any)["id"] != b {
		t.Fatalf("new owner's device events: %v", evs)
	}
	if evs := deviceEvents(annDesk); len(evs) != 0 {
		t.Fatalf("old owner got the reconnect: %v", evs)
	}
}
