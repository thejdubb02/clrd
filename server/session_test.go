package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const firefoxLinux = "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0"

// signIn posts a JSON sign-in and returns the status, the device it made and
// the session cookie.
func signIn(t *testing.T, ts *httptest.Server, body, ua string, old *http.Cookie) (int, map[string]any, *http.Cookie) {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/session", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ua)
	if old != nil {
		req.AddCookie(old)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	var c *http.Cookie
	for _, k := range res.Cookies() {
		if k.Name == sessionCookie {
			c = k
		}
	}
	return res.StatusCode, out, c
}

func withCookie(t *testing.T, ts *httptest.Server, method, path string, c *http.Cookie) int {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, nil)
	req.AddCookie(c)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func tokenIDs(t *testing.T, ts *httptest.Server, admin string) map[string]string {
	t.Helper()
	_, toks := call(t, ts, "GET", "/api/v1/tokens", admin, nil)
	ids := map[string]string{}
	for _, tk := range toks["tokens"].([]any) {
		m := tk.(map[string]any)
		ids[m["id"].(string)] = m["name"].(string)
	}
	return ids
}

// Issue #30: every browser that signs in is its own named device.
func TestSignInMintsDevice(t *testing.T) {
	s, ts, admin := newTest(t)
	typed := mkToken(t, s, "laptop", []string{ScopeRead, ScopePublish}, []string{"home"})
	parent := s.lookupToken(context.Background(), typed)

	code, a, ca := signIn(t, ts, `{"token":"`+typed+`"}`, firefoxLinux, nil)
	if code != 200 || ca == nil || ca.Value == typed {
		t.Fatalf("sign-in: %d, cookie %v", code, ca)
	}
	if a["name"] != "Firefox on Linux" || a["id"] == parent.ID {
		t.Fatalf("device: %v", a)
	}
	if got := s.lookupToken(context.Background(), ca.Value); got == nil ||
		!slices.Equal(got.Scopes, parent.Scopes) || !slices.Equal(got.Topics, parent.Topics) {
		t.Fatalf("session token %+v, parent %+v", got, parent)
	}
	_, b, cb := signIn(t, ts, `{"token":"`+typed+`","name":" work\n pc "}`, firefoxLinux, nil)
	if b["name"] != "work pc" || b["id"] == a["id"] {
		t.Fatalf("second device: %v", b)
	}
	ids := tokenIDs(t, ts, admin)
	if ids[a["id"].(string)] != "Firefox on Linux" || ids[b["id"].(string)] != "work pc" {
		t.Fatalf("device list: %v", ids)
	}
	// The browser acts as itself.
	_, n := call(t, ts, "POST", "/api/v1/notifications", typed, map[string]any{"topic": "home", "message": "hi"})
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/notifications/"+n["id"].(string)+"/dismiss", nil)
	req.AddCookie(cb)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 200 {
		t.Fatalf("dismiss: %v %v", err, res)
	}
	if _, got := call(t, ts, "GET", "/api/v1/notifications/"+n["id"].(string), typed, nil); got["state_by"] != "work pc" {
		t.Fatalf("state_by: %v", got["state_by"])
	}

	// Signing in again on browser A replaces its session.
	_, a2, ca2 := signIn(t, ts, `{"token":"`+typed+`"}`, firefoxLinux, ca)
	if _, ok := tokenIDs(t, ts, admin)[a["id"].(string)]; ok || withCookie(t, ts, "GET", "/api/v1/topics", ca) != 401 {
		t.Fatal("old session survives a new sign-in")
	}
	// Another site cannot sign this browser out.
	req, _ = http.NewRequest("DELETE", ts.URL+"/api/v1/session", nil)
	req.AddCookie(ca2)
	req.Header.Set("Origin", "https://evil.example")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 403 {
		t.Fatalf("cross-site sign-out: %v %v", err, res)
	}
	// Sign-out revokes the session token, and only that.
	if c := withCookie(t, ts, "DELETE", "/api/v1/session", ca2); c != 204 {
		t.Fatalf("sign-out: %d", c)
	}
	if _, ok := tokenIDs(t, ts, admin)[a2["id"].(string)]; ok || withCookie(t, ts, "GET", "/api/v1/topics", ca2) != 401 {
		t.Fatal("session token survives sign-out")
	}
	if c, _ := call(t, ts, "GET", "/api/v1/topics", typed, nil); c != 200 {
		t.Fatalf("typed token after sign-out: %d", c)
	}
	if withCookie(t, ts, "GET", "/api/v1/topics", cb) != 200 {
		t.Fatal("sign-out on A signed B out")
	}
}

// A cookie that holds a real token (set before #30, or by setup) must not
// revoke that token on sign-out.
func TestSignOutKeepsRealToken(t *testing.T) {
	_, ts, admin := newTest(t)
	if c := withCookie(t, ts, "DELETE", "/api/v1/session", &http.Cookie{Name: sessionCookie, Value: admin}); c != 204 {
		t.Fatalf("sign-out: %d", c)
	}
	if c, _ := call(t, ts, "GET", "/api/v1/tokens", admin, nil); c != 200 {
		t.Fatalf("admin token after legacy sign-out: %d", c)
	}
}

// Revoking the token typed in also revokes the browsers signed in with it,
// and closes their streams.
func TestRevokeParentEndsSessions(t *testing.T) {
	s, ts, admin := newTest(t)
	typed := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	_, _, c := signIn(t, ts, `{"token":"`+typed+`"}`, firefoxLinux, nil)
	ws := dialWS(t, ts.URL, c.Value, 0)
	ws.until(func(m msg) bool { return m.Type == "ready" })

	call(t, ts, "DELETE", "/api/v1/tokens/"+s.lookupToken(context.Background(), typed).ID, admin, nil)
	if withCookie(t, ts, "GET", "/api/v1/topics", c) != 401 {
		t.Fatal("session outlives its parent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// "token revoked", not "fell behind": the stream knows the session is gone (revoked.Store), not just woken.
	var ce websocket.CloseError
	if _, _, err := ws.c.Read(ctx); !errors.As(err, &ce) || ce.Code != websocket.StatusTryAgainLater || ce.Reason != "token revoked" {
		t.Fatalf("session stream after parent revoke: %v", err)
	}
	if code, _ := call(t, ts, "DELETE", "/api/v1/tokens/nope", admin, nil); code != 404 {
		t.Fatalf("unknown token: %d", code)
	}
}

// Rename and rotate a sender's token (#119): same id, so its rules stay; the
// old secret and the browsers signed in with it stop at once.
func TestRenameRotateToken(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()
	typed := mkToken(t, s, "laptop", []string{ScopeRead, ScopePublish}, nil)
	id := s.lookupToken(ctx, typed).ID
	if code, _ := call(t, ts, "PUT", "/api/v1/senders/"+id, admin, map[string]any{"muted": true}); code != 200 {
		t.Fatalf("set rules: %d", code)
	}
	limited := mkToken(t, s, "ops admin", []string{ScopeAdmin}, []string{"ops"})
	reader := mkToken(t, s, "reader", []string{ScopeRead}, nil)
	for _, c := range []struct {
		tok, id string
		name    any
		want    int
	}{{admin, id, " work\tlaptop ", 200}, {admin, id, " \x01 ", 400}, {admin, id, nil, 400}, {admin, "nope", "x", 404}, {limited, id, "x", 403}, {reader, id, "x", 403}} {
		if code, _ := call(t, ts, "PUT", "/api/v1/tokens/"+c.id, c.tok, map[string]any{"name": c.name}); code != c.want {
			t.Errorf("rename %q on %s: %d, want %d", c.name, c.id, code, c.want)
		}
	}
	if got := tokenIDs(t, ts, admin)[id]; got != "work laptop" {
		t.Fatalf("after rename: name %q", got)
	}

	_, _, cookie := signIn(t, ts, `{"token":"`+typed+`"}`, firefoxLinux, nil)
	old := dialWS(t, ts.URL, typed, 0)
	old.until(func(m msg) bool { return m.Type == "ready" })
	for _, tok := range []string{limited, reader} {
		if code, _ := call(t, ts, "POST", "/api/v1/tokens/"+id+"/rotate", tok, nil); code != 403 {
			t.Fatalf("rotate by a non-full admin: %d, want 403", code)
		}
	}
	code, out := call(t, ts, "POST", "/api/v1/tokens/"+id+"/rotate", admin, nil)
	fresh, _ := out["token"].(string)
	if code != 200 || out["id"] != id || !isToken(fresh) || fresh == typed {
		t.Fatalf("rotate: %d %v", code, out)
	}
	if c, _ := call(t, ts, "GET", "/api/v1/topics", typed, nil); c != 401 {
		t.Errorf("old secret after rotate: %d, want 401", c)
	}
	if withCookie(t, ts, "GET", "/api/v1/topics", cookie) != 401 {
		t.Error("a browser signed in with the old secret survives the rotate")
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, _, err := old.c.Read(rctx); websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Errorf("stream on the old secret after rotate: %v", err)
	}
	if c, _ := call(t, ts, "GET", "/api/v1/topics", fresh, nil); c != 200 {
		t.Errorf("new secret: %d, want 200", c)
	}
	dialWS(t, ts.URL, fresh, 0).until(func(m msg) bool { return m.Type == "ready" }) // never put in revoked
	if _, sd := call(t, ts, "GET", "/api/v1/senders/"+id, admin, nil); sd["rules"].(map[string]any)["muted"] != true || sd["name"] != "work laptop" {
		t.Errorf("sender after rotate: %v, want the same rules and name", sd)
	}

	_, sess, _ := signIn(t, ts, `{"token":"`+fresh+`"}`, firefoxLinux, nil)
	if _, err := s.db.Exec(`UPDATE tokens SET config = 1 WHERE id = ?`, s.lookupToken(ctx, reader).ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id   string
		want int
	}{{"nope", 404}, {sess["id"].(string), 409}, {s.lookupToken(ctx, reader).ID, 409}} {
		if code, _ := call(t, ts, "POST", "/api/v1/tokens/"+c.id+"/rotate", admin, nil); code != c.want {
			t.Errorf("rotate %s: %d, want %d", c.id, code, c.want)
		}
	}
	if code, _ := call(t, ts, "PUT", "/api/v1/tokens/"+s.lookupToken(ctx, reader).ID, admin, map[string]any{"name": "x"}); code != 409 {
		t.Errorf("rename a CLRD_CONFIG token: %d, want 409", code)
	}
}

// What holds the old secret's token across a rotate gets nothing under the
// new one (#119): a sign-in that authenticated just before, a pairing and a
// phone link it approved, and a stream that subscribes just after.
func TestRotateCutsStaleHolders(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()
	typed := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	stale := s.lookupToken(ctx, typed) // as a racing request loaded it
	pc := browser(t)
	_, p, _ := pairSend(t, pc, "POST", ts.URL+"/api/v1/pair", "", nil)
	pairCode, _ := p["code"].(string)
	if code, _, _ := pairSend(t, browser(t), "POST", ts.URL+"/api/v1/pair/"+pairCode+"/approve", typed, nil); code != 200 {
		t.Fatalf("approve pairing: %d", code)
	}
	_, l, _ := pairSend(t, browser(t), "POST", ts.URL+"/api/v1/link", typed, nil)
	lc, _ := l["code"].(string)
	if code, _ := linkClaim(t, ts.URL, lc, phoneSecret); code != 202 {
		t.Fatalf("link claim: %d", code)
	}
	if code, _, _ := pairSend(t, browser(t), "POST", ts.URL+"/api/v1/link/"+lc+"/approve", typed, nil); code != 200 {
		t.Fatalf("approve link: %d", code)
	}
	if code, _ := call(t, ts, "POST", "/api/v1/tokens/"+stale.ID+"/rotate", admin, nil); code != 200 {
		t.Fatalf("rotate: %d", code)
	}

	if _, _, err := s.childToken(ctx, stale, stale.ID, "late browser", false); err == nil {
		t.Error("a sign-in on the old secret finished after the rotate and made a session")
	}
	if code, _, _ := pairSend(t, pc, "POST", ts.URL+"/api/v1/pair/claim", "", map[string]string{"code": pairCode}); code != 401 {
		t.Errorf("claim a pairing approved before the rotate: %d, want 401", code)
	}
	if code, _ := linkClaim(t, ts.URL, lc, phoneSecret); code != 401 {
		t.Errorf("claim a phone link approved before the rotate: %d, want 401", code)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE parent_id = ?`, stale.ID).Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions under the rotated token, want 0", n)
	}
	sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.follow(sctx, stale, 0, nil, "", nil, func([]byte, int64) error { return nil }, func() error { return nil }); !errors.Is(err, errRevoked) {
		t.Errorf("a stream on the old secret, subscribing after the rotate: %v, want revoked", err)
	}
}

func TestDeviceName(t *testing.T) {
	for _, c := range [][2]string{
		{firefoxLinux, "Firefox on Linux"},
		{"Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/120.0 Mobile Safari/537.36", "Chrome on Android"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/17.0 Safari/605.1.15", "Safari on macOS"},
		{"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/120.0 Safari/537.36 Edg/120.0", "Edge on Windows"},
		{"curl/8.0", "Web browser"},
	} {
		if got := deviceName("", c[0]); got != c[1] {
			t.Errorf("%q: got %q, want %q", c[0], got, c[1])
		}
	}
	if got := deviceName(strings.Repeat("é", 100), ""); len([]rune(got)) != 64 {
		t.Errorf("long name not capped: %d", len([]rune(got)))
	}
}

// Setup signs the browser in with its own token, so signing out there never
// revokes the admin token the page showed.
func TestSetupSignOutKeepsAdmin(t *testing.T) {
	s, ts, _ := newTest(t)
	if _, err := s.db.Exec(`DELETE FROM tokens`); err != nil {
		t.Fatal(err)
	}
	if err := s.bootstrap(context.Background()); err != nil || s.setupCode == "" {
		t.Fatalf("bootstrap: %v", err)
	}
	res, err := http.PostForm(ts.URL+"/setup", url.Values{"code": {s.setupCode}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	admin := regexp.MustCompile(`clrd_[A-Za-z0-9_-]+`).FindString(string(b))
	c := res.Cookies()[0]
	if admin == "" || c.Value == admin {
		t.Fatalf("setup: admin %q, cookie is the admin token: %v", admin, c.Value == admin)
	}
	if code := withCookie(t, ts, "DELETE", "/api/v1/session", c); code != 204 {
		t.Fatalf("sign-out: %d", code)
	}
	if code, _ := call(t, ts, "GET", "/api/v1/tokens", admin, nil); code != 200 {
		t.Fatalf("admin token after setup sign-out: %d", code)
	}
	if withCookie(t, ts, "GET", "/api/v1/topics", c) != 401 {
		t.Fatal("setup browser token survives sign-out")
	}
}

// A sign-in that loses the race with its parent's revoke leaves nothing usable.
func TestSessionForRevokedParent(t *testing.T) {
	s, ts, admin := newTest(t)
	typed := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	parent := s.lookupToken(context.Background(), typed)
	if err := s.DeleteToken(context.Background(), parent.ID); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/v1/session", nil)
	w := httptest.NewRecorder()
	if st, err := s.startSession(w, r, parent, "", "", ""); err == nil || st != nil || len(w.Result().Cookies()) != 0 {
		t.Fatalf("session for a revoked parent: %v %v", st, err)
	}
	if ids := tokenIDs(t, ts, admin); len(ids) != 1 {
		t.Fatalf("half-made session left behind: %v", ids)
	}
}

// Issue #50: a sign-in loop with one token keeps at most maxSessions browsers.
func TestSessionCap(t *testing.T) {
	s, ts, admin := newTest(t)
	typed := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	var first, last *http.Cookie
	for i := 0; i < maxSessions+3; i++ {
		_, _, last = signIn(t, ts, `{"token":"`+typed+`"}`, firefoxLinux, nil)
		if i == 0 {
			first = last
		}
	}
	n := 0
	for _, name := range tokenIDs(t, ts, admin) {
		if name == "Firefox on Linux" {
			n++
		}
	}
	if n != maxSessions {
		t.Fatalf("%d browsers signed in, want %d", n, maxSessions)
	}
	if withCookie(t, ts, "GET", "/api/v1/topics", first) != 401 || withCookie(t, ts, "GET", "/api/v1/topics", last) != 200 {
		t.Fatal("want the oldest browser signed out and the newest still in")
	}
}

func TestSessionCreationRollsBackOnInsertFailure(t *testing.T) {
	s, _, _ := newTest(t)
	ctx := context.Background()
	raw := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	parent := s.lookupToken(ctx, raw)
	for _, stmt := range []string{
		`CREATE TABLE session_audit (name TEXT)`,
		`CREATE TRIGGER audit_session_token AFTER INSERT ON tokens WHEN NEW.name = 'test session'
		BEGIN INSERT INTO session_audit VALUES (NEW.name); END`,
		`CREATE TRIGGER fail_session BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT, 'session rejected'); END`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.childToken(ctx, parent, parent.ID, "test session", false); err == nil {
		t.Fatal("session insert succeeded")
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM session_audit`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed sign-in committed the token insert: count %d, err %v", count, err)
	}
}

func TestStreamLivenessRequiresCurrentCredential(t *testing.T) {
	s, _, adminRaw := newTest(t)
	ctx := context.Background()
	old := s.lookupToken(ctx, mkToken(t, s, "reader", []string{ScopeRead}, nil))
	admin := s.lookupToken(ctx, adminRaw)
	if !s.tokenAlive(ctx, old) {
		t.Fatal("the current credential was refused")
	}
	raw, err := s.RotateToken(ctx, admin, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.tokenAlive(ctx, old) {
		t.Fatal("the old credential still passed stream liveness after rotation")
	}
	if !s.tokenAlive(ctx, s.lookupToken(ctx, raw)) {
		t.Fatal("the rotated credential was refused")
	}
}
