package server

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// OpenID Connect web sign-in (#1119): authorization code flow with PKCE,
// state and nonce. Off by default. Sessions share proxy-auth limits (read and
// publish, approve denied, never admin, access from people.grants on every
// request, no phone linking, pairing approval or Web Push) and last at most 7
// days.

const (
	oidcCookie       = "clrd_oidc"
	oidcFlowTTL      = 10 * time.Minute
	oidcSessionTTL   = 7 * 24 * time.Hour
	oidcMaxFlows     = 1024
	oidcDiscoveryTTL = time.Hour
	oidcJWKSTTL      = 5 * time.Minute
	oidcDefaultClaim = "preferred_username"
)

type oidcClient struct {
	issuer       string
	clientID     string
	clientSecret string
	claim        string
	allowHTTP    bool // true only when issuer is http on loopback
	http         *http.Client

	mu           sync.Mutex
	doc          *oidcDiscovery
	docAt        time.Time
	keys         []oidcJWK
	keysAt       time.Time
	refreshLimit *limiter
	flows        map[string]oidcFlow
}

type oidcDiscovery struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	JWKSURI                           string   `json:"jwks_uri"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
}

type oidcJWK struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type oidcFlow struct {
	state       string
	nonce       string
	verifier    string
	redirectURI string
	next        string
	created     time.Time
}

func checkOIDCConfig(issuer, clientID, clientSecret, claim string) (*oidcClient, error) {
	issuer = strings.TrimSpace(issuer)
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	claim = strings.TrimSpace(claim)
	if issuer == "" && clientID == "" && clientSecret == "" && claim == "" {
		return nil, nil
	}
	if issuer == "" || clientID == "" || clientSecret == "" {
		return nil, errors.New("CLRD_OIDC_*: partial setup; set CLRD_OIDC_ISSUER, CLRD_OIDC_CLIENT_ID and CLRD_OIDC_CLIENT_SECRET together")
	}
	allowHTTP, err := checkOIDCURL(issuer, true, false)
	if err != nil {
		return nil, fmt.Errorf("CLRD_OIDC_ISSUER: %w", err)
	}
	if claim == "" {
		claim = oidcDefaultClaim
	}
	return &oidcClient{
		issuer:       issuer,
		clientID:     clientID,
		clientSecret: clientSecret,
		claim:        claim,
		allowHTTP:    allowHTTP,
		http: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		refreshLimit: newLimiter(10, time.Minute),
		flows:        map[string]oidcFlow{},
	}, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// checkOIDCURL validates an OIDC issuer or endpoint URL. Only https is
// allowed, except http on loopback when allowLoopbackHTTP is true.
func checkOIDCURL(raw string, allowLoopbackHTTP, allowQuery bool) (isHTTP bool, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || (!allowQuery && u.RawQuery != "") {
		return false, fmt.Errorf("invalid URL %q", raw)
	}
	switch u.Scheme {
	case "https":
		return false, nil
	case "http":
		if allowLoopbackHTTP && isLoopbackHost(u.Hostname()) {
			return true, nil
		}
		return false, errors.New("must use https (http is allowed only for loopback)")
	default:
		return false, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
}

// OIDCEnabled reports whether OpenID Connect web sign-in is configured.
func (s *Server) OIDCEnabled() bool { return s.oidc != nil }

func (s *Server) oidcRoutes() {
	s.route("GET /api/v1/oidc/login", s.handleOIDCLogin)
	s.route("GET /api/v1/oidc/callback", s.handleOIDCCallback)
}

func (s *Server) setOIDCCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     oidcCookie,
		Value:    value,
		Path:     s.Path("/api/v1/oidc"),
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.https(r) || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}

func (s *Server) oidcFail(w http.ResponseWriter, r *http.Request, next, reason string) error {
	s.log.Warn("oidc sign-in failed", "reason", reason)
	u, err := url.Parse(safeNext(next))
	if err != nil {
		u = &url.URL{Path: "/app"}
	}
	q := u.Query()
	q.Set("error", "oidc")
	u.RawQuery = q.Encode()
	http.Redirect(w, r, s.Path(u.String()), http.StatusSeeOther)
	return nil
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) error {
	if s.oidc == nil {
		return errf(404, "not_found", "OpenID Connect sign-in is not configured")
	}
	w.Header().Set("Cache-Control", "no-store")
	next := safeNext(r.URL.Query().Get("next"))
	doc, err := s.oidc.discovery(r.Context())
	if err != nil {
		return s.oidcFail(w, r, next, "discovery failed")
	}
	txID := randomString(32)
	state := randomString(32)
	nonce := randomString(32)
	verifier := randomString(43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	redirectURI := s.baseFor(r) + "/api/v1/oidc/callback"

	s.oidc.saveFlow(txID, oidcFlow{
		state:       state,
		nonce:       nonce,
		verifier:    verifier,
		redirectURI: redirectURI,
		next:        next,
		created:     time.Now(),
	})
	s.setOIDCCookie(w, r, txID, int(oidcFlowTTL/time.Second))

	authURL, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return s.oidcFail(w, r, next, "bad authorization endpoint")
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", s.oidc.clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()
	http.Redirect(w, r, authURL.String(), http.StatusFound)
	return nil
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) error {
	if s.oidc == nil {
		return errf(404, "not_found", "OpenID Connect sign-in is not configured")
	}
	w.Header().Set("Cache-Control", "no-store")
	s.setOIDCCookie(w, r, "", -1)

	c, err := r.Cookie(oidcCookie)
	if err != nil || c.Value == "" {
		return s.oidcFail(w, r, "/app", "missing flow cookie")
	}
	flow, ok := s.oidc.takeFlow(c.Value)
	if !ok {
		return s.oidcFail(w, r, "/app", "unknown or expired flow")
	}
	if provErr := r.URL.Query().Get("error"); provErr != "" {
		return s.oidcFail(w, r, flow.next, "provider error")
	}
	gotState := r.URL.Query().Get("state")
	if subtle.ConstantTimeCompare([]byte(gotState), []byte(flow.state)) != 1 {
		return s.oidcFail(w, r, flow.next, "state mismatch")
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		return s.oidcFail(w, r, flow.next, "missing code")
	}
	idToken, err := s.oidc.exchange(r.Context(), code, flow.redirectURI, flow.verifier)
	if err != nil {
		return s.oidcFail(w, r, flow.next, "token exchange failed")
	}
	name, err := s.oidc.verifyIDToken(r.Context(), idToken, flow.nonce)
	if err != nil {
		return s.oidcFail(w, r, flow.next, err.Error())
	}
	if err := s.startOIDCSession(w, r, name); err != nil {
		return s.oidcFail(w, r, flow.next, err.Error())
	}
	http.Redirect(w, r, s.Path(flow.next), http.StatusSeeOther)
	return nil
}

func (c *oidcClient) saveFlow(id string, f oidcFlow) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cutoff := f.created.Add(-oidcFlowTTL)
	for k, v := range c.flows {
		if v.created.Before(cutoff) {
			delete(c.flows, k)
		}
	}
	if len(c.flows) >= oidcMaxFlows {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.flows {
			if oldestKey == "" || v.created.Before(oldestTime) {
				oldestKey, oldestTime = k, v.created
			}
		}
		if oldestKey != "" {
			delete(c.flows, oldestKey)
		}
	}
	c.flows[id] = f
}

func (c *oidcClient) takeFlow(id string) (oidcFlow, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, ok := c.flows[id]
	delete(c.flows, id)
	if !ok || time.Since(f.created) > oidcFlowTTL {
		return oidcFlow{}, false
	}
	return f, true
}

func (c *oidcClient) discovery(ctx context.Context) (*oidcDiscovery, error) {
	c.mu.Lock()
	if c.doc != nil && time.Since(c.docAt) < oidcDiscoveryTTL {
		d := *c.doc
		c.mu.Unlock()
		return &d, nil
	}
	c.mu.Unlock()

	endpoint := strings.TrimRight(c.issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discovery status %d", resp.StatusCode)
	}
	var doc oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&doc); err != nil {
		return nil, err
	}
	if doc.Issuer != c.issuer {
		return nil, errors.New("discovery issuer mismatch")
	}
	if _, err := checkOIDCURL(doc.AuthorizationEndpoint, c.allowHTTP, true); err != nil {
		return nil, fmt.Errorf("bad authorization_endpoint: %w", err)
	}
	if _, err := checkOIDCURL(doc.TokenEndpoint, c.allowHTTP, true); err != nil {
		return nil, fmt.Errorf("bad token_endpoint: %w", err)
	}
	if _, err := checkOIDCURL(doc.JWKSURI, c.allowHTTP, true); err != nil {
		return nil, fmt.Errorf("bad jwks_uri: %w", err)
	}
	c.mu.Lock()
	c.doc = &doc
	c.docAt = time.Now()
	c.mu.Unlock()
	return &doc, nil
}

func (c *oidcClient) exchange(ctx context.Context, code, redirectURI, verifier string) (string, error) {
	doc, err := c.discovery(ctx)
	if err != nil {
		return "", err
	}
	usePost := len(doc.TokenEndpointAuthMethodsSupported) > 0 &&
		!slices.Contains(doc.TokenEndpointAuthMethodsSupported, "client_secret_basic") &&
		slices.Contains(doc.TokenEndpointAuthMethodsSupported, "client_secret_post")
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	if usePost {
		form.Set("client_id", c.clientID)
		form.Set("client_secret", c.clientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	if !usePost {
		// RFC 6749 section 2.3.1: client_secret_basic encodes id and secret with
		// application/x-www-form-urlencoded before HTTP Basic base64, and does
		// not repeat the secret in the form body.
		req.SetBasicAuth(url.QueryEscape(c.clientID), url.QueryEscape(c.clientSecret))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint status %d", resp.StatusCode)
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&tok); err != nil {
		return "", err
	}
	if tok.IDToken == "" {
		return "", errors.New("missing id_token")
	}
	return tok.IDToken, nil
}

func (c *oidcClient) jwks(ctx context.Context, force bool) ([]oidcJWK, error) {
	c.mu.Lock()
	if !force && c.keys != nil && time.Since(c.keysAt) < oidcJWKSTTL {
		keys := c.keys
		c.mu.Unlock()
		return keys, nil
	}
	c.mu.Unlock()

	doc, err := c.discovery(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.JWKSURI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks status %d", resp.StatusCode)
	}
	var set struct {
		Keys []oidcJWK `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&set); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.keys = set.Keys
	c.keysAt = time.Now()
	c.mu.Unlock()
	return set.Keys, nil
}

func (c *oidcClient) verifyIDToken(ctx context.Context, raw, expectedNonce string) (string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed id_token")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", errors.New("bad id_token header")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return "", errors.New("bad id_token header json")
	}
	if hdr.Alg != "RS256" && hdr.Alg != "ES256" {
		return "", errors.New("unsupported id_token alg")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) == 0 {
		return "", errors.New("bad id_token signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := c.verifySig(ctx, hdr.Alg, hdr.Kid, digest[:], sig); err != nil {
		return "", err
	}

	payBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("bad id_token payload")
	}
	var claims map[string]any
	if err := json.Unmarshal(payBytes, &claims); err != nil {
		return "", errors.New("bad id_token payload json")
	}
	if iss, _ := claims["iss"].(string); iss != c.issuer {
		return "", errors.New("wrong issuer")
	}
	if !oidcMatchAud(claims["aud"], claims["azp"], c.clientID) {
		return "", errors.New("wrong audience")
	}
	exp, ok := claims["exp"].(float64)
	if !ok || time.Now().Unix() >= int64(exp) {
		return "", errors.New("token expired")
	}
	if rawNbf, hasNbf := claims["nbf"]; hasNbf {
		nbf, ok := rawNbf.(float64)
		if !ok || time.Now().Unix() < int64(nbf) {
			return "", errors.New("token not yet valid")
		}
	}
	if sub, _ := claims["sub"].(string); sub == "" {
		return "", errors.New("missing sub")
	}
	nonce, _ := claims["nonce"].(string)
	if subtle.ConstantTimeCompare([]byte(nonce), []byte(expectedNonce)) != 1 {
		return "", errors.New("wrong nonce")
	}
	name, _ := claims[c.claim].(string)
	if strings.TrimSpace(name) == "" {
		return "", errors.New("missing name claim")
	}
	return name, nil
}

func oidcMatchAud(aud, azp any, clientID string) bool {
	switch v := aud.(type) {
	case string:
		return v == clientID
	case []any:
		found := false
		for _, item := range v {
			if s, ok := item.(string); ok && s == clientID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
		if len(v) > 1 {
			azpStr, _ := azp.(string)
			return azpStr == clientID
		}
		return true
	default:
		return false
	}
}

func (c *oidcClient) verifySig(ctx context.Context, alg, kid string, digest, sig []byte) error {
	keys, err := c.jwks(ctx, false)
	if err != nil {
		return errors.New("jwks fetch failed")
	}
	if verifyWithJWKS(keys, alg, kid, digest, sig) {
		return nil
	}
	if c.refreshLimit.take("jwks", time.Now()) == 0 {
		keys, err = c.jwks(ctx, true)
		if err == nil && verifyWithJWKS(keys, alg, kid, digest, sig) {
			return nil
		}
	}
	return errors.New("bad signature")
}

func verifyWithJWKS(keys []oidcJWK, alg, kid string, digest, sig []byte) bool {
	for _, k := range keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if k.Alg != "" && k.Alg != alg {
			continue
		}
		if kid != "" && k.Kid != kid {
			continue
		}
		switch alg {
		case "RS256":
			if k.Kty == "RSA" && verifyRS256(k, digest, sig) {
				return true
			}
		case "ES256":
			if k.Kty == "EC" && k.Crv == "P-256" && verifyES256(k, digest, sig) {
				return true
			}
		}
	}
	return false
}

func verifyRS256(k oidcJWK, digest, sig []byte) bool {
	nb, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil || len(nb) == 0 {
		return false
	}
	eb, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil || len(eb) == 0 || len(eb) > 4 {
		return false
	}
	var e int
	for _, b := range eb {
		e = e<<8 | int(b)
	}
	n := new(big.Int).SetBytes(nb)
	if e <= 1 || n.BitLen() < 1024 {
		return false
	}
	pub := &rsa.PublicKey{N: n, E: e}
	return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest, sig) == nil
}

func verifyES256(k oidcJWK, digest, sig []byte) bool {
	if len(sig) != 64 {
		return false
	}
	xb, err := base64.RawURLEncoding.DecodeString(k.X)
	if err != nil || len(xb) == 0 || len(xb) > 32 {
		return false
	}
	yb, err := base64.RawURLEncoding.DecodeString(k.Y)
	if err != nil || len(yb) == 0 || len(yb) > 32 {
		return false
	}
	var pt [65]byte
	pt[0] = 0x04
	copy(pt[1+32-len(xb):33], xb)
	copy(pt[33+32-len(yb):65], yb)
	if _, err := ecdh.P256().NewPublicKey(pt[:]); err != nil {
		return false
	}
	pub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(xb),
		Y:     new(big.Int).SetBytes(yb),
	}
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	return ecdsa.Verify(pub, digest, r, s)
}

// startOIDCSession creates a 7-day web session for person name, with the same
// limits as a proxy session.
func (s *Server) startOIDCSession(w http.ResponseWriter, r *http.Request, name string) error {
	ctx := context.WithoutCancel(r.Context())
	var uid, uname string
	if err := s.db.QueryRowContext(ctx, `SELECT id, name FROM people WHERE name = ? AND kind = 'person'`, name).Scan(&uid, &uname); err != nil {
		return errors.New("unknown user")
	}
	id := "oidc-" + randomString(12)
	raw := tokenPrefix + randomString(32)
	created := now()
	expires := created.Add(oidcSessionTTL)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO tokens (id, name, hash, scopes, topics, grants, created_at, approve, user_id, expires_at)
	  VALUES (?,?,?,?,?,?,?,?,?,?)`,
		id, uname, hashToken(raw), ScopeRead+","+ScopePublish, "", "", ms(created), ApproveDenied, uid, ms(expires)); err != nil {
		return err
	}
	s.capOIDCSessions(ctx, uid)
	if err := s.endSession(r, id); err != nil {
		s.log.Warn("end old session", "err", err)
	}
	s.setCookie(w, r, raw, int(oidcSessionTTL/time.Second))
	return nil
}

func (s *Server) capOIDCSessions(ctx context.Context, uid string) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tokens WHERE user_id = ? AND id LIKE 'oidc-%'
	  ORDER BY COALESCE(last_seen_at, created_at) DESC, rowid DESC LIMIT -1 OFFSET ?`, uid, maxSessions)
	if err != nil {
		s.log.Warn("cap oidc sessions", "err", err)
		return
	}
	var old []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			old = append(old, id)
		}
	}
	rows.Close()
	for _, id := range old {
		if err := s.DeleteToken(ctx, id); err != nil && !isNotFound(err) {
			s.log.Warn("cap oidc sessions", "err", err)
		}
	}
}
