package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestProxyAuthConfig(t *testing.T) {
	// Off by default.
	o, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if o.ProxyAuthHeader != "" {
		t.Fatalf("default ProxyAuthHeader = %q, want empty", o.ProxyAuthHeader)
	}

	// Setting CLRD_PROXY_AUTH_HEADER without CLRD_TRUSTED_PROXIES is rejected.
	t.Setenv("CLRD_PROXY_AUTH_HEADER", "Remote-User")
	if _, err := ConfigFromEnv(); err == nil {
		t.Fatal("CLRD_PROXY_AUTH_HEADER without CLRD_TRUSTED_PROXIES accepted")
	}

	// Invalid and reserved header names are rejected.
	t.Setenv("CLRD_TRUSTED_PROXIES", "127.0.0.1")
	for _, bad := range []string{"Bad Header", "Bad:Name", "Bad\r\nName", "Authorization", "cookie", "Host", "Origin", "X-Forwarded-For", "X-Forwarded-Proto"} {
		t.Setenv("CLRD_PROXY_AUTH_HEADER", bad)
		if _, err := ConfigFromEnv(); err == nil {
			t.Errorf("bad CLRD_PROXY_AUTH_HEADER %q accepted", bad)
		}
	}

	// Valid header is canonicalized and reported in effectiveEnv.
	t.Setenv("CLRD_PROXY_AUTH_HEADER", "remote-user")
	o, err = ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if o.ProxyAuthHeader != "Remote-User" {
		t.Fatalf("ProxyAuthHeader = %q, want Remote-User", o.ProxyAuthHeader)
	}
	o.DB = filepath.Join(t.TempDir(), "clrd.db")
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.effectiveEnv()["CLRD_PROXY_AUTH_HEADER"]; got != "Remote-User" {
		t.Fatalf("effectiveEnv CLRD_PROXY_AUTH_HEADER = %q, want Remote-User", got)
	}
}

func TestProxyAuthTrustedPeers(t *testing.T) {
	do := func(s *Server, method, path, remoteAddr string, headers http.Header, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "https://clrd.example.com"+path, bytes.NewBufferString(body))
		req.RemoteAddr = remoteAddr
		for k, vs := range headers {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		return w
	}

	// 1. Off by default: header ignored even from loopback.
	sOff, srvOff, adminOff := newTest(t)
	call(t, srvOff, "POST", "/api/v1/users", adminOff, map[string]any{"name": "alice"})
	if w := do(sOff, "GET", "/api/v1/notifications", "127.0.0.1:1234", http.Header{"Remote-User": {"alice"}}, ""); w.Code != 401 {
		t.Fatalf("off by default: got %d, want 401", w.Code)
	}

	// 2. ProxyAuthHeader set without TrustedProxies: header ignored even from loopback or private IPs.
	sNoList, err := New(Options{DB: filepath.Join(t.TempDir(), "clrd.db"), ProxyAuthHeader: "Remote-User"})
	if err != nil {
		t.Fatal(err)
	}
	defer sNoList.Close()
	if _, err := sNoList.db.Exec(`INSERT INTO people (id, name, grants, created_at) VALUES ('u1', 'alice', '', 1)`); err != nil {
		t.Fatal(err)
	}
	for _, peer := range []string{"127.0.0.1:1234", "[::1]:1234", "10.0.0.1:1234"} {
		if w := do(sNoList, "GET", "/api/v1/notifications", peer, http.Header{"Remote-User": {"alice"}}, ""); w.Code != 401 {
			t.Fatalf("unlisted proxy %s with empty TrustedProxies: got %d, want 401", peer, w.Code)
		}
	}

	// 3. ProxyAuthHeader + explicit TrustedProxies.
	s, err := New(Options{
		DB:              filepath.Join(t.TempDir(), "clrd.db"),
		BaseURL:         "https://clrd.example.com",
		ProxyAuthHeader: "Remote-User",
		TrustedProxies: []netip.Prefix{
			netip.MustParsePrefix("10.0.0.5/32"),
			netip.MustParsePrefix("172.16.0.0/12"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin := mkToken(t, s, "admin", []string{ScopeAdmin}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()
	call(t, srv, "POST", "/api/v1/users", admin, map[string]any{"name": "alice"})
	// Also create an agent user in people to verify agents cannot sign in via proxy header.
	if _, err := s.db.Exec(`INSERT INTO people (id, name, grants, created_at, kind) VALUES ('ag1', 'bot', '', 1, 'agent')`); err != nil {
		t.Fatal(err)
	}

	// Unlisted peers are rejected (even loopback and other private IPs).
	for _, peer := range []string{"127.0.0.1:1234", "10.0.0.6:1234", "192.168.1.1:1234", "203.0.113.5:1234"} {
		if w := do(s, "GET", "/api/v1/notifications", peer, http.Header{"Remote-User": {"alice"}}, ""); w.Code != 401 {
			t.Fatalf("unlisted peer %s: got %d, want 401", peer, w.Code)
		}
	}

	// Listed peers (exact IP, IPv4-mapped IPv6, CIDR) authenticate alice.
	for _, peer := range []string{"10.0.0.5:1234", "[::ffff:10.0.0.5]:1234", "172.20.1.2:443"} {
		if w := do(s, "GET", "/api/v1/notifications", peer, http.Header{"Remote-User": {"alice"}}, ""); w.Code != 200 {
			t.Fatalf("listed peer %s: got %d (%s), want 200", peer, w.Code, w.Body.String())
		}
	}

	// Duplicate header values are rejected.
	if w := do(s, "GET", "/api/v1/notifications", "10.0.0.5:1234", http.Header{"Remote-User": {"alice", "bob"}}, ""); w.Code != 401 {
		t.Fatalf("duplicate header: got %d, want 401", w.Code)
	}

	// Unknown user and agent user are rejected.
	for _, who := range []string{"", "   ", "nobody", "bot", "Alice"} {
		if w := do(s, "GET", "/api/v1/notifications", "10.0.0.5:1234", http.Header{"Remote-User": {who}}, ""); w.Code != 401 {
			t.Fatalf("user %q: got %d, want 401", who, w.Code)
		}
	}

	// Explicit Bearer token takes precedence; invalid Bearer never falls back to proxy header.
	if w := do(s, "GET", "/api/v1/tokens", "10.0.0.5:1234", http.Header{
		"Authorization": {"Bearer " + admin},
		"Remote-User":   {"alice"},
	}, ""); w.Code != 200 {
		t.Fatalf("explicit admin Bearer with proxy header: got %d, want 200", w.Code)
	}
	if w := do(s, "GET", "/api/v1/notifications", "10.0.0.5:1234", http.Header{
		"Authorization": {"Bearer clrd_wrongtokenvalue123456"},
		"Remote-User":   {"alice"},
	}, ""); w.Code != 401 {
		t.Fatalf("invalid Bearer must not fall back to proxy header: got %d, want 401", w.Code)
	}

	// CSRF protection: cross-origin POST is rejected; same-origin POST is accepted.
	if w := do(s, "POST", "/api/v1/notifications", "10.0.0.5:1234", http.Header{
		"Remote-User":  {"alice"},
		"Origin":       {"https://evil.example"},
		"Content-Type": {"application/json"},
	}, `{"topic":"home","message":"hi"}`); w.Code != 401 {
		t.Fatalf("cross-origin POST with proxy header: got %d, want 401", w.Code)
	}
	if w := do(s, "POST", "/api/v1/notifications", "10.0.0.5:1234", http.Header{
		"Remote-User":  {"alice"},
		"Origin":       {"https://clrd.example.com"},
		"Content-Type": {"application/json"},
	}, `{"topic":"home","message":"hi"}`); w.Code != 200 {
		t.Fatalf("same-origin POST with proxy header: got %d (%s), want 200", w.Code, w.Body.String())
	}

	// ntfy routes never accept ambient proxy auth (protects GET publish from CSRF).
	if w := do(s, "GET", "/home/publish?message=csrf", "10.0.0.5:1234", http.Header{"Remote-User": {"alice"}}, ""); w.Code != 401 {
		t.Fatalf("ntfy GET publish with proxy header: got %d, want 401", w.Code)
	}
}

func TestProxyAuthGrantsAndLifecycle(t *testing.T) {
	s, err := New(Options{
		DB:              filepath.Join(t.TempDir(), "clrd.db"),
		BaseURL:         "https://clrd.example.com",
		ProxyAuthHeader: "Remote-User",
		TrustedProxies:  []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin := mkToken(t, s, "admin", []string{ScopeAdmin}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	// Seed notifications on two topics.
	call(t, srv, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "home", "message": "door open"})
	call(t, srv, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "secret", "message": "classified"})

	// Create alice with read-only grant on "home".
	_, u := call(t, srv, "POST", "/api/v1/users", admin, map[string]any{
		"name":   "alice",
		"grants": []Grant{{Topic: "home", Scopes: []string{ScopeRead}}},
	})
	uid := u["id"].(string)

	proxyReq := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
		req.Header.Set("Remote-User", "alice")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Alice sees only "home", cannot publish, and is not admin.
	code, out := proxyReq("GET", "/api/v1/notifications", "")
	if code != 200 {
		t.Fatalf("alice list: %d %v", code, out)
	}
	items := out["notifications"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["topic"] != "home" {
		t.Fatalf("alice saw %v, want only home", items)
	}
	if code, _ := proxyReq("POST", "/api/v1/notifications", `{"topic":"home","message":"nope"}`); code != 403 {
		t.Fatalf("alice publish on read-only grant: got %d, want 403", code)
	}
	if code, _ := proxyReq("GET", "/api/v1/tokens", ""); code != 403 {
		t.Fatalf("alice admin route: got %d, want 403", code)
	}

	// Updating user grants takes effect immediately on the next proxy request.
	if c, out := call(t, srv, "PUT", "/api/v1/users/"+uid, admin, map[string]any{
		"grants": []Grant{{Topic: "home", Scopes: []string{ScopeRead, ScopePublish}}},
	}); c != 200 {
		t.Fatalf("update user grants: %d %v", c, out)
	}
	if code, _ := proxyReq("POST", "/api/v1/notifications", `{"topic":"home","message":"allowed now"}`); code != 200 {
		t.Fatalf("alice publish after grant update: got %d, want 200", code)
	}

	// Proxy token cannot be rotated or detached.
	proxyID := "proxy-" + uid
	if c, _ := call(t, srv, "POST", "/api/v1/tokens/"+proxyID+"/rotate", admin, nil); c != 409 {
		t.Fatalf("rotate proxy token: got %d, want 409", c)
	}
	if c, _ := call(t, srv, "PUT", "/api/v1/tokens/"+proxyID+"/user", admin, map[string]any{"user": ""}); c != 404 {
		t.Fatalf("detach proxy token: got %d, want 404", c)
	}

	// Deleting a user with another token attached still returns 409.
	_, phoneTok := call(t, srv, "POST", "/api/v1/tokens", admin, map[string]any{
		"name": "alice-phone", "scopes": []string{"read"}, "user": uid,
	})
	if c, _ := call(t, srv, "DELETE", "/api/v1/users/"+uid, admin, nil); c != 409 {
		t.Fatalf("delete user with phone token: got %d, want 409", c)
	}

	// Once the phone token is detached, DELETE /api/v1/users/{id} succeeds and revokes proxy access.
	call(t, srv, "PUT", "/api/v1/tokens/"+phoneTok["id"].(string)+"/user", admin, map[string]any{"user": ""})
	if c, out := call(t, srv, "DELETE", "/api/v1/users/"+uid, admin, nil); c != 204 {
		t.Fatalf("delete user with only proxy token: got %d %v, want 204", c, out)
	}
	if code, _ := proxyReq("GET", "/api/v1/notifications", ""); code != 401 {
		t.Fatalf("alice after user deleted: got %d, want 401", code)
	}
}

func TestProxyAuthConfigDropUser(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "clrd.db")
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"users":[{"name":"alice"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		DB:              dbPath,
		Config:          cfgPath,
		ProxyAuthHeader: "Remote-User",
		TrustedProxies:  []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	}
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.applyConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/notifications", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Remote-User", "alice")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("alice before config drop: %d", w.Code)
	}
	s.Close()

	// Remove alice from CLRD_CONFIG and restart: user and proxy token must be removed.
	if err := os.WriteFile(cfgPath, []byte(`{"users":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.applyConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	w2 := httptest.NewRecorder()
	s2.ServeHTTP(w2, req)
	if w2.Code != 401 {
		t.Fatalf("alice after config drop: %d, want 401", w2.Code)
	}
	var count int
	if err := s2.db.QueryRow(`SELECT COUNT(*) FROM people WHERE name = 'alice'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("people count for alice = %d (%v), want 0", count, err)
	}
}

func TestProxyAuthOverridesCookieAndBlocksCredentialsAndPush(t *testing.T) {
	s, err := New(Options{
		DB:              filepath.Join(t.TempDir(), "clrd.db"),
		BaseURL:         "https://clrd.example.com",
		ProxyAuthHeader: "Remote-User",
		TrustedProxies:  []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin := mkToken(t, s, "admin", []string{ScopeAdmin}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()

	// Seed two topics and create alice with read-only access to "home".
	call(t, srv, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "home", "message": "door open"})
	call(t, srv, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "secret", "message": "vault"})
	call(t, srv, "POST", "/api/v1/users", admin, map[string]any{
		"name":   "alice",
		"grants": []Grant{{Topic: "home", Scopes: []string{ScopeRead}}},
	})

	// Sign a browser in as admin to obtain a valid clrd_session cookie.
	signReq, _ := http.NewRequest("POST", srv.URL+"/api/v1/session", bytes.NewBufferString(`{"token":"`+admin+`"}`))
	signReq.Header.Set("Content-Type", "application/json")
	signReq.Header.Set("Origin", "https://clrd.example.com")
	signResp, err := http.DefaultClient.Do(signReq)
	if err != nil || signResp.StatusCode != 200 {
		t.Fatalf("admin session sign-in: %v %v", signResp, err)
	}
	var adminCookie *http.Cookie
	for _, c := range signResp.Cookies() {
		if c.Name == sessionCookie {
			adminCookie = c
		}
	}
	signResp.Body.Close()
	if adminCookie == nil {
		t.Fatal("missing admin session cookie")
	}

	send := func(method, path string, headers http.Header, cookie *http.Cookie, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
		for k, vs := range headers {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if body != "" && req.Header.Get("Content-Type") == "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1. Trusted proxy header takes precedence over an existing admin clrd_session cookie.
	code, out := send("GET", "/api/v1/notifications", http.Header{"Remote-User": {"alice"}}, adminCookie, "")
	if code != 200 {
		t.Fatalf("proxy alice with admin cookie: %d %v", code, out)
	}
	items := out["notifications"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["topic"] != "home" {
		t.Fatalf("proxy alice with admin cookie saw %v, want only home", items)
	}
	if code, _ := send("GET", "/api/v1/tokens", http.Header{"Remote-User": {"alice"}}, adminCookie, ""); code != 403 {
		t.Fatalf("proxy alice with admin cookie on admin route: got %d, want 403", code)
	}

	// Unknown or duplicate proxy header from a listed proxy fails closed instead of falling back to the admin cookie.
	if code, _ := send("GET", "/api/v1/tokens", http.Header{"Remote-User": {"nobody"}}, adminCookie, ""); code != 401 {
		t.Fatalf("unknown proxy user with admin cookie: got %d, want 401", code)
	}
	if code, _ := send("GET", "/api/v1/tokens", http.Header{"Remote-User": {"alice", "bob"}}, adminCookie, ""); code != 401 {
		t.Fatalf("duplicate proxy header with admin cookie: got %d, want 401", code)
	}

	// Without the proxy header, the admin cookie still works.
	if code, _ := send("GET", "/api/v1/tokens", nil, adminCookie, ""); code != 200 {
		t.Fatalf("admin cookie without proxy header: got %d, want 200", code)
	}

	// 2. Proxy-authenticated user cannot issue persistent credentials (link a phone or approve a browser pairing).
	proxyPostHeaders := http.Header{"Remote-User": {"alice"}, "Origin": {"https://clrd.example.com"}}
	if code, _ := send("POST", "/api/v1/link", proxyPostHeaders, nil, ""); code != 403 {
		t.Fatalf("POST /api/v1/link via proxy auth: got %d, want 403", code)
	}
	pairCode, pairOut := send("POST", "/api/v1/pair", http.Header{"Origin": {"https://clrd.example.com"}}, nil, "")
	if pairCode != 201 {
		t.Fatalf("POST /api/v1/pair: %d %v", pairCode, pairOut)
	}
	if code, _ := send("POST", "/api/v1/pair/"+pairOut["code"].(string)+"/approve", proxyPostHeaders, nil, ""); code != 403 {
		t.Fatalf("POST /api/v1/pair/{code}/approve via proxy auth: got %d, want 403", code)
	}

	// 3. Proxy-authenticated user cannot register a Web Push subscription.
	if code, _ := send("PUT", "/api/v1/push", proxyPostHeaders, nil, `{"endpoint":"https://push.example/sub","keys":{"p256dh":"a","auth":"b"}}`); code != 403 {
		t.Fatalf("PUT /api/v1/push via proxy auth: got %d, want 403", code)
	}
}
