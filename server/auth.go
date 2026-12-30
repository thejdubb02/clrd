package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Token scopes (spec section 4).
const (
	ScopePublish = "publish"
	ScopeRead    = "read"
	ScopeAdmin   = "admin"
)

const tokenPrefix = "clrd_"

// ntfyTokenPrefix: tokens imported from ntfy keep working (issue #117).
const ntfyTokenPrefix = "tk_"

func isToken(raw string) bool {
	return strings.HasPrefix(raw, tokenPrefix) || strings.HasPrefix(raw, ntfyTokenPrefix)
}

const sessionCookie = "clrd_session"

// Grant is one per-topic rule (spec section 4). Topic is a name or a
// pattern with *, matched ignoring case; Scopes is read and/or publish, empty
// for deny. The first grant that matches decides.
type Grant struct {
	Topic  string   `json:"topic"`
	Scopes []string `json:"scopes"`
}

// Token is an API token. Name is the device name shown as state_by.
type Token struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	Topics     []string   `json:"topics"`           // empty = every topic
	Grants     []Grant    `json:"grants,omitempty"` // set = only these, in order
	Approve    string     `json:"approve"`          // may it answer approval requests: allowed or denied (#187)
	User       string     `json:"user,omitempty"`   // the person it belongs to (#143), "" for none
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	ExpiresAt  *time.Time `json:"expires_at"` // when it stops working (#846), nil for never
	view       *view      // its subscriptions filter once loaded (subs.go); nil until then
	union      []*Token   // set: may what any of these may (an admin's ?for=<user>, subs.go)
	follow     bool       // subscribed=mine: a typed-in token with no user follows its own set (#764)
	hash       string     // its secret's hash as loaded: a rotate since changes it (#119)
	ends       time.Time  // the first expiry of it or any token it is signed in under, zero for never (tokenWhere)
}

// expired reports whether t, or a token it is signed in under, has expired.
func (t *Token) expired() bool { return !t.ends.IsZero() && !time.Now().Before(t.ends) }

// limited reports whether the token is held to some topics.
func (t *Token) limited() bool { return len(t.Topics) > 0 || len(t.Grants) > 0 || len(t.union) > 0 }

// Limited is limited for the web pages: such a token cannot change server-wide settings.
func (t *Token) Limited() bool { return t.limited() }

// IsProxy reports whether the token represents a trusted-proxy sign-in (#1054).
func (t *Token) IsProxy() bool { return t != nil && strings.HasPrefix(t.ID, "proxy-") }

// IsOIDC reports whether the token represents an OpenID Connect web session (#1119).
func (t *Token) IsOIDC() bool { return t != nil && strings.HasPrefix(t.ID, "oidc-") }

// IsWebOnly reports whether the token is a proxy or OIDC web session, which
// cannot link a phone, approve a browser pairing or register Web Push.
func (t *Token) IsWebOnly() bool { return t.IsProxy() || t.IsOIDC() }

// may reports whether the token may use scope on topic. Topic "" asks only
// about the scope. Every topic check goes through here.
func (t *Token) may(scope, topic string) bool {
	if !t.Has(scope) {
		return false
	}
	if topic == "" {
		return true
	}
	if len(t.union) > 0 {
		return slices.ContainsFunc(t.union, func(u *Token) bool { return u.may(scope, topic) })
	}
	if len(t.Grants) > 0 {
		// A grant matches in any case, as ntfy's rules do, so a deny on
		// "secret" also holds for "SECRET". But topics are case-sensitive, so
		// a match only in another case can only deny, never allow: one that
		// would allow is skipped, so a later grant in the topic's case decides (#458).
		lt := strings.ToLower(topic)
		for _, g := range t.Grants {
			if ok, _ := path.Match(strings.ToLower(g.Topic), lt); ok {
				has := slices.Contains(g.Scopes, scope)
				if exact, _ := path.Match(g.Topic, topic); exact || !has {
					return exact && has
				}
			}
		}
		return false
	}
	return len(t.Topics) == 0 || slices.Contains(t.Topics, topic)
}

// Allows reports whether the token may use topic at all, read or publish.
func (t *Token) Allows(topic string) bool {
	return t.may(ScopeRead, topic) || t.may(ScopePublish, topic)
}

// Has reports whether the token holds scope (admin holds all).
func (t *Token) Has(scope string) bool {
	return slices.Contains(t.Scopes, scope) || slices.Contains(t.Scopes, ScopeAdmin)
}

func (t *Token) need(scope, topic string) error {
	if t == nil {
		return errf(401, "unauthorized", noToken)
	}
	if !t.Has(scope) {
		return errf(403, "forbidden", "token lacks the %s scope", scope)
	}
	if !t.may(scope, topic) {
		return errf(403, "forbidden", "token may not %s topic %q", scope, topic)
	}
	return nil
}

// needFullAdmin: a topic-limited admin could otherwise mint an unlimited token.
func (t *Token) needFullAdmin() error {
	if err := t.need(ScopeAdmin, ""); err != nil {
		return err
	}
	if t.limited() {
		return errf(403, "forbidden", "managing tokens needs an admin token without a topic list")
	}
	return nil
}

var grantPattern = regexp.MustCompile(`^[A-Za-z0-9_*-]{1,64}$`)

// checkToken validates a token before it is stored.
func checkToken(t *Token) error {
	if t.Name == "" {
		return errf(400, "bad_request", "name required")
	}
	if len(t.Scopes) == 0 {
		return errf(400, "bad_request", "at least one scope required")
	}
	for _, sc := range t.Scopes {
		if sc != ScopePublish && sc != ScopeRead && sc != ScopeAdmin {
			return errf(400, "bad_request", "unknown scope %q", sc)
		}
	}
	for _, tp := range t.Topics {
		if err := validTopic(tp); err != nil {
			return err
		}
	}
	if err := checkApprove(t.Approve); err != nil {
		return err
	}
	if t.ExpiresAt != nil && !t.ExpiresAt.After(time.Now()) {
		return errf(400, "bad_request", "expires must be in the future")
	}
	if len(t.Grants) == 0 {
		return nil
	}
	if len(t.Topics) > 0 || slices.Contains(t.Scopes, ScopeAdmin) {
		return errf(400, "bad_request", "grants cannot go with topics or the admin scope")
	}
	return checkGrants(t.Grants, t.Scopes)
}

// checkGrants: each grant names a topic pattern and only read or publish
// scopes from held.
func checkGrants(gs []Grant, held []string) error {
	for _, g := range gs {
		if !grantPattern.MatchString(g.Topic) {
			return errf(400, "bad_request", "bad grant topic %q", g.Topic)
		}
		for _, sc := range g.Scopes {
			if (sc != ScopePublish && sc != ScopeRead) || !slices.Contains(held, sc) {
				return errf(400, "bad_request", "grant scope %q must be read or publish and held by the token", sc)
			}
		}
	}
	return nil
}

// insertToken stores t with the hash of its secret.
func insertToken(ctx context.Context, db execer, t *Token, hash string) error {
	if t.Approve == "" {
		t.Approve = ApproveDenied // a script or agent token, unless the user says otherwise (#187)
	}
	if err := checkToken(t); err != nil {
		return err
	}
	if t.Topics == nil {
		t.Topics = []string{}
	}
	grants := ""
	if len(t.Grants) > 0 {
		b, _ := json.Marshal(t.Grants)
		grants = string(b)
	}
	var expires any
	if t.ExpiresAt != nil {
		expires = ms(*t.ExpiresAt)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO tokens (id, name, hash, scopes, topics, grants, created_at, approve, user_id, expires_at) VALUES (?,?,?,?,?,?,?,?,NULLIF(?, ''),?)`,
		t.ID, t.Name, hash, strings.Join(t.Scopes, ","), strings.Join(t.Topics, ","), grants, ms(t.CreatedAt), t.Approve, t.User, expires)
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY") { // user_id is the only foreign key
		return errf(400, "bad_request", "no user %q", t.User)
	}
	return err
}

type execer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func randomString(n int) string {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	out := make([]byte, 0, n)
	buf := make([]byte, 1)
	for len(out) < n {
		rand.Read(buf)
		if buf[0] < 248 { // 248 = 4*62, keeps the draw uniform
			out = append(out, alphabet[buf[0]%62])
		}
	}
	return string(out)
}

func hashToken(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

func splitList(s string) []string {
	out := []string{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// CreateToken stores a new token and returns it with its secret value,
// which is shown once and never stored.
func (s *Server) CreateToken(ctx context.Context, name, approve string, scopes, topics []string) (*Token, string, error) {
	return s.CreateTokenExpiring(ctx, name, approve, "", scopes, topics)
}

// CreateTokenExpiring is CreateToken with an expiry: "" for never, or as
// ParseExpiry takes it (#846).
func (s *Server) CreateTokenExpiring(ctx context.Context, name, approve, expires string, scopes, topics []string) (*Token, string, error) {
	at, err := ParseExpiry(expires)
	if err != nil {
		return nil, "", err
	}
	return s.createToken(ctx, &Token{Name: name, Scopes: scopes, Topics: topics, Approve: approve, ExpiresAt: at})
}

// ParseExpiry reads a token expiry (#846): "" for never, a duration from
// now as ntfy's --expires takes it ("30d", "12h"), or an RFC 3339 time.
func ParseExpiry(v string) (*time.Time, error) {
	if v = strings.TrimSpace(v); v == "" {
		return nil, nil
	}
	at, err := time.Parse(time.RFC3339, v)
	if err != nil {
		d, derr := parseDuration(v)
		if derr != nil || d <= 0 {
			return nil, errf(400, "bad_request", "expires %q: want a duration like 30d or 12h, or a time like 2027-01-31T00:00:00Z", v)
		}
		at = time.Now().Add(d)
	}
	at = at.UTC().Truncate(time.Millisecond)
	return &at, nil
}

func (s *Server) createToken(ctx context.Context, t *Token) (*Token, string, error) {
	raw := tokenPrefix + randomString(32)
	t.ID, t.CreatedAt, t.hash = randomString(12), now(), hashToken(raw)
	if err := insertToken(ctx, s.db, t, t.hash); err != nil {
		return nil, "", err
	}
	return t, raw, nil
}

const tokenCols = `id, name, scopes, topics, grants, created_at, last_seen_at, approve, COALESCE(user_id, ''), hash, expires_at`

func scanToken(r scanner) (*Token, error) {
	var t Token
	var scopes, topics, grants string
	var created int64
	var seen, expires sql.NullInt64
	if err := r.Scan(&t.ID, &t.Name, &scopes, &topics, &grants, &created, &seen, &t.Approve, &t.User, &t.hash, &expires); err != nil {
		return nil, err
	}
	if grants != "" {
		if err := json.Unmarshal([]byte(grants), &t.Grants); err != nil || len(t.Grants) == 0 {
			return nil, fmt.Errorf("token %s: bad grants", t.ID) // never fall back to no limits
		}
	}
	t.Scopes, t.Topics, t.CreatedAt = splitList(scopes), splitList(topics), fromMS(created)
	if seen.Valid {
		v := fromMS(seen.Int64)
		t.LastSeenAt = &v
	}
	if expires.Valid {
		v := fromMS(expires.Int64)
		t.ExpiresAt = &v
	}
	return &t, nil
}

// Tokens lists tokens. When seenSince is non-zero, only those seen after it.
func (s *Server) Tokens(ctx context.Context, seenSince time.Time) ([]*Token, error) {
	q, args := `SELECT `+tokenCols+` FROM tokens ORDER BY created_at`, []any{}
	if !seenSince.IsZero() {
		q, args = `SELECT `+tokenCols+` FROM tokens WHERE last_seen_at > ? ORDER BY last_seen_at DESC`, []any{ms(seenSince)}
	}
	return s.listTokens(ctx, q, args...)
}

// Family lists the tokens seen after seenSince that share id's top token:
// that token and every browser session under it, id included. A linked phone
// is its own top token, as in rootOf, so a family never crosses one either
// way. It is one person's devices, without anyone else's (issue #245).
func (s *Server) Family(ctx context.Context, id string, seenSince time.Time) ([]*Token, error) {
	root, err := s.rootOf(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.listTokens(ctx, `WITH RECURSIVE k(id) AS
	  (SELECT ? UNION SELECT token_id FROM sessions JOIN k ON parent_id = k.id WHERE NOT phone)
	  SELECT `+tokenCols+` FROM tokens WHERE id IN k AND last_seen_at > ? ORDER BY last_seen_at DESC`, root, ms(seenSince))
}

func (s *Server) listTokens(ctx context.Context, q string, args ...any) ([]*Token, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Token{}
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteToken revokes a token and every web session signed in with it.
func (s *Server) DeleteToken(ctx context.Context, id string) error {
	return s.deleteTokenIf(ctx, id, `SELECT ?`, id)
}

// RevokeToken is DeleteToken for an admin with no topic limit
// (DELETE /api/v1/tokens/{id}). A CLRD_CONFIG token is refused: the next
// start would make it again from the file (#832).
func (s *Server) RevokeToken(ctx context.Context, tok *Token, id string) error {
	if err := tok.needFullAdmin(); err != nil {
		return err
	}
	err := s.deleteTokenIf(ctx, id, `SELECT id FROM tokens WHERE id = ? AND config = 0`, id)
	var one int
	if isNotFound(err) && s.db.QueryRowContext(ctx, `SELECT 1 FROM tokens WHERE id = ?`, id).Scan(&one) == nil {
		return errf(409, "conflict", "a token from CLRD_CONFIG is revoked by removing it from that file")
	}
	return err
}

// RenameToken names token id (PUT /api/v1/tokens/{id}), cleaned as a device
// name is. A CLRD_CONFIG token is named in the file.
func (s *Server) RenameToken(ctx context.Context, tok *Token, id, name string) error {
	if err := tok.needFullAdmin(); err != nil {
		return err
	}
	if strings.IndexFunc(name, func(c rune) bool { return !unicode.IsSpace(c) && !unicode.IsControl(c) }) < 0 {
		return errf(400, "bad_request", "name must not be empty")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET name = ? WHERE id = ? AND config = 0`, deviceName(name, ""), id)
	if err == nil {
		err = tokenMiss(ctx, s.db, res, id, "a token from CLRD_CONFIG is named in that file")
	}
	if err == nil {
		s.devicesChanged.fire()
	}
	return err
}

// RotateToken gives token id a new secret, returned once, and keeps its id,
// so its sender rules, history, grants and stats stay (#119). The old secret
// stops at once, and the browsers and phones signed in with it are revoked
// as DELETE revokes them: a rotation usually means a leak. Only a typed-in
// token: a Gotify or Pushover key or an ntfy password has its own form, and a
// CLRD_CONFIG token's secret lives in that file.
func (s *Server) RotateToken(ctx context.Context, tok *Token, id string) (string, error) {
	if err := tok.needFullAdmin(); err != nil {
		return "", err
	}
	raw := tokenPrefix + randomString(32)
	var gone []string
	_, err := s.write(ctx, func(tx *sql.Tx) ([]Event, error) {
		res, err := tx.ExecContext(ctx, `UPDATE tokens SET hash = ? WHERE id = ? AND config = 0 AND NOT `+anonymousWhere+`
		  AND id NOT IN (SELECT token_id FROM sessions) AND id NOT LIKE 'pushover-%' AND id NOT LIKE 'proxy-%' AND id NOT LIKE 'oidc-%' AND id NOT IN (SELECT token_id FROM gotify_apps)
		  AND id NOT IN (SELECT token_id FROM users)`, hashToken(raw), id)
		if err == nil {
			err = tokenMiss(ctx, tx, res, id, "only a typed-in token is rotated: make a new Gotify or Pushover key, an ntfy password or a CLRD_CONFIG entry instead")
		}
		if err == nil {
			gone, err = dropTokens(ctx, tx, `SELECT token_id FROM sessions WHERE parent_id = ?`, id)
		}
		return nil, err
	})
	if err != nil {
		return "", err
	}
	s.revokeAll(gone) // never id itself: its new secret must keep working
	s.hub.drop(id)    // its streams on the old secret close now
	s.devicesChanged.fire()
	return raw, nil
}

// Under reports whether token tok is id or signed in under it at any depth,
// so that revoking or rotating id signs tok out too.
func (s *Server) Under(ctx context.Context, tok, id string) bool {
	var one int
	return s.db.QueryRowContext(ctx, `WITH RECURSIVE k(id) AS (SELECT ? UNION SELECT token_id FROM sessions JOIN k ON parent_id = k.id)
	  SELECT 1 FROM k WHERE id = ?`, id, tok).Scan(&one) == nil
}

// tokenMiss is nil when res changed a row, else 404 when id is no token and
// 409 with refused when it is one the change left out.
func tokenMiss(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, res sql.Result, id, refused string) error {
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var one int
	if db.QueryRowContext(ctx, `SELECT 1 FROM tokens WHERE id = ?`, id).Scan(&one) != nil {
		return errf(404, "not_found", "token not found")
	}
	return errf(409, "conflict", "%s", refused)
}

// deleteTokenIf is DeleteToken, but only while seed, run in the same
// transaction, still returns id; otherwise not_found and nothing changes.
func (s *Server) deleteTokenIf(ctx context.Context, id, seed string, args ...any) error {
	var gone []string
	_, err := s.write(ctx, func(tx *sql.Tx) ([]Event, error) {
		// A revoked sender never speaks again: its quiet alarm ends now, before
		// the cascade drops its row (#558). Sessions are never senders.
		evs, err := endQuiet(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if gone, err = dropTokens(ctx, tx, seed, args...); err != nil {
			return nil, err
		}
		if len(gone) == 0 {
			return nil, errf(404, "not_found", "token not found")
		}
		return evs, nil
	})
	if err == nil {
		s.revokeAll(gone)
	}
	return err
}

// pruneExpiredTokens uses the same cleanup as revocation, including linked
// devices at any depth and the sender's quiet alarm.
func (s *Server) pruneExpiredTokens(ctx context.Context, cutoff time.Time) error {
	// Config-managed rows are reapplied on restart. Keep their stored state.
	const expired = `SELECT id FROM tokens WHERE config = 0 AND expires_at <= ?`
	at := ms(cutoff)
	rows, err := s.db.QueryContext(ctx, expired, at)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		// Recheck inside the write transaction. Another delete may have
		// removed this id already, including through its parent.
		if err := s.deleteTokenIf(ctx, id, expired+` AND id = ?`, at, id); err != nil && !isNotFound(err) {
			return err
		}
	}
	return nil
}

func (s *Server) lookupToken(ctx context.Context, raw string) *Token {
	if !isToken(raw) {
		return nil
	}
	return s.tokenWhere(ctx, `hash = ?`, hashToken(raw))
}

// tokenWhere loads the token matching where with its user's access, marks
// it seen, and is nil when there is none, its user cannot be read, or it or
// a token it is signed in under has expired (#846). Every credential lookup
// goes through here, so access always follows the user and the expiry.
func (s *Server) tokenWhere(ctx context.Context, where string, args ...any) *Token {
	t, err := scanToken(s.db.QueryRowContext(ctx, `SELECT `+tokenCols+` FROM tokens WHERE `+where, args...))
	if err == nil {
		err = s.withUser(ctx, t)
	}
	if err == nil {
		err = s.withEnds(ctx, t)
	}
	if err != nil || t.expired() {
		return nil
	}
	s.touch(ctx, t)
	return t
}

// withEnds sets t.ends: the earliest expiry of t and every token above it,
// so a browser or phone signed in with an expiring token ends with it.
func (s *Server) withEnds(ctx context.Context, t *Token) error {
	var ends sql.NullInt64
	err := s.db.QueryRowContext(ctx, `WITH RECURSIVE up(id) AS (SELECT ? UNION SELECT parent_id FROM sessions JOIN up ON token_id = up.id)
	  SELECT MIN(expires_at) FROM tokens WHERE id IN up`, t.ID).Scan(&ends)
	if ends.Valid {
		t.ends = fromMS(ends.Int64)
	}
	return err
}

// touch records that a device was seen, at most once a minute per token.
func (s *Server) touch(ctx context.Context, t *Token) {
	n := time.Now()
	if last, ok := s.seen.Load(t.ID); ok && n.Sub(last.(time.Time)) < time.Minute {
		return
	}
	s.seen.Store(t.ID, n)
	if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_seen_at = ? WHERE id = ?`, ms(n), t.ID); err != nil && ctx.Err() == nil {
		s.log.Warn("touch token", "err", err)
	}
}

// rawToken pulls a token from the request: Bearer, Basic (ntfy style: the
// token as password or user), ?auth= (ntfy: base64 of an Authorization
// header value), then, when cookie is true, the session cookie.
func rawToken(r *http.Request, cookie bool) (raw string, fromCookie bool) {
	h := authHeader(r)
	scheme, v, _ := strings.Cut(h, " ")
	if strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(v), false
	}
	if strings.EqualFold(scheme, "Basic") {
		r2 := &http.Request{Header: http.Header{"Authorization": {"Basic " + v}}}
		if u, p, ok := r2.BasicAuth(); ok {
			if isToken(p) {
				return p, false
			}
			return u, false
		}
	}
	if c, err := r.Cookie(sessionCookie); cookie && err == nil {
		return c.Value, true
	}
	return "", false
}

// authHeader is the Authorization header, or ntfy's ?auth= (base64 of one).
func authHeader(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if a := r.URL.Query().Get("auth"); h == "" && a != "" {
		for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
			if b, err := enc.DecodeString(a); err == nil {
				return string(b)
			}
		}
		return a // not base64: still a credential, so never anonymous
	}
	return h
}

// Authenticate returns the token behind the request (Bearer, Basic,
// ?auth= or the session cookie), or nil. For mounted handlers (web, MCP).
// Cookie-authenticated writes from another origin are refused.
func (s *Server) Authenticate(r *http.Request) *Token {
	return s.auth(r, true)
}

func (s *Server) auth(r *http.Request, cookie bool) *Token {
	if authHeader(r) != "" {
		raw, _ := rawToken(r, false)
		t := s.lookupToken(r.Context(), raw)
		if t.IsOIDC() {
			return nil
		}
		return t
	}
	if !cookie {
		return nil
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.sameOrigin(r) {
		return nil
	}
	if s.opt.ProxyAuthHeader != "" && isListedProxy(r.RemoteAddr, s.opt.TrustedProxies) {
		if vals := r.Header.Values(s.opt.ProxyAuthHeader); len(vals) > 0 {
			return s.proxyAuthValues(r.Context(), vals)
		}
	}
	if raw, fromCookie := rawToken(r, true); fromCookie && raw != "" {
		return s.lookupToken(r.Context(), raw)
	}
	return nil
}

// proxyAuthValues resolves the single username from a trusted proxy's
// configured ProxyAuthHeader (issue #1054). Duplicate or empty values fail
// closed and never fall back to a session cookie.
func (s *Server) proxyAuthValues(ctx context.Context, vals []string) *Token {
	if len(vals) != 1 {
		return nil
	}
	name := strings.TrimSpace(vals[0])
	if name == "" {
		return nil
	}
	return s.proxyUserToken(ctx, name)
}

// proxyUserToken returns the per-user proxy token for person name, creating
// its row in tokens on first use. Its hash is never a valid Bearer/cookie hash,
// its scopes are read,publish (never admin), approve starts denied, and its
// topic access follows people.grants on every request via tokenWhere/withUser.
func (s *Server) proxyUserToken(ctx context.Context, name string) *Token {
	var uid, uname string
	err := s.db.QueryRowContext(ctx, `SELECT id, name FROM people WHERE name = ? AND kind = 'person'`, name).Scan(&uid, &uname)
	if err != nil {
		return nil
	}
	id := "proxy-" + uid
	if t := s.tokenWhere(ctx, `id = ?`, id); t != nil {
		return t
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO tokens (id, name, hash, scopes, topics, grants, created_at, approve, user_id)
	  VALUES (?,?,?,?,?,?,?,?,?)`,
		id, uname, "proxy:"+uid, ScopeRead+","+ScopePublish, "", "", ms(now()), ApproveDenied, uid); err != nil {
		s.log.Warn("create proxy token", "user", uname, "err", err)
		return nil
	}
	return s.tokenWhere(ctx, `id = ?`, id)
}

// sameOrigin: SameSite=Lax already blocks cross-site cookie POSTs; this also
// stops sibling subdomains. A missing Origin header (old browsers) passes.
// The page's scheme and host must match CLRD_BASE_URL (a proxy may rewrite
// Host or drop the port) or this request's own (#430).
func (s *Server) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return false
	}
	// A browser leaves out the default port, which CLRD_BASE_URL may spell out.
	if b, err := url.Parse(s.opt.BaseURL); s.baseSet && err == nil && u.Scheme == b.Scheme &&
		u.Host == strings.TrimSuffix(b.Host, map[string]string{"https": ":443", "http": ":80"}[b.Scheme]) {
		return true
	}
	if u.Host != r.Host {
		return false
	}
	if p := s.reqScheme(r); p != "" {
		return u.Scheme == p
	}
	// Scheme unknown: a TLS proxy may hide https, but a plain-http page cannot act on an https site.
	return u.Scheme == "https" || !s.https(r)
}

func (s *Server) https(r *http.Request) bool {
	return r.TLS != nil || strings.HasPrefix(s.opt.BaseURL, "https://")
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: cmp.Or(s.prefix, "/"), MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.https(r) || r.Header.Get("X-Forwarded-Proto") == "https"}) // behind a TLS proxy; a spoofed header only adds Secure
}

// safeNext keeps only a clean same-site path for sign-in redirects, else /app.
// Parse first: a control character fails url.Parse, http.Redirect then skips
// its cleaning, and a browser strips "/\t/evil.com" to "//evil.com". No
// backslash anywhere: http.Redirect cleans "/./\evil.com" to "/\evil.com".
func safeNext(next string) string {
	if u, err := url.Parse(next); err != nil || u.Scheme != "" || u.Host != "" ||
		!strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return "/app"
	}
	return next
}

// handleSession signs a browser in: JSON {"token"} or a form post with
// token and optional next.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) error {
	if !s.sameOrigin(r) {
		return errf(403, "forbidden", "sign-in must come from this site")
	}
	isForm := !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
	var in struct {
		Token   string `json:"token"`
		Next    string `json:"next"`
		Name    string `json:"name"`
		Install string `json:"install"`
		// Reconnect is a signed-out device's id: sign in as that row, not a new one (#1012).
		Reconnect string `json:"reconnect"`
	}
	if isForm {
		in.Token, in.Next, in.Name, in.Install = r.PostFormValue("token"), r.PostFormValue("next"), r.PostFormValue("name"), r.PostFormValue("install")
		in.Reconnect = r.PostFormValue("reconnect")
	} else if err := decodeJSON(r, &in); err != nil {
		return err
	}
	next := safeNext(in.Next)
	t := s.lookupToken(r.Context(), strings.TrimSpace(in.Token))
	if t == nil && isForm { // back to the page, which shows the error (issue #14)
		u, err := url.Parse(next)
		if err != nil {
			u = &url.URL{Path: "/app"}
		}
		q := u.Query()
		q.Set("error", "token")
		if in.Name != "" {
			q.Set("name", in.Name) // the page fills it back in (issue #33)
		}
		u.RawQuery = q.Encode()
		http.Redirect(w, r, s.Path(u.String()), http.StatusSeeOther)
		return nil
	}
	if t == nil {
		return errf(401, "unauthorized", "invalid token")
	}
	st, err := s.startSession(w, r, t, in.Name, in.Install, in.Reconnect)
	if err != nil {
		return err
	}
	if isForm {
		http.Redirect(w, r, s.Path(next), http.StatusSeeOther)
		return nil
	}
	writeJSON(w, 200, st)
	return nil
}

// startSession signs this browser in with its own token (issue #30): same
// scopes, topics and grants as parent, its own name in the device list and in
// state_by, revocable alone, and revoked with its parent. reconnect, when
// set, is the id of a signed-out browser this one signs in as (#1012).
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, parent *Token, name, install, reconnect string) (*Token, error) {
	// Link first, so a sign-in again from this browser finds its old row by
	// install and keeps a lowered approve (#765); then end what is left of
	// the old cookie's row, never the token this sign-in hangs under.
	st, raw, err := s.linkDevice(context.WithoutCancel(r.Context()), parent, parent.ID, deviceName(name, r.UserAgent()), false,
		deviceInfo{installID(install), deviceDetail(r.UserAgent()), reconnect})
	if err != nil {
		return nil, err
	}
	if err := s.endSession(r, parent.ID); err != nil {
		s.log.Warn("end old session", "err", err)
	}
	s.setCookie(w, r, raw, 365*24*3600)
	return st, nil
}

// childToken mints a token named name with the scopes, topics and grants of
// access, listed under parentID so revoking that token revokes this one.
// phone marks a phone linked from a browser, capped apart from browsers.
// Pass a context that is not cancelled mid-way: never leave a half-made token.
func (s *Server) childToken(ctx context.Context, access *Token, parentID, name string, phone bool) (*Token, string, error) {
	return s.linkDevice(ctx, access, parentID, name, phone, deviceInfo{})
}

// deviceInfo is what a browser or app says about itself when it links (#765):
// install is the id it keeps for itself, detail a short "Chrome 131, Windows".
// reconnect is the id of its old row, picked by its signed-in owner (#1012).
type deviceInfo struct{ install, detail, reconnect string }

// installID keeps a sent install id only when it looks like one: 16 to 64
// letters, digits, - or _. Anything else is dropped, never an error, so an
// old app keeps linking.
func installID(v string) string {
	if len(v) < 16 || len(v) > 64 || strings.ContainsFunc(v, func(c rune) bool {
		return !(c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
	}) {
		return ""
	}
	return v
}

// linkDevice is childToken for a device that said who it is. A row of the
// same install, under the same parent, of the same kind is that device linked
// before: it goes, its browsers move under the new row, and the new row keeps
// the lower of its approve setting and the token's (#187). Never by name.
func (s *Server) linkDevice(ctx context.Context, access *Token, parentID, name string, phone bool, dev deviceInfo) (*Token, string, error) {
	// Its own access as stored, not as its user widens or narrows it: the
	// child follows the user at every request anyway (#143).
	own, err := scanToken(s.db.QueryRowContext(ctx, `SELECT `+tokenCols+` FROM tokens WHERE id = ?`, access.ID))
	if err == nil {
		err = s.withEnds(ctx, own)
	}
	// Expired since a pairing captured it: the session would fail at once (#1032).
	if errors.Is(err, sql.ErrNoRows) || err == nil && own.expired() {
		err = errf(401, "unauthorized", "token revoked")
	}
	if err != nil {
		return nil, "", err
	}
	if dev.reconnect != "" {
		return s.reconnect(ctx, access, own, parentID, phone, dev)
	}
	st, raw, err := s.createToken(ctx, &Token{Name: name, Scopes: own.Scopes, Topics: own.Topics, Grants: own.Grants})
	if err != nil {
		return nil, "", err
	}
	// The approve setting comes from access as stored now, not as it was when
	// a pairing captured it: a session can never answer more than its token (#187).
	err = s.db.QueryRowContext(ctx, `UPDATE tokens SET approve = (SELECT approve FROM tokens WHERE id = ?) WHERE id = ? RETURNING approve`,
		access.ID, st.ID).Scan(&st.Approve)
	if err == nil {
		err = inheritClears(ctx, s.db, access.ID, st.ID) // and where its clears apply (#767)
	}
	var res sql.Result
	if err == nil {
		// Only while the parent exists and access keeps the secret it came
		// with, so a racing revoke or rotate cannot miss this one (#119). A
		// pairing or phone link approved before a rotate fails here too.
		res, err = s.db.ExecContext(ctx, `INSERT INTO sessions (token_id, parent_id, phone) SELECT ?, id, ? FROM tokens
		  WHERE id = ? AND EXISTS (SELECT 1 FROM tokens WHERE id = ? AND hash = ?)`, st.ID, phone, parentID, access.ID, access.hash)
	}
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			err = errf(401, "unauthorized", "token revoked")
		}
	}
	if err == nil && (dev.install != "" || dev.detail != "") {
		err = s.replaceInstall(ctx, st, parentID, phone, dev)
	}
	if err != nil {
		if derr := s.DeleteToken(ctx, st.ID); derr != nil {
			s.log.Warn("drop half-made session", "err", derr)
		}
		return nil, "", err
	}
	s.capSessions(ctx, parentID, phone)
	if top, err := s.topOf(ctx, st.ID); err == nil {
		action := "signed in"
		if phone {
			action = "linked"
		}
		s.logDevice(ctx, top, action, name, st.ID, access.Name)
	}
	return st, raw, nil
}

// reconnect signs a device back in as its own old row, dev.reconnect (#1012):
// same id, name and settings, a fresh secret that ends the old one in the same
// transaction. Only a row canReconnect passes in access's list, and never
// above its own approve setting nor access's (#187). It moves under parentID
// as a new row would, and its Web Push subscriptions go with the old browser.
func (s *Server) reconnect(ctx context.Context, access, own *Token, parentID string, phone bool, dev deviceInfo) (*Token, string, error) {
	raw := tokenPrefix + randomString(32)
	var e Event
	var d LinkedDevice
	var approve string
	err := func() error {
		tx, dd, err := s.deviceTx(ctx, access, dev.reconnect)
		defer s.mu.Unlock()
		if tx != nil {
			defer tx.Rollback()
		}
		if err == nil {
			err = canReconnect(dd, phone)
		}
		if err == nil {
			d = dd
			approve, err = approveOf(ctx, tx, access.ID)
		}
		if err != nil {
			return err
		}
		if approveRank[d.Approve] < approveRank[approve] {
			approve = d.Approve
		}
		grants := ""
		if len(own.Grants) > 0 {
			b, _ := json.Marshal(own.Grants)
			grants = string(b)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tokens SET hash = ?, scopes = ?, topics = ?, grants = ?, approve = ?, last_seen_at = ?,
		  install = COALESCE(NULLIF(?, ''), install), detail = COALESCE(NULLIF(?, ''), detail) WHERE id = ?`,
			hashToken(raw), strings.Join(own.Scopes, ","), strings.Join(own.Topics, ","), grants, approve, ms(now()), dev.install, dev.detail, d.ID); err != nil {
			return err
		}
		// Only while the parent exists and access keeps the secret it came
		// with, as linkDevice (#119).
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET parent_id = ? WHERE token_id = ?
		  AND EXISTS (SELECT 1 FROM tokens WHERE id = ?) AND EXISTS (SELECT 1 FROM tokens WHERE id = ? AND hash = ?)`, parentID, d.ID, parentID, access.ID, access.hash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errf(401, "unauthorized", "token revoked")
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM push_subs WHERE token_id = ?`, d.ID); err != nil {
			return err
		}
		// The owner of the row's top token as of this transaction, not of
		// access as a pairing captured it: the tree may have moved since (#1014).
		owner, err := ownerIn(ctx, tx, d.ID)
		if err != nil {
			return err
		}
		e = Event{Type: EventDevice, Notification: &Notification{Topic: subMark + "d:" + owner}}
		err = addEvent(ctx, tx, &e, func(seq int64) []byte {
			return fmt.Appendf(nil, `{"seq":%d,"type":%q,"action":"reconnected","id":%q}`, seq, e.Type, d.ID)
		})
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			return err
		}
		s.seq.Store(e.Seq)
		s.hub.publish(e)
		s.hub.drop(d.ID) // a stream still open on the old secret ends now
		return nil
	}()
	if err != nil {
		return nil, "", err
	}
	s.capSessions(ctx, parentID, phone)
	s.devicesChanged.fire()
	if top, err := s.topOf(ctx, d.ID); err == nil {
		s.logDevice(ctx, top, "reconnected", d.Name, d.ID, access.Name)
	}
	return &Token{ID: d.ID, Name: d.Name, Scopes: own.Scopes, Topics: own.Topics, Grants: own.Grants, Approve: approve, CreatedAt: d.LinkedAt}, raw, nil
}

// canReconnect refuses a row a sign-in may not take over (#1012): see
// LinkedDevice.CanReconnect, and a phone only by a phone link.
func canReconnect(d LinkedDevice, phone bool) error {
	if !d.CanReconnect || (d.Kind == "phone") != phone {
		return errf(409, "conflict", "that device can not be reconnected here: pick a signed-out browser or phone of yours, of the kind signing in, with nothing signed in under it")
	}
	return nil
}

// replaceInstall stores dev on st and drops the rows the same install left
// under parentID (see linkDevice).
func (s *Server) replaceInstall(ctx context.Context, st *Token, parentID string, phone bool, dev deviceInfo) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET install = ?, detail = ? WHERE id = ?`, dev.install, dev.detail, st.ID); err != nil {
		return err
	}
	if dev.install == "" {
		return nil
	}
	// One transaction (#773): an approve lowered on the old row while this
	// runs is either carried over or waits, never lost with the row.
	var gone []string
	var approve string
	_, err := s.write(ctx, func(tx *sql.Tx) ([]Event, error) {
		var err error
		gone = nil
		if approve, err = approveOf(ctx, tx, st.ID); err != nil { // as stored now: the new row may be lowered already
			return nil, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT t.id, t.approve FROM sessions s JOIN tokens t ON t.id = s.token_id
		  WHERE s.parent_id = ? AND s.phone = ? AND t.install = ? AND t.rowid < (SELECT rowid FROM tokens WHERE id = ?) ORDER BY t.rowid DESC`,
			parentID, phone, dev.install, st.ID) // only older rows: two racing sign-ins never drop each other
		if err != nil {
			return nil, err
		}
		type row struct{ id, approve string }
		var old []row
		for rows.Next() {
			var o row
			if err := rows.Scan(&o.id, &o.approve); err != nil {
				rows.Close()
				return nil, err
			}
			old = append(old, o)
		}
		rows.Close()
		var evs []Event
		for _, o := range old {
			if approveRank[o.approve] < approveRank[approve] {
				if _, err := tx.ExecContext(ctx, `UPDATE tokens SET approve = ? WHERE id = ?`, o.approve, st.ID); err != nil {
					return nil, err
				}
				approve = o.approve
			}
			if err := inheritClears(ctx, tx, o.id, st.ID); err != nil {
				return nil, err
			}
			// Prefer the newest old override and keep a choice already made on the new row.
			for _, prefix := range []string{"theme:d:", "appearance:d:"} {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO settings (key, value)
					SELECT ?, value FROM settings WHERE key = ?`, prefix+st.ID, prefix+o.id); err != nil {
					return nil, err
				}
			}
			// What hung under the old row now hangs under the new one, so
			// dropping it signs nothing else out; so does its web push.
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET parent_id = ? WHERE parent_id = ?`, st.ID, o.id); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE push_subs SET token_id = ? WHERE token_id = ?`, st.ID, o.id); err != nil {
				return nil, err
			}
			e, err := endQuiet(ctx, tx, o.id)
			if err != nil {
				return nil, err
			}
			g, err := dropTokens(ctx, tx, `SELECT ?`, o.id)
			if err != nil {
				return nil, err
			}
			evs, gone = append(evs, e...), append(gone, g...)
		}
		return evs, nil
	})
	if err != nil {
		return err
	}
	st.Approve = approve
	s.revokeAll(gone)
	return nil
}

// maxSessions is how many browsers one token may have signed in at once,
// and separately how many linked phones it may have.
// ponytail: fixed cap; make it an option if someone needs more.
const maxSessions = 20

// capSessions revokes the least recently used browsers (or phones) of parent
// past maxSessions, so a sign-in loop cannot grow the token table (issue #50).
// Browsers and phones are capped apart, so browsers never evict a phone (#180).
func (s *Server) capSessions(ctx context.Context, parent string, phone bool) {
	rows, err := s.db.QueryContext(ctx, `SELECT token_id FROM sessions JOIN tokens ON id = token_id
	  WHERE parent_id = ? AND phone = ? ORDER BY COALESCE(last_seen_at, created_at) DESC, tokens.rowid DESC LIMIT -1 OFFSET ?`, parent, phone, maxSessions)
	if err != nil {
		s.log.Warn("cap sessions", "err", err)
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
			s.log.Warn("cap sessions", "err", err)
		}
	}
}

// endSession revokes the token in this browser's cookie, only when sign-in
// minted it. Cookies set before #30 hold a real token; keep those.
func (s *Server) endSession(r *http.Request, keep string) error {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	var id string
	err = s.db.QueryRowContext(r.Context(), `SELECT id FROM tokens WHERE hash = ? AND (id IN (SELECT token_id FROM sessions) OR id LIKE 'oidc-%')`,
		hashToken(c.Value)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && id == keep {
		return nil
	}
	if err == nil {
		if err = s.DeleteToken(r.Context(), id); isNotFound(err) { // a racing sign-out got it first
			err = nil
		}
	}
	return err
}

// deviceName is the name a signed-in browser shows as: the one given, else
// a label from the User-Agent such as "Firefox on Linux".
func deviceName(name, ua string) string {
	name = strings.Join(strings.FieldsFunc(name, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }), " ")
	if name == "" {
		pick := func(pairs ...string) string {
			for i := 0; i < len(pairs); i += 2 {
				if strings.Contains(ua, pairs[i]) {
					return pairs[i+1]
				}
			}
			return ""
		}
		name = pick("Edg/", "Edge", "OPR/", "Opera", "Firefox/", "Firefox", "Chrome/", "Chrome", "Safari/", "Safari")
		if name == "" {
			name = "Web browser"
		}
		if sys := pick("Android", "Android", "iPhone", "iOS", "iPad", "iPadOS", "Windows", "Windows",
			"CrOS", "ChromeOS", "Mac OS X", "macOS", "Linux", "Linux"); sys != "" {
			name += " on " + sys
		}
	}
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	return name
}

// deviceDetail is the User-Agent's label with the browser's major version,
// "Chrome 131 on Windows", to tell rows of one name apart (#765).
func deviceDetail(ua string) string {
	if ua == "" {
		return ""
	}
	d := deviceName("", ua)
	for _, m := range []string{"Edg/", "OPR/", "Firefox/", "Chrome/", "Version/"} { // Version/ is Safari's
		i := strings.Index(ua, m)
		if i < 0 {
			continue
		}
		v := ua[i+len(m):]
		if n := strings.IndexFunc(v, func(c rune) bool { return c < '0' || c > '9' }); n >= 0 {
			v = v[:n]
		}
		if v != "" && len(v) < 6 {
			b, sys, ok := strings.Cut(d, " on ")
			d = b + " " + v
			if ok {
				d += " on " + sys
			}
		}
		break
	}
	return d
}

func (s *Server) handleSignOut(w http.ResponseWriter, r *http.Request) error {
	if !s.sameOrigin(r) {
		return errf(403, "forbidden", "sign-out must come from this site")
	}
	if err := s.endSession(r, ""); err != nil {
		return err // keep the cookie so a retry can still revoke its token
	}
	s.setCookie(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// hasAdmin reports whether at least one unexpired admin token exists.
// Browser sessions carry admin scope with a null expires_at, so each row
// is checked against the earliest expiry in its parent chain, as withEnds
// does (#1040).
func (s *Server) hasAdmin(ctx context.Context) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `WITH RECURSIVE chain(root_id, id) AS (
	  SELECT id, id FROM tokens WHERE ','||scopes||',' LIKE '%,admin,%'
	  UNION
	  SELECT c.root_id, s.parent_id FROM sessions s JOIN chain c ON s.token_id = c.id
	)
	SELECT EXISTS(
	  SELECT 1 FROM chain c JOIN tokens t ON t.id = c.id
	  GROUP BY c.root_id
	  HAVING MIN(t.expires_at) IS NULL OR MIN(t.expires_at) > ?
	)`, ms(time.Now())).Scan(&ok)
	return ok, err
}

// bootstrap creates a one-time setup code when no admin token exists.
func (s *Server) bootstrap(ctx context.Context) error {
	if ok, err := s.hasAdmin(ctx); ok || err != nil {
		return err
	}
	s.setupMu.Lock()
	s.setupCode = randomString(24)
	s.setupMu.Unlock()
	s.log.Info("no admin token yet: open this link once to create one (or run `clrd token create --name me --scope admin`)",
		"url", strings.TrimSuffix(s.opt.BaseURL, "/")+"/setup?code="+s.setupCode)
	return nil
}

var setupPage = template.Must(template.New("setup").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>clrd setup</title><link rel="icon" href="{{.Base}}/favicon.svg" type="image/svg+xml"><link rel="icon" href="{{.Base}}/favicon.ico" sizes="16x16 32x32 48x48"><link rel="apple-touch-icon" href="{{.Base}}/apple-touch-icon.png"><link rel="stylesheet" href="{{.Base}}/static/app.css"></head><body class="text-body">
<main class="mx-auto max-w-md px-4 py-16">
<h1 class="text-foreground mb-4 text-2xl font-semibold tracking-tight">clrd setup</h1>
{{if .Token}}<p class="mb-3">Admin token for <b class="text-foreground">{{.Name}}</b>. Copy it now; it is not shown again.</p><pre class="mb-3 whitespace-pre-wrap break-all"><code>{{.Token}}</code></pre>
<p>This browser is signed in. <a class="underline" href="{{.Base}}/app">Open the inbox</a>.</p>
{{else}}<p class="mb-4">Create the first admin token.</p>
<form class="bg-card grid gap-4 rounded-xl border p-5" method="post" action="{{.Base}}/setup"><input type="hidden" name="code" value="{{.Code}}">
<div class="field"><label for="name">Device name</label><input class="input" id="name" name="name" value="admin" required></div>
<button class="btn" data-variant="primary">Create admin token</button></form>{{end}}
</main>
</body></html>`))

// handleSetup: GET or HEAD shows the form (and never uses the code up), POST
// creates the admin token, shows it once and signs the browser in. The code
// dies as soon as any admin token exists, including one made on the CLI.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) error {
	code := r.FormValue("code")
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupCode != "" {
		ok, err := s.hasAdmin(r.Context())
		if err != nil {
			return err
		}
		if ok {
			s.setupCode = ""
		}
	}
	if s.setupCode == "" || subtle.ConstantTimeCompare([]byte(code), []byte(s.setupCode)) != 1 {
		return errf(404, "not_found", "no setup pending, or wrong code")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		return setupPage.Execute(w, map[string]string{"Code": code, "Base": s.prefix})
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		name = "admin"
	}
	t, raw, err := s.CreateToken(r.Context(), name, ApproveAllowed, []string{ScopeAdmin}, nil) // the person at the setup page
	if err != nil {
		return err
	}
	s.setupCode = ""
	// The browser gets its own token too, so signing out never revokes the
	// admin token shown below. If that fails, still show the admin token.
	if _, err := s.startSession(w, r, t, "", r.PostFormValue("install"), ""); err != nil {
		s.log.Warn("setup sign-in", "err", err)
	}
	return setupPage.Execute(w, map[string]string{"Token": raw, "Name": t.Name, "Base": s.prefix})
}

// apiError is an HTTP error with the spec's {"error","code"} body.
type apiError struct {
	status    int
	code, msg string
	retry     time.Duration // > 0 sends Retry-After
}

func (e *apiError) Error() string { return e.msg }

// noToken is the 401 text: it says how to get a token, so a first request
// without one shows the next step.
const noToken = "missing or invalid token: send Authorization: Bearer <token>; make one with `clrd token create --name me` on the server, or in the web app under Settings"

// Keep error construction out of line to avoid duplicating it at each call site.
//
//go:noinline
func errf(status int, code, format string, args ...any) error {
	return &apiError{status: status, code: code, msg: fmt.Sprintf(format, args...)}
}

func errorStatus(err error) (int, string, string) {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status, ae.code, ae.msg
	}
	return 500, "internal", "internal error"
}
