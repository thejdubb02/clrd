package server

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeOIDCProvider struct {
	t      *testing.T
	srv    *httptest.Server
	rsaKey *rsa.PrivateKey
	ecKey  *ecdsa.PrivateKey
	rsaKid string
	ecKid  string

	mu            sync.Mutex
	alg           string // "RS256", "ES256", "none", "HS256"
	badSig        bool
	clientID      string
	clientSecret  string
	overrideIss   string
	overrideAud   any
	overrideAzp   string
	overrideExp   *int64
	overrideNonce *string
	claimName     string
	claimValue    string
	postOnlyAuth  bool // true: advertise and require client_secret_post; false (default): require client_secret_basic only
	lastCode      string
	lastChallenge string
	lastNonce     string
	lastState     string
}

func newFakeOIDCProvider(t *testing.T, clientID, clientSecret string) *fakeOIDCProvider {
	t.Helper()
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ek, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeOIDCProvider{
		t:            t,
		rsaKey:       rk,
		ecKey:        ek,
		rsaKid:       "rsa-1",
		ecKid:        "ec-1",
		alg:          "RS256",
		clientID:     clientID,
		clientSecret: clientSecret,
		claimName:    "preferred_username",
		claimValue:   "alice",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		postOnly := p.postOnlyAuth
		p.mu.Unlock()
		doc := map[string]any{
			"issuer":                 p.srv.URL,
			"authorization_endpoint": p.srv.URL + "/authorize",
			"token_endpoint":         p.srv.URL + "/token",
			"jwks_uri":               p.srv.URL + "/jwks",
		}
		if postOnly {
			doc["token_endpoint_auth_methods_supported"] = []string{"client_secret_post"}
		} else {
			doc["token_endpoint_auth_methods_supported"] = []string{"client_secret_basic"}
		}
		json.NewEncoder(w).Encode(doc)
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		rk, ek, rkid, ekid := p.rsaKey, p.ecKey, p.rsaKid, p.ecKid
		p.mu.Unlock()
		eb := big.NewInt(int64(rk.PublicKey.E)).Bytes()
		x := ek.PublicKey.X.FillBytes(make([]byte, 32))
		y := ek.PublicKey.Y.FillBytes(make([]byte, 32))
		json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{
				{
					"kty": "RSA",
					"use": "sig",
					"alg": "RS256",
					"kid": rkid,
					"n":   base64.RawURLEncoding.EncodeToString(rk.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eb),
				},
				{
					"kty": "EC",
					"use": "sig",
					"alg": "ES256",
					"kid": ekid,
					"crv": "P-256",
					"x":   base64.RawURLEncoding.EncodeToString(x),
					"y":   base64.RawURLEncoding.EncodeToString(y),
				},
			},
		})
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Get("nonce") == "" {
			http.Error(w, "missing params", 400)
			return
		}
		code := "authcode-" + randomString(16)
		p.mu.Lock()
		p.lastCode = code
		p.lastChallenge = q.Get("code_challenge")
		p.lastNonce = q.Get("nonce")
		p.lastState = q.Get("state")
		p.mu.Unlock()
		redir, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, "bad redirect_uri", 400)
			return
		}
		rq := redir.Query()
		rq.Set("code", code)
		rq.Set("state", q.Get("state"))
		redir.RawQuery = rq.Encode()
		http.Redirect(w, r, redir.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if r.FormValue("grant_type") != "authorization_code" || r.FormValue("code") != p.lastCode {
			http.Error(w, "invalid_grant", 400)
			return
		}
		if p.postOnlyAuth {
			if _, _, hasBasic := r.BasicAuth(); hasBasic {
				http.Error(w, "unexpected_basic_auth", 400)
				return
			}
			if r.FormValue("client_id") != p.clientID || r.FormValue("client_secret") != p.clientSecret {
				http.Error(w, "invalid_client", 401)
				return
			}
		} else {
			// Default: Basic-only (as Authelia defaults to client_secret_basic).
			// Reject any form-body secret so credentials are never sent twice.
			if r.FormValue("client_secret") != "" {
				http.Error(w, "secret_in_body_not_allowed", 400)
				return
			}
			bu, bp, ok := r.BasicAuth()
			du, uerr := url.QueryUnescape(bu)
			dp, perr := url.QueryUnescape(bp)
			if !ok || uerr != nil || perr != nil || du != p.clientID || dp != p.clientSecret {
				http.Error(w, "invalid_client", 401)
				return
			}
		}
		// Verify PKCE S256 verifier matches challenge.
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != p.lastChallenge {
			http.Error(w, "bad_pkce", 400)
			return
		}
		idToken := p.signIDTokenLocked()
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "fake-access-token",
			"token_type":   "Bearer",
			"id_token":     idToken,
		})
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeOIDCProvider) signIDTokenLocked() string {
	iss := p.srv.URL
	if p.overrideIss != "" {
		iss = p.overrideIss
	}
	var aud any = p.clientID
	if p.overrideAud != nil {
		aud = p.overrideAud
	}
	exp := time.Now().Add(5 * time.Minute).Unix()
	if p.overrideExp != nil {
		exp = *p.overrideExp
	}
	nonce := p.lastNonce
	if p.overrideNonce != nil {
		nonce = *p.overrideNonce
	}
	claims := map[string]any{
		"iss":       iss,
		"sub":       "sub-" + p.claimValue,
		"aud":       aud,
		"exp":       exp,
		"iat":       time.Now().Unix(),
		"nonce":     nonce,
		p.claimName: p.claimValue,
	}
	if p.overrideAzp != "" {
		claims["azp"] = p.overrideAzp
	}
	hdr := map[string]any{"typ": "JWT", "alg": p.alg}
	if p.alg == "RS256" {
		hdr["kid"] = p.rsaKid
	} else if p.alg == "ES256" {
		hdr["kid"] = p.ecKid
	}
	hb, _ := json.Marshal(hdr)
	pb, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(pb)
	digest := sha256.Sum256([]byte(input))

	var sig []byte
	switch p.alg {
	case "RS256":
		var err error
		sig, err = rsa.SignPKCS1v15(rand.Reader, p.rsaKey, crypto.SHA256, digest[:])
		if err != nil {
			p.t.Fatal(err)
		}
	case "ES256":
		r, s, err := ecdsa.Sign(rand.Reader, p.ecKey, digest[:])
		if err != nil {
			p.t.Fatal(err)
		}
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	case "HS256":
		mac := hmac.New(sha256.New, []byte(p.clientSecret))
		mac.Write([]byte(input))
		sig = mac.Sum(nil)
	case "none":
		sig = nil
	}
	if p.badSig && len(sig) > 0 {
		sig[0] ^= 0xff
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCConfig(t *testing.T) {
	// Off by default.
	o, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if o.OIDCIssuer != "" || o.OIDCClientID != "" || o.OIDCClientSecret != "" || o.OIDCClaim != "" {
		t.Fatalf("default OIDC options not empty: %+v", o)
	}

	// Partial setup is refused.
	partials := []map[string]string{
		{"CLRD_OIDC_ISSUER": "https://auth.example.com"},
		{"CLRD_OIDC_CLIENT_ID": "clrd"},
		{"CLRD_OIDC_CLIENT_SECRET": "secret"},
		{"CLRD_OIDC_CLAIM": "email"},
		{"CLRD_OIDC_ISSUER": "https://auth.example.com", "CLRD_OIDC_CLIENT_ID": "clrd"},
		{"CLRD_OIDC_ISSUER": "https://auth.example.com", "CLRD_OIDC_CLIENT_SECRET": "secret"},
		{"CLRD_OIDC_CLIENT_ID": "clrd", "CLRD_OIDC_CLIENT_SECRET": "secret"},
	}
	for _, tc := range partials {
		t.Run("partial", func(t *testing.T) {
			for k, v := range tc {
				t.Setenv(k, v)
			}
			if _, err := ConfigFromEnv(); err == nil {
				t.Fatalf("partial OIDC config %v accepted", tc)
			}
		})
	}

	// Non-loopback HTTP issuer is refused.
	t.Run("non-loopback-http", func(t *testing.T) {
		t.Setenv("CLRD_OIDC_ISSUER", "http://auth.example.com")
		t.Setenv("CLRD_OIDC_CLIENT_ID", "clrd")
		t.Setenv("CLRD_OIDC_CLIENT_SECRET", "top-secret-value")
		if _, err := ConfigFromEnv(); err == nil {
			t.Fatal("non-loopback http issuer accepted")
		}
	})

	// Valid HTTPS config defaults claim to preferred_username and never exposes secret in effectiveEnv.
	t.Run("valid-https", func(t *testing.T) {
		t.Setenv("CLRD_OIDC_ISSUER", "https://auth.example.com")
		t.Setenv("CLRD_OIDC_CLIENT_ID", "clrd-web")
		t.Setenv("CLRD_OIDC_CLIENT_SECRET", "super-secret-oidc-val")
		o, err := ConfigFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		if o.OIDCClaim != "preferred_username" {
			t.Fatalf("OIDCClaim = %q, want preferred_username", o.OIDCClaim)
		}
		o.DB = filepath.Join(t.TempDir(), "clrd.db")
		s, err := New(o)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		env := s.effectiveEnv()
		if env["CLRD_OIDC_ISSUER"] != "https://auth.example.com" || env["CLRD_OIDC_CLIENT_ID"] != "clrd-web" || env["CLRD_OIDC_CLAIM"] != "preferred_username" {
			t.Fatalf("effectiveEnv = %v", env)
		}
		for k, v := range env {
			if strings.Contains(k, "SECRET") || strings.Contains(v, "super-secret-oidc-val") {
				t.Fatalf("secret leaked in effectiveEnv[%q] = %q", k, v)
			}
		}
	})
}

func TestOIDCDisabledByDefault(t *testing.T) {
	s, srv, _ := newTest(t)
	if s.OIDCEnabled() {
		t.Fatal("OIDCEnabled = true by default")
	}
	for _, path := range []string{"/api/v1/oidc/login", "/api/v1/oidc/callback"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("GET %s when OIDC off: got %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestOIDCFlowAndFailures(t *testing.T) {
	const clientID = "clrd-test-client"
	const clientSecret = "clrd-test-secret-never-log"
	prov := newFakeOIDCProvider(t, clientID, clientSecret)

	var logBuf bytes.Buffer
	s, err := New(Options{
		DB:               filepath.Join(t.TempDir(), "clrd.db"),
		BaseURL:          "https://clrd.example.com",
		Logger:           slog.New(slog.NewTextHandler(&logBuf, nil)),
		OIDCIssuer:       prov.srv.URL,
		OIDCClientID:     clientID,
		OIDCClientSecret: clientSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin := mkToken(t, s, "admin", []string{ScopeAdmin}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()
	// Use srv.URL as BaseURL so redirect_uri points at our test server.
	s.opt.BaseURL = srv.URL

	// Seed topics and users: person alice (read-only on home) and agent bot.
	call(t, srv, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "home", "message": "door open"})
	call(t, srv, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "secret", "message": "classified"})
	_, u := call(t, srv, "POST", "/api/v1/users", admin, map[string]any{
		"name":   "alice",
		"grants": []Grant{{Topic: "home", Scopes: []string{ScopeRead}}},
	})
	aliceID := u["id"].(string)
	if _, err := s.db.Exec(`INSERT INTO people (id, name, grants, created_at, kind) VALUES ('ag1', 'bot', '', 1, 'agent')`); err != nil {
		t.Fatal(err)
	}

	// runLogin performs /api/v1/oidc/login -> provider /authorize -> /api/v1/oidc/callback
	// without following the final redirect from callback, returning the callback response and cookie jar.
	runLogin := func(tamperState bool) (*http.Response, *http.Client) {
		jar, _ := cookiejar.New(nil)
		noRedir := &http.Client{
			Jar: jar,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		// 1. Start login.
		r1, err := noRedir.Get(srv.URL + "/api/v1/oidc/login?next=/app?topic=home")
		if err != nil {
			t.Fatal(err)
		}
		r1.Body.Close()
		if r1.StatusCode != 302 {
			t.Fatalf("login status = %d, want 302", r1.StatusCode)
		}
		authLoc := r1.Header.Get("Location")
		// 2. Follow to fake provider /authorize.
		r2, err := noRedir.Get(authLoc)
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		if r2.StatusCode != 302 {
			t.Fatalf("provider authorize status = %d, want 302", r2.StatusCode)
		}
		cbLoc := r2.Header.Get("Location")
		if tamperState {
			u, _ := url.Parse(cbLoc)
			q := u.Query()
			q.Set("state", "wrong-state")
			u.RawQuery = q.Encode()
			cbLoc = u.String()
		}
		// 3. Hit clrd callback.
		r3, err := noRedir.Get(cbLoc)
		if err != nil {
			t.Fatal(err)
		}
		r3.Body.Close()
		return r3, noRedir
	}

	hasSessionCookie := func(resp *http.Response) *http.Cookie {
		for _, c := range resp.Cookies() {
			if c.Name == sessionCookie && c.Value != "" && c.MaxAge > 0 {
				return c
			}
		}
		return nil
	}

	// Failure cases: every single one must fail login (redirect to error=oidc, no session cookie).
	past := time.Now().Add(-10 * time.Second).Unix()
	wrongNonce := "wrong-nonce-value"
	failCases := []struct {
		name        string
		tamperState bool
		setup       func()
	}{
		{"bad signature", false, func() { prov.badSig = true }},
		{"alg none", false, func() { prov.alg = "none" }},
		{"alg HS256", false, func() { prov.alg = "HS256" }},
		{"wrong issuer", false, func() { prov.overrideIss = "https://other.example.com" }},
		{"wrong audience", false, func() { prov.overrideAud = "other-client" }},
		{"multi audience wrong azp", false, func() { prov.overrideAud = []string{clientID, "other"}; prov.overrideAzp = "other" }},
		{"expired token", false, func() { prov.overrideExp = &past }},
		{"wrong nonce", false, func() { prov.overrideNonce = &wrongNonce }},
		{"wrong state", true, func() {}},
		{"unknown user", false, func() { prov.claimValue = "nobody" }},
		{"agent user", false, func() { prov.claimValue = "bot" }},
	}
	for _, tc := range failCases {
		t.Run("fail/"+tc.name, func(t *testing.T) {
			prov.mu.Lock()
			prov.alg = "RS256"
			prov.badSig = false
			prov.overrideIss = ""
			prov.overrideAud = nil
			prov.overrideAzp = ""
			prov.overrideExp = nil
			prov.overrideNonce = nil
			prov.claimName = "preferred_username"
			prov.claimValue = "alice"
			tc.setup()
			prov.mu.Unlock()

			resp, _ := runLogin(tc.tamperState)
			if resp.StatusCode != 303 {
				t.Fatalf("status = %d, want 303", resp.StatusCode)
			}
			if !strings.Contains(resp.Header.Get("Location"), "error=oidc") {
				t.Fatalf("Location = %q, want error=oidc", resp.Header.Get("Location"))
			}
			if c := hasSessionCookie(resp); c != nil {
				t.Fatalf("unexpected session cookie set on failure: %v", c.Name)
			}
		})
	}

	// Reset provider to valid state and test both RS256 and ES256 happy paths.
	for _, alg := range []string{"RS256", "ES256"} {
		t.Run("ok/"+alg, func(t *testing.T) {
			prov.mu.Lock()
			prov.alg = alg
			prov.badSig = false
			prov.overrideIss = ""
			prov.overrideAud = nil
			prov.overrideAzp = ""
			prov.overrideExp = nil
			prov.overrideNonce = nil
			prov.claimName = "preferred_username"
			prov.claimValue = "alice"
			prov.mu.Unlock()

			resp, client := runLogin(false)
			if resp.StatusCode != 303 || resp.Header.Get("Location") != "/app?topic=home" {
				t.Fatalf("callback: status=%d location=%q, want 303 /app?topic=home", resp.StatusCode, resp.Header.Get("Location"))
			}
			c := hasSessionCookie(resp)
			if c == nil {
				t.Fatal("missing session cookie")
			}
			if c.MaxAge > 7*24*3600 || c.MaxAge <= 0 {
				t.Fatalf("cookie MaxAge = %d, want (0, 7d]", c.MaxAge)
			}

			// Alice sees only "home", cannot publish, and is not admin.
			apiResp, err := client.Get(srv.URL + "/api/v1/notifications")
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			json.NewDecoder(apiResp.Body).Decode(&out)
			apiResp.Body.Close()
			if apiResp.StatusCode != 200 {
				t.Fatalf("list: %d %v", apiResp.StatusCode, out)
			}
			items := out["notifications"].([]any)
			if len(items) != 1 || items[0].(map[string]any)["topic"] != "home" {
				t.Fatalf("alice saw %v, want only home", items)
			}
			adminResp, _ := client.Get(srv.URL + "/api/v1/tokens")
			adminResp.Body.Close()
			if adminResp.StatusCode != 403 {
				t.Fatalf("admin route: got %d, want 403", adminResp.StatusCode)
			}

			// OIDC session cannot link a phone, approve a browser pairing, or register Web Push.
			postJSON := func(method, path, body string) int {
				req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
				req.Header.Set("Origin", srv.URL)
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				r, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				r.Body.Close()
				return r.StatusCode
			}
			if code := postJSON("POST", "/api/v1/link", ""); code != 403 {
				t.Fatalf("POST /api/v1/link: got %d, want 403", code)
			}
			_, pairOut := call(t, srv, "POST", "/api/v1/pair", "", nil)
			if code := postJSON("POST", "/api/v1/pair/"+pairOut["code"].(string)+"/approve", ""); code != 403 {
				t.Fatalf("POST /api/v1/pair/{code}/approve: got %d, want 403", code)
			}
			if code := postJSON("PUT", "/api/v1/push", `{"endpoint":"https://push.example/sub","keys":{"p256dh":"a","auth":"b"}}`); code != 403 {
				t.Fatalf("PUT /api/v1/push: got %d, want 403", code)
			}

			// ntfy route never accepts OIDC session cookie or Bearer of the OIDC cookie token.
			ntfyResp, _ := client.Get(srv.URL + "/home/publish?message=csrf")
			ntfyResp.Body.Close()
			if ntfyResp.StatusCode != 401 {
				t.Fatalf("ntfy GET with OIDC cookie: got %d, want 401", ntfyResp.StatusCode)
			}
			bearerReq, _ := http.NewRequest("GET", srv.URL+"/api/v1/notifications", nil)
			bearerReq.Header.Set("Authorization", "Bearer "+c.Value)
			bearerResp, _ := http.DefaultClient.Do(bearerReq)
			bearerResp.Body.Close()
			if bearerResp.StatusCode != 401 {
				t.Fatalf("OIDC token as Bearer: got %d, want 401", bearerResp.StatusCode)
			}
		})
	}

	// Updating user grants takes effect immediately on the existing OIDC session.
	resp, client := runLogin(false)
	if hasSessionCookie(resp) == nil {
		t.Fatal("missing session cookie")
	}
	reqPub, _ := http.NewRequest("POST", srv.URL+"/api/v1/notifications", strings.NewReader(`{"topic":"home","message":"nope"}`))
	reqPub.Header.Set("Origin", srv.URL)
	reqPub.Header.Set("Content-Type", "application/json")
	rPub, _ := client.Do(reqPub)
	rPub.Body.Close()
	if rPub.StatusCode != 403 {
		t.Fatalf("publish before grant update: got %d, want 403", rPub.StatusCode)
	}
	call(t, srv, "PUT", "/api/v1/users/"+aliceID, admin, map[string]any{
		"grants": []Grant{{Topic: "home", Scopes: []string{ScopeRead, ScopePublish}}},
	})
	reqPub2, _ := http.NewRequest("POST", srv.URL+"/api/v1/notifications", strings.NewReader(`{"topic":"home","message":"allowed"}`))
	reqPub2.Header.Set("Origin", srv.URL)
	reqPub2.Header.Set("Content-Type", "application/json")
	rPub2, _ := client.Do(reqPub2)
	rPub2.Body.Close()
	if rPub2.StatusCode != 200 {
		t.Fatalf("publish after grant update: got %d, want 200", rPub2.StatusCode)
	}

	// Token login still works while OIDC is enabled.
	if code, _ := call(t, srv, "POST", "/api/v1/session", "", map[string]string{"token": admin}); code != 200 {
		t.Fatalf("token login while OIDC enabled: got %d, want 200", code)
	}

	// Deleting alice succeeds even with active OIDC sessions and revokes them immediately.
	if code, _ := call(t, srv, "DELETE", "/api/v1/users/"+aliceID, admin, nil); code != 204 {
		t.Fatalf("delete user with OIDC session: got %d, want 204", code)
	}
	afterDel, _ := client.Get(srv.URL + "/api/v1/notifications")
	afterDel.Body.Close()
	if afterDel.StatusCode != 401 {
		t.Fatalf("OIDC session after user deleted: got %d, want 401", afterDel.StatusCode)
	}

	// Never log codes, tokens or client secret.
	logs := logBuf.String()
	for _, secret := range []string{clientSecret, prov.lastCode, "fake-access-token"} {
		if secret != "" && strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into logs:\n%s", secret, logs)
		}
	}
}

func TestOIDCCustomClaimKeyRotationSignOutAndExpiry(t *testing.T) {
	const clientID = "clrd-custom"
	const clientSecret = "clrd-custom-secret"
	prov := newFakeOIDCProvider(t, clientID, clientSecret)
	prov.claimName = "email"
	prov.claimValue = "alice@example.com"

	s, err := New(Options{
		DB:               filepath.Join(t.TempDir(), "clrd.db"),
		Logger:           slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		OIDCIssuer:       prov.srv.URL,
		OIDCClientID:     clientID,
		OIDCClientSecret: clientSecret,
		OIDCClaim:        "email",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin := mkToken(t, s, "admin", []string{ScopeAdmin}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()
	s.opt.BaseURL = srv.URL
	s.baseSet = true

	call(t, srv, "POST", "/api/v1/users", admin, map[string]any{"name": "alice@example.com"})

	login := func() (*http.Client, string) {
		jar, _ := cookiejar.New(nil)
		noRedir := &http.Client{
			Jar:           jar,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		r1, err := noRedir.Get(srv.URL + "/api/v1/oidc/login")
		if err != nil {
			t.Fatal(err)
		}
		r1.Body.Close()
		r2, err := noRedir.Get(r1.Header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		cbURL := r2.Header.Get("Location")
		r3, err := noRedir.Get(cbURL)
		if err != nil {
			t.Fatal(err)
		}
		r3.Body.Close()
		if r3.StatusCode != 303 || r3.Header.Get("Location") != "/app" {
			t.Fatalf("callback: status=%d loc=%q, want 303 /app", r3.StatusCode, r3.Header.Get("Location"))
		}
		return noRedir, cbURL
	}

	// First login populates JWKS cache.
	client, cbURL := login()
	r, _ := client.Get(srv.URL + "/api/v1/notifications")
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("notifications after custom claim login: %d", r.StatusCode)
	}

	// Replaying the same callback URL fails.
	replay, _ := client.Get(cbURL)
	replay.Body.Close()
	if replay.StatusCode != 303 || !strings.Contains(replay.Header.Get("Location"), "error=oidc") {
		t.Fatalf("replayed callback: status=%d loc=%q, want 303 error=oidc", replay.StatusCode, replay.Header.Get("Location"))
	}

	// Sign-out revokes the OIDC session token.
	delReq, _ := http.NewRequest("DELETE", srv.URL+"/api/v1/session", nil)
	delReq.Header.Set("Origin", srv.URL)
	delResp, _ := client.Do(delReq)
	delResp.Body.Close()
	if delResp.StatusCode != 204 {
		t.Fatalf("DELETE /api/v1/session: got %d, want 204", delResp.StatusCode)
	}
	afterSignOut, _ := client.Get(srv.URL + "/api/v1/notifications")
	afterSignOut.Body.Close()
	if afterSignOut.StatusCode != 401 {
		t.Fatalf("after sign-out: got %d, want 401", afterSignOut.StatusCode)
	}

	// Rotate RSA signing key on provider: clrd refreshes JWKS and login succeeds.
	newKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	prov.mu.Lock()
	prov.rsaKey = newKey
	prov.rsaKid = "rsa-2"
	prov.mu.Unlock()

	client2, _ := login()
	// Check stored OIDC token expiry is at most 7 days from now, and expiring it rejects requests.
	var tokID string
	var expiresMS int64
	if err := s.db.QueryRow(`SELECT id, expires_at FROM tokens WHERE id LIKE 'oidc-%' ORDER BY created_at DESC LIMIT 1`).Scan(&tokID, &expiresMS); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(fromMS(expiresMS)); d <= 0 || d > 7*24*time.Hour+time.Minute {
		t.Fatalf("OIDC session TTL = %v, want <= 7d", d)
	}
	if _, err := s.db.Exec(`UPDATE tokens SET expires_at = ? WHERE id = ?`, ms(time.Now().Add(-time.Second)), tokID); err != nil {
		t.Fatal(err)
	}
	expiredResp, _ := client2.Get(srv.URL + "/api/v1/notifications")
	expiredResp.Body.Close()
	if expiredResp.StatusCode != 401 {
		t.Fatalf("expired OIDC session: got %d, want 401", expiredResp.StatusCode)
	}
}

func TestOIDCTokenEndpointPostFallback(t *testing.T) {
	// Providers that advertise only client_secret_post still work.
	const clientID = "clrd-post:id"
	const clientSecret = "clrd+post/secret=1"
	prov := newFakeOIDCProvider(t, clientID, clientSecret)
	prov.postOnlyAuth = true

	s, err := New(Options{
		DB:               filepath.Join(t.TempDir(), "clrd.db"),
		Logger:           slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		OIDCIssuer:       prov.srv.URL,
		OIDCClientID:     clientID,
		OIDCClientSecret: clientSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin := mkToken(t, s, "admin", []string{ScopeAdmin}, nil)
	srv := httptest.NewServer(s)
	defer srv.Close()
	s.opt.BaseURL = srv.URL
	s.baseSet = true

	call(t, srv, "POST", "/api/v1/users", admin, map[string]any{"name": "alice"})

	jar, _ := cookiejar.New(nil)
	noRedir := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	r1, err := noRedir.Get(srv.URL + "/api/v1/oidc/login")
	if err != nil {
		t.Fatal(err)
	}
	r1.Body.Close()
	r2, err := noRedir.Get(r1.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	r3, err := noRedir.Get(r2.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	r3.Body.Close()
	if r3.StatusCode != 303 || r3.Header.Get("Location") != "/app" {
		t.Fatalf("client_secret_post callback: status=%d loc=%q, want 303 /app", r3.StatusCode, r3.Header.Get("Location"))
	}
}
