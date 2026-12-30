// Package server is the clrd server: SQLite store, event log, native and
// ntfy-compatible HTTP API, WebSocket and SSE sync. See server/README.md for
// how other packages mount pages on it.
package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thejdubb02/clrd"
	"github.com/thejdubb02/clrd/internal/gzfs"
)

// Options configure a Server. ConfigFromEnv fills them from CLRD_* variables.
type Options struct {
	Listen          string        // CLRD_LISTEN, default ":8080"
	DB              string        // CLRD_DB, default DefaultDB()
	BaseURL         string        // CLRD_BASE_URL, public URL used in links; unset, links use the address the request came in on
	Retention       time.Duration // CLRD_RETENTION, default 720h
	NtfyCacheTopics []string      // CLRD_NTFY_CACHE_TOPICS, opt-in age-based retention
	Logger          *slog.Logger  // default slog.Default()

	// HidePublicPages (CLRD_PUBLIC_PAGES=off) is for a private server: / goes to
	// the inbox, /docs and /sitemap.xml are 404, and robots.txt disallows all.
	HidePublicPages bool

	// LockHookAllow (CLRD_HOOK_ALLOW=off) keeps the webhook allow list empty
	// and read-only, whatever is saved, so no token can open the LAN (#498).
	LockHookAllow bool

	// Metrics (CLRD_METRICS=on) turns on the Prometheus /metrics endpoint,
	// off by default (#661).
	Metrics bool

	WatchAllow []netip.AddrPort // CLRD_WATCH_ALLOW, exact additional source addresses and ports

	NtfyImplicitUploads bool // CLRD_NTFY_IMPLICIT_UPLOADS=on, off by default

	Attachments     string           // CLRD_ATTACHMENTS, default "attachments" next to DB
	AttachmentMax   int64            // CLRD_ATTACHMENT_MAX_MB, bytes, default 15 MB
	AttachmentTotal int64            // CLRD_ATTACHMENT_TOTAL_MB, bytes, default 5000 MB
	ImageAllow      []netip.AddrPort // CLRD_IMAGE_ALLOW, exact extra image fetch destinations

	RateToken int // CLRD_RATE_TOKEN, publishes a minute per token, default 60, -1 off
	RateTopic int // CLRD_RATE_TOPIC, publishes a minute per topic, default 60, -1 off

	NtfyRequestsPerMinute int // CLRD_NTFY_REQUESTS_PER_MINUTE, per client address, 0 off
	NtfyMaxSubscriptions  int // CLRD_NTFY_MAX_SUBSCRIPTIONS, per client address, 0 off

	// TrustedProxies (CLRD_TRUSTED_PROXIES, comma-separated CIDRs or
	// addresses) are the only peers whose X-Forwarded-For is read. Unset,
	// any loopback or private-network peer is trusted.
	TrustedProxies []netip.Prefix

	// ProxyAuthHeader (CLRD_PROXY_AUTH_HEADER, e.g. Remote-User) names an HTTP
	// header set by a login proxy (Authelia, Authentik, Tinyauth) whose value
	// identifies a clrd person user. Off when empty. Honored only when the peer
	// matches TrustedProxies (never implicitly trusted when TrustedProxies is empty).
	ProxyAuthHeader string

	// OpenID Connect web sign-in (#1119). Off by default; set Issuer, ClientID
	// and ClientSecret together. Claim defaults to "preferred_username".
	OIDCIssuer       string // CLRD_OIDC_ISSUER
	OIDCClientID     string // CLRD_OIDC_CLIENT_ID
	OIDCClientSecret string // CLRD_OIDC_CLIENT_SECRET (never logged or returned by /api/v1/server)
	OIDCClaim        string // CLRD_OIDC_CLAIM, default "preferred_username"

	Config          string // CLRD_CONFIG, JSON users and tokens applied at startup (#155)
	NtfyTemplateDir string // CLRD_NTFY_TEMPLATE_DIR, unset disables on-disk templates (#843)
}

// ConfigFromEnv reads the spec section 7 environment variables.
func ConfigFromEnv() (Options, error) {
	o := Options{Listen: os.Getenv("CLRD_LISTEN"), DB: os.Getenv("CLRD_DB"), BaseURL: os.Getenv("CLRD_BASE_URL"), Config: os.Getenv("CLRD_CONFIG")}
	if v := os.Getenv("CLRD_RETENTION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return o, fmt.Errorf("CLRD_RETENTION: want a duration like 720h, got %q", v)
		}
		o.Retention = d
	}
	var err error
	if o.WatchAllow, err = parseWatchAllow(os.Getenv("CLRD_WATCH_ALLOW")); err != nil {
		return o, err
	}
	o.NtfyCacheTopics = splitList(os.Getenv("CLRD_NTFY_CACHE_TOPICS"))
	for _, topic := range o.NtfyCacheTopics {
		if err := validTopic(topic); err != nil {
			return o, fmt.Errorf("CLRD_NTFY_CACHE_TOPICS: %w", err)
		}
	}
	o.Attachments = os.Getenv("CLRD_ATTACHMENTS")
	for _, v := range splitList(os.Getenv("CLRD_IMAGE_ALLOW")) {
		ap, err := netip.ParseAddrPort(v)
		if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" {
			return o, fmt.Errorf("CLRD_IMAGE_ALLOW: %q must be an IP address and port, like 192.168.1.10:8096", v)
		}
		o.ImageAllow = append(o.ImageAllow, netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()))
	}
	o.NtfyTemplateDir = os.Getenv("CLRD_NTFY_TEMPLATE_DIR")
	if v := os.Getenv("CLRD_NTFY_IMPLICIT_UPLOADS"); v == "on" {
		o.NtfyImplicitUploads = true
	} else if v != "" && v != "off" {
		return o, fmt.Errorf("CLRD_NTFY_IMPLICIT_UPLOADS: want on or off, got %q", v)
	}
	switch v := os.Getenv("CLRD_PUBLIC_PAGES"); v {
	case "", "on":
	case "off":
		o.HidePublicPages = true
	default:
		return o, fmt.Errorf("CLRD_PUBLIC_PAGES: want on or off, got %q", v)
	}
	switch v := os.Getenv("CLRD_HOOK_ALLOW"); v {
	case "", "on":
	case "off":
		o.LockHookAllow = true
	default:
		return o, fmt.Errorf("CLRD_HOOK_ALLOW: want on or off, got %q", v)
	}
	switch v := os.Getenv("CLRD_METRICS"); v {
	case "", "off":
	case "on":
		o.Metrics = true
	default:
		return o, fmt.Errorf("CLRD_METRICS: want on or off, got %q", v)
	}
	for _, v := range []struct {
		env string
		to  *int64
	}{{"CLRD_ATTACHMENT_MAX_MB", &o.AttachmentMax}, {"CLRD_ATTACHMENT_TOTAL_MB", &o.AttachmentTotal}} {
		if e := os.Getenv(v.env); e != "" {
			mb, err := strconv.ParseInt(e, 10, 64)
			if err != nil || mb <= 0 || mb > 1<<40 {
				return o, fmt.Errorf("%s: want a whole number of megabytes, got %q", v.env, e)
			}
			*v.to = mb << 20
		}
	}
	for _, v := range []struct {
		env string
		to  *int
		off int
	}{
		{"CLRD_RATE_TOKEN", &o.RateToken, -1}, {"CLRD_RATE_TOPIC", &o.RateTopic, -1},
		{"CLRD_NTFY_REQUESTS_PER_MINUTE", &o.NtfyRequestsPerMinute, 0},
		{"CLRD_NTFY_MAX_SUBSCRIPTIONS", &o.NtfyMaxSubscriptions, 0},
	} {
		if e := os.Getenv(v.env); e != "" {
			n, err := strconv.Atoi(e)
			if err != nil || n < 0 || n > 1e6 {
				return o, fmt.Errorf("%s: want a whole number from 0 to 1000000 (0 turns it off), got %q", v.env, e)
			}
			*v.to = cmp.Or(n, v.off)
		}
	}
	for _, v := range strings.Split(os.Getenv("CLRD_TRUSTED_PROXIES"), ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		p, err := netip.ParsePrefix(v)
		if err != nil {
			a, aerr := netip.ParseAddr(v)
			if aerr != nil {
				return o, fmt.Errorf("CLRD_TRUSTED_PROXIES: want CIDRs or addresses, got %q", v)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 { // the peer is unmapped before matching
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		o.TrustedProxies = append(o.TrustedProxies, p.Masked())
	}
	if o.TrustedProxies == nil && os.Getenv("CLRD_TRUSTED_PROXIES") != "" {
		return o, errors.New("CLRD_TRUSTED_PROXIES: set but lists no proxies")
	}
	if v := strings.TrimSpace(os.Getenv("CLRD_PROXY_AUTH_HEADER")); v != "" {
		h, err := checkProxyAuthHeader(v)
		if err != nil {
			return o, err
		}
		if len(o.TrustedProxies) == 0 {
			return o, errors.New("CLRD_PROXY_AUTH_HEADER: set CLRD_TRUSTED_PROXIES to the addresses of your proxies")
		}
		o.ProxyAuthHeader = h
	}
	o.OIDCIssuer = strings.TrimSpace(os.Getenv("CLRD_OIDC_ISSUER"))
	o.OIDCClientID = strings.TrimSpace(os.Getenv("CLRD_OIDC_CLIENT_ID"))
	o.OIDCClientSecret = strings.TrimSpace(os.Getenv("CLRD_OIDC_CLIENT_SECRET"))
	o.OIDCClaim = strings.TrimSpace(os.Getenv("CLRD_OIDC_CLAIM"))
	if oc, err := checkOIDCConfig(o.OIDCIssuer, o.OIDCClientID, o.OIDCClientSecret, o.OIDCClaim); err != nil {
		return o, err
	} else if oc != nil {
		o.OIDCClaim = oc.claim
	}
	return o, nil
}

func checkProxyAuthHeader(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	for i := range len(v) {
		c := v[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		default:
			return "", fmt.Errorf("CLRD_PROXY_AUTH_HEADER: invalid HTTP header name %q", v)
		}
	}
	h := http.CanonicalHeaderKey(v)
	switch h {
	case "Authorization", "Cookie", "Host", "Origin", "X-Forwarded-For", "X-Forwarded-Proto":
		return "", fmt.Errorf("CLRD_PROXY_AUTH_HEADER: %q cannot be used as a proxy auth header", h)
	}
	return h, nil
}

// legacyDB was the only default before #242; a server already using it keeps it.
var legacyDB = "/data/clrd.db"

// DefaultDB is the database used when CLRD_DB is unset: legacyDB if it
// exists, else clrd/clrd.db under the user's data folder ($XDG_DATA_HOME or
// ~/.local/share). Same file from any working directory, so `clrd token
// create` finds the server's database, and no root needed.
func DefaultDB() string {
	// Anything but "not there" (even permission denied) keeps the old file, so
	// a server never silently starts over on an empty database.
	if _, err := os.Stat(legacyDB); !errors.Is(err, fs.ErrNotExist) {
		return legacyDB
	}
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return legacyDB
		}
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "clrd", "clrd.db")
}

// baseFor is the public URL for links handed to this request: CLRD_BASE_URL
// when set, else the address the request came in on, so a phone on the LAN
// gets a link it can open instead of localhost.
func (s *Server) baseFor(r *http.Request) string {
	if s.baseSet || r.Host == "" {
		return s.opt.BaseURL
	}
	// The browser's Origin carries the scheme it used, which a TLS proxy hides.
	if o, err := url.Parse(r.Header.Get("Origin")); err == nil && o.Host == r.Host && (o.Scheme == "https" || o.Scheme == "http") {
		return o.Scheme + "://" + r.Host
	}
	if p := s.reqScheme(r); p != "" {
		return p + "://" + r.Host
	}
	return "http://" + r.Host
}

// reqScheme is the scheme the client used, when clrd can know it: a trusted
// proxy's X-Forwarded-Proto (#254), else TLS on this connection. Empty means
// unknown: plain http here, perhaps behind a TLS proxy that does not say.
func (s *Server) reqScheme(r *http.Request) string {
	// The rightmost hop is the one our proxy added, as for X-Forwarded-For.
	var p string
	if xfp := r.Header.Values("X-Forwarded-Proto"); len(xfp) > 0 {
		last := xfp[len(xfp)-1]
		p = strings.TrimSpace(last[strings.LastIndex(last, ",")+1:])
	}
	if p == "https" || p == "http" {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); ip != nil && isTrustedProxy(ip, s.opt.TrustedProxies) {
			return p
		}
	}
	if r.TLS != nil {
		return "https"
	}
	return ""
}

// Server is the clrd server. Create it with New, add pages with Mount, then Run.
type Server struct {
	opt     Options
	baseSet bool // CLRD_BASE_URL given; else links follow the request's address
	db      *sql.DB
	log     *slog.Logger
	hub     hub

	mu       sync.Mutex // serialises writes: seq order = delivery order
	lastMS   int64      // newID state, guarded by mu
	lastRand [10]byte
	liveN    uint32                   // live id counter (live.go), guarded by mu
	seq      atomic.Int64             // last committed event seq
	pruned   atomic.Int64             // events with seq <= pruned are gone
	origins  atomic.Pointer[[]string] // ntfy_origins allow list once read (ntfyorigins.go)
	epoch    string                   // this database's id, sent with every cursor
	revoked  sync.Map                 // token ids deleted while the server runs
	failing  sync.Map                 // background job name -> true while it keeps failing; /healthz reports it

	hookAllow atomic.Pointer[hookAllow]   // webhook LAN and port allow list once read (hookallow.go)
	hookHTTP  atomic.Pointer[http.Client] // webhook deliveries, replaced when the list changes (hookallow.go)
	earlyMu   sync.Mutex                  // guards early, and orders a github issue number's save against a close (#1039)
	early     map[earlyKey]earlyClose     // GitHub closes that came before clrd saved the issue number (hooksout.go)

	// Web Push (webpush.go). pushHTTP has the fetcher's guard only, never
	// the webhook allow list: any device can name a push endpoint.
	vapid    *ecdsa.PrivateKey
	vapidPub string // base64url, uncompressed point
	pushq    chan Event
	pushHTTP *http.Client

	seen         sync.Map // token id -> time last written to last_seen_at
	pwLimit      *limiter // ntfy password attempts per address
	tokLimit     *limiter // publishes per token, nil when off
	topicLimit   *limiter // publishes per topic, nil when off
	ntfyReqLimit *limiter // ntfy requests per address, nil when off
	ntfySubsMu   sync.Mutex
	ntfySubs     map[string]int // open ntfy streams per address
	setupMu      sync.Mutex
	setupCode    string
	pairMu       sync.Mutex
	pairs        map[string]*pairing // browser sign-ins waiting for approval, by code (pair.go)
	oidc         *oidcClient         // nil when OIDC web sign-in is off (#1119)

	settingsChanged signal // fires after every settings change
	devicesChanged  signal // fires when a stream connects, catches up or ends (#300)
	fetch           *fetcher
	watchFetch      *fetcher
	imageFetch      *fetcher

	mux    *http.ServeMux
	prefix string   // the path of CLRD_BASE_URL, "" at the root: every route is served under it
	routes []string // every pattern registered, checked against openapi.json
	mounts []mount
	pages  http.Handler // GET or HEAD for a path no route has (NotFound)
}

type mount struct {
	prefix string
	h      http.Handler
}

// New opens the database and builds the routes. It does not listen.
func New(opt Options) (*Server, error) {
	if opt.Listen == "" {
		opt.Listen = ":8080"
	}
	if opt.DB == "" {
		opt.DB = DefaultDB()
	}
	_, port, err := net.SplitHostPort(opt.Listen)
	if err != nil {
		return nil, fmt.Errorf("CLRD_LISTEN: %w", err)
	}
	baseSet := opt.BaseURL != ""
	if !baseSet {
		opt.BaseURL = "http://" + net.JoinHostPort("localhost", port)
	}
	opt.BaseURL = strings.TrimSuffix(opt.BaseURL, "/")
	base, err := url.Parse(opt.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("CLRD_BASE_URL: %w", err)
	}
	if p := base.Path; p == "/api" || strings.HasPrefix(p, "/api/") { // the server calls its own /api/v1 routes without the path
		return nil, fmt.Errorf("CLRD_BASE_URL: the path cannot start with /api")
	}
	if opt.Retention == 0 {
		opt.Retention = 720 * time.Hour
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.Attachments == "" {
		opt.Attachments = filepath.Join(filepath.Dir(opt.DB), "attachments")
	}
	if opt.AttachmentMax == 0 {
		opt.AttachmentMax = 15 << 20
	}
	opt.RateToken, opt.RateTopic = cmp.Or(opt.RateToken, 60), cmp.Or(opt.RateTopic, 60)
	if opt.AttachmentTotal == 0 {
		opt.AttachmentTotal = 5000 << 20
	}
	if opt.ProxyAuthHeader != "" {
		h, err := checkProxyAuthHeader(opt.ProxyAuthHeader)
		if err != nil {
			return nil, err
		}
		opt.ProxyAuthHeader = h
	}
	oidcClient, err := checkOIDCConfig(opt.OIDCIssuer, opt.OIDCClientID, opt.OIDCClientSecret, opt.OIDCClaim)
	if err != nil {
		return nil, err
	}
	if oidcClient != nil {
		opt.OIDCIssuer = oidcClient.issuer
		opt.OIDCClientID = oidcClient.clientID
		opt.OIDCClientSecret = oidcClient.clientSecret
		opt.OIDCClaim = oidcClient.claim
	}
	if opt.NtfyTemplateDir != "" {
		info, err := os.Stat(opt.NtfyTemplateDir)
		if err != nil {
			return nil, fmt.Errorf("CLRD_NTFY_TEMPLATE_DIR: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("CLRD_NTFY_TEMPLATE_DIR: %q is not a directory", opt.NtfyTemplateDir)
		}
	}
	if err := os.MkdirAll(opt.Attachments, 0o750); err != nil {
		return nil, fmt.Errorf("attachments folder: %w", err)
	}
	db, err := openDB(opt.DB)
	if err != nil {
		return nil, err
	}
	s := &Server{opt: opt, baseSet: baseSet, db: db, log: opt.Logger, mux: http.NewServeMux(), prefix: strings.TrimSuffix(base.Path, "/"),
		pwLimit: newLimiter(10, time.Minute), tokLimit: perMinute(opt.RateToken), topicLimit: perMinute(opt.RateTopic), oidc: oidcClient}
	if opt.NtfyRequestsPerMinute > 0 {
		s.ntfyReqLimit = perMinute(opt.NtfyRequestsPerMinute)
	}
	if opt.NtfyMaxSubscriptions > 0 {
		s.ntfySubs = make(map[string]int)
	}
	s.hub.subs = map[chan Event]*stream{}
	// The epoch file (see below) before the head: a running server rewrites it,
	// so read first, its seq is never above the head read after (#954).
	var sideEpoch string
	var high int64
	if b, err := os.ReadFile(opt.DB + ".epoch"); err == nil {
		fmt.Sscan(string(b), &sideEpoch, &high)
	}
	var seq, pruned int64
	if err := db.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'events'`).Scan(&seq); err != nil && !errors.Is(err, sql.ErrNoRows) {
		db.Close()
		return nil, err
	}
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'pruned_through'`).Scan(&pruned); err != nil && !errors.Is(err, sql.ErrNoRows) {
		db.Close()
		return nil, err
	}
	// Minted once per database: seq numbers from another database mean nothing here.
	var epoch int64
	if _, err := db.Exec(`INSERT OR IGNORE INTO meta (key, value) VALUES ('epoch', ?)`, rand.Int64()); err != nil {
		db.Close()
		return nil, err
	}
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'epoch'`).Scan(&epoch); err != nil {
		db.Close()
		return nil, err
	}
	// A restored backup keeps its epoch, so the sidecar (written while running
	// and on Close) remembers the highest seq handed out: a head below it means
	// the database went back in time, and clients must start over (issue #63).
	// Another epoch there means a database swapped in under it, such as the same backup restored twice.
	if sideEpoch != "" && (sideEpoch != strconv.FormatInt(epoch, 36) || seq < high) {
		epoch = rand.Int64()
		if _, err := db.Exec(`UPDATE meta SET value = ? WHERE key = 'epoch'`, epoch); err != nil {
			db.Close()
			return nil, err
		}
		opt.Logger.Warn("database was restored or swapped: new epoch, clients start over", "seq", seq, "was", high)
	}
	s.epoch = strconv.FormatInt(epoch, 36)
	s.seq.Store(seq)
	s.liveN = rand.Uint32() // so a restart at the same seq never reuses a live id
	s.pruned.Store(pruned)
	s.fetch = newFetcher(filepath.Join(filepath.Dir(opt.DB), "cache"))
	s.watchFetch = newWatchFetcher(opt.WatchAllow)
	s.imageFetch = newImageFetcher(opt.ImageAllow)
	if opt.LockHookAllow { // set before any read, so the saved list is never loaded
		s.hookAllow.Store(&hookAllow{Networks: []string{}, Ports: []int{}, Locked: true})
	}
	s.hookHTTP.Store(s.newHookClient())
	if s.vapid, err = loadVAPID(db); err != nil {
		db.Close()
		return nil, err
	}
	pub, _ := s.vapid.PublicKey.ECDH()
	s.vapidPub = b64.EncodeToString(pub.Bytes())
	s.pushq = make(chan Event, 256)
	s.pushHTTP = &http.Client{Transport: s.fetch.client.Transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s.routesSetup()
	return s, nil
}

// epochEvery is how often Run saves the epoch file, so a crash, which skips
// Close, leaves at most this much out of it (#954).
var epochEvery = time.Minute

// saveEpoch records the epoch and head seq next to the database (see New).
// Best effort, so it never marks the job failing in /healthz.
func (s *Server) saveEpoch(context.Context) error {
	path := s.opt.DB + ".epoch"
	seq := s.seq.Load()
	// Never lower it: a CLI command's Close holds the head from when it opened,
	// below what the running server saved since.
	var was string
	var high int64
	if b, err := os.ReadFile(path); err == nil {
		if fmt.Sscan(string(b), &was, &high); was == s.epoch {
			seq = max(seq, high)
		}
	}
	// A new file renamed over the old, so a crash or a reader never sees it half written.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err == nil {
		_, err = fmt.Fprintf(f, "%s %d\n", s.epoch, seq)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(f.Name(), path)
		}
		if err != nil {
			os.Remove(f.Name())
		}
	}
	if err != nil {
		s.log.Warn("could not write the epoch file", "err", err)
	}
	return nil
}

// Close saves the epoch file, then closes the database.
func (s *Server) Close() error {
	s.watchFetch.client.CloseIdleConnections()
	s.imageFetch.client.CloseIdleConnections()
	s.saveEpoch(context.Background())
	return s.db.Close()
}

// CurrentSeq is the seq of the last committed event.
func (s *Server) CurrentSeq() int64 { return s.seq.Load() }

// Epoch is this database's id, sent with every seq (see SPEC, Epoch).
func (s *Server) Epoch() string { return s.epoch }

// DBPath is the database file in use (CLRD_DB or DefaultDB).
func (s *Server) DBPath() string { return s.opt.DB }

// effectiveEnv is each CLRD_* setting in effect, defaults filled in, written
// the way the env variable takes it, so an agent can tell a user what to set.
// Nothing in Options is a secret.
func (s *Server) effectiveEnv() map[string]string {
	o, base, proxies := s.opt, "", make([]string, len(s.opt.TrustedProxies))
	imageAllow := make([]string, len(o.ImageAllow))
	if u, err := url.Parse(o.BaseURL); s.baseSet && err == nil {
		base = u.Redacted() // a password in it stays hidden
	}
	for i, p := range o.TrustedProxies {
		proxies[i] = p.String()
	}
	for i, ap := range o.ImageAllow {
		imageAllow[i] = ap.String()
	}
	public, hookAllow, metrics, implicitUploads := "on", "on", "off", "off"
	if o.HidePublicPages {
		public = "off"
	}
	if o.LockHookAllow {
		hookAllow = "off"
	}
	if o.Metrics {
		metrics = "on"
	}
	if o.NtfyImplicitUploads {
		implicitUploads = "on"
	}
	rate := func(n int) string { return strconv.Itoa(max(n, 0)) } // -1 is off, set as 0
	return map[string]string{
		"CLRD_LISTEN": o.Listen, "CLRD_DB": o.DB, "CLRD_BASE_URL": base, "CLRD_RETENTION": o.Retention.String(),
		"CLRD_ATTACHMENTS": o.Attachments, "CLRD_ATTACHMENT_MAX_MB": strconv.FormatInt(o.AttachmentMax>>20, 10),
		"CLRD_ATTACHMENT_TOTAL_MB": strconv.FormatInt(o.AttachmentTotal>>20, 10), "CLRD_PUBLIC_PAGES": public,
		"CLRD_IMAGE_ALLOW": strings.Join(imageAllow, ","),
		"CLRD_RATE_TOKEN":  rate(o.RateToken), "CLRD_RATE_TOPIC": rate(o.RateTopic), "CLRD_TRUSTED_PROXIES": strings.Join(proxies, ","),
		"CLRD_PROXY_AUTH_HEADER": o.ProxyAuthHeader, "CLRD_CONFIG": o.Config, "CLRD_HOOK_ALLOW": hookAllow, "CLRD_METRICS": metrics,
		"CLRD_OIDC_ISSUER": o.OIDCIssuer, "CLRD_OIDC_CLIENT_ID": o.OIDCClientID, "CLRD_OIDC_CLAIM": o.OIDCClaim,
		"CLRD_NTFY_TEMPLATE_DIR":     o.NtfyTemplateDir,
		"CLRD_NTFY_IMPLICIT_UPLOADS": implicitUploads, "CLRD_NTFY_CACHE_TOPICS": strings.Join(o.NtfyCacheTopics, ","),
		"CLRD_NTFY_REQUESTS_PER_MINUTE": rate(o.NtfyRequestsPerMinute), "CLRD_NTFY_MAX_SUBSCRIPTIONS": rate(o.NtfyMaxSubscriptions),
	}
}

// Path is p (a path from the root, like "/app") as the browser must see it:
// under the sub-path of CLRD_BASE_URL, if it has one.
func (s *Server) Path(p string) string { return s.prefix + p }

// Mount serves h for every path under prefix ("/docs" gets /docs and
// /docs/...; "/" gets only the exact root). Longest prefix wins and mounts
// are checked before the server's own routes. Call before Run.
func (s *Server) Mount(prefix string, h http.Handler) {
	prefix = "/" + strings.Trim(prefix, "/")
	for _, own := range []string{"/api", "/healthz", "/metrics", "/openapi.json", "/setup", "/v1"} {
		if prefix == own || strings.HasPrefix(prefix, own+"/") {
			panic("clrd: Mount: " + prefix + " belongs to the server")
		}
	}
	s.mounts = append(s.mounts, mount{prefix, h})
	sort.Slice(s.mounts, func(i, j int) bool { return len(s.mounts[i].prefix) > len(s.mounts[j].prefix) })
}

// NotFound serves h for a GET or HEAD that no route matches, outside /api/
// and /v1/, so the site can answer /llms.txt or send its own 404 page. A
// publish to /{topic} and ntfy's /{topic}/json and the like still route
// first. Call before Run.
func (s *Server) NotFound(h http.Handler) { s.pages = h }

// bodyTimeout bounds how long a client may take to send a request body. A
// server-wide ReadTimeout would also cut WebSocket and SSE streams.
var bodyTimeout = 30 * time.Second

const maxBody = 1 << 20 // no route takes more, except a file upload

// uploadTimeout bounds a file upload, which streams instead of being buffered.
var uploadTimeout = 10 * time.Minute

type implicitUploadBody struct {
	io.ReadCloser
	deadline time.Time
}

// isUpload reports a request whose body is a file: a multipart native publish
// an ntfy publish with a file name and no external URL, or a Pushover publish. Those stream to disk.
func isUpload(r *http.Request) bool {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		return false
	}
	if r.URL.Path == "/1/messages.json" { // Pushover: a file, or one in base64
		return r.Method == http.MethodPost
	}
	if r.URL.Path == "/api/v1/notifications" {
		mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		return r.Method == http.MethodPost && mt == "multipart/form-data"
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	return p != "" && strings.Count(p, "/") <= 1 && ntfyFilename(r) != "" && ntfyAttachURL(r) == "" // /{topic} or /{topic}/{sid}
}

// ServeHTTP routes to a mount when one matches, else to the API.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Under a sub-path, strip it so the routes match as at the root. A path
	// without it passes through: a proxy may strip it first, and the web
	// sign-in link calls back in with a bare path.
	if p := r.URL.Path; s.prefix != "" && (p == s.prefix || strings.HasPrefix(p, s.prefix+"/")) {
		r2, u := *r, *r.URL
		u.Path = cmp.Or(strings.TrimPrefix(p, s.prefix), "/")
		u.RawPath = strings.TrimPrefix(u.RawPath, s.prefix)
		r2.URL = &u
		r = &r2
	}
	p := r.URL.Path
	if _, ok := r.Context().Value(senderHintKey{}).(senderHint); !ok { // an in-process call (MCP) keeps its caller's
		r = r.WithContext(context.WithValue(r.Context(), senderHintKey{}, senderHint{r.UserAgent(), clientIP(r, s.opt.TrustedProxies)}))
	}
	var mounted http.Handler
	for _, m := range s.mounts {
		if m.prefix == "/" && r.Method != http.MethodGet && r.Method != http.MethodHead {
			continue // POST / is ntfy's JSON publish
		}
		if p == m.prefix || (m.prefix != "/" && strings.HasPrefix(p, m.prefix+"/")) {
			mounted = m.h
			break
		}
	}
	if r.ContentLength != 0 && mounted == nil && isUpload(r) {
		// Streamed to disk by the handler, under a longer deadline and the file cap.
		limit := s.opt.AttachmentMax + maxBody
		if r.URL.Path == "/1/messages.json" { // Pushover's base64 is a third bigger, and more once form-escaped
			limit += s.opt.AttachmentMax / 2
		}
		http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadTimeout))
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	} else if r.ContentLength != 0 && mounted == nil && s.ntfyImplicitUpload(r) {
		// The handler peeks under the message deadline before opting into the
		// attachment deadline. The file writer enforces the file cap.
		now := time.Now()
		http.NewResponseController(w).SetReadDeadline(now.Add(bodyTimeout))
		r.Body = &implicitUploadBody{http.MaxBytesReader(w, r.Body, s.opt.AttachmentMax+maxBody), now.Add(uploadTimeout)}
	} else if r.ContentLength > maxBody { // refused by its declared length, before a slow read can time out
		s.fail(w, errf(413, "too_large", "request body over %d bytes", maxBody))
		return
	} else if r.ContentLength != 0 { // read the whole body now, under a deadline
		rc := http.NewResponseController(w)
		rc.SetReadDeadline(time.Now().Add(bodyTimeout))
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		// On refusal the deadline stays, so net/http does not wait to drain the rest.
		if errors.Is(err, os.ErrDeadlineExceeded) {
			s.fail(w, errf(408, "timeout", "request body too slow"))
			return
		}
		if err != nil {
			s.fail(w, errf(400, "bad_request", "cannot read request body"))
			return
		}
		if len(b) > maxBody {
			s.fail(w, errf(413, "too_large", "request body over %d bytes", maxBody))
			return
		}
		rc.SetReadDeadline(time.Time{}) // long calls (MCP wait_for_reply) keep their context
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	if mounted != nil {
		mounted.ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodOptions && !strings.HasPrefix(p, "/api/") {
		// CORS preflight for the ntfy routes, answered on any path a mount does not own, like ntfy,
		// for the sites an admin allowed (ntfyorigins.go). "*" does not cover Authorization, so it is named.
		if err := s.ntfyCORS(w, r); err != nil {
			s.fail(w, err)
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Methods", "GET, PUT, POST, PATCH, DELETE")
		h.Set("Access-Control-Allow-Headers", "*, Authorization")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.pages != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		!strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/v1/") {
		if _, pat := s.mux.Handler(r); pat == "" { // no route, or only one for another method
			s.pages.ServeHTTP(w, r)
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

// Run listens on Options.Listen and runs the background tickers until ctx ends.
func (s *Server) Run(ctx context.Context) error {
	if err := s.applyConfig(ctx); err != nil { // first, so an admin token in it skips the setup link
		return err
	}
	if err := s.bootstrap(ctx); err != nil {
		return err
	}
	// Run returns only once every job has stopped, so the caller can close
	// the database without cutting a write short (#486).
	jctx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { stop(); wg.Wait() }()
	job := func(name string, d time.Duration, fn func(context.Context) error) {
		wg.Add(1)
		go func() { defer wg.Done(); s.every(jctx, name, d, fn) }()
	}
	job("snooze wake", wakeEvery, s.wakeSnoozed)
	job("expiry", wakeEvery, s.expireDue)
	job("repeats", wakeEvery, s.repeatDue)
	job("check-ins", wakeEvery, s.checkins)
	job("watches", watchEvery, s.pollWatches)
	job("prune", time.Hour, s.prune)
	job("unlink idle browsers", time.Hour, s.unlinkIdle)
	job("cache sweep", time.Hour, s.fetch.sweep)
	job("webhooks out", hookEvery, s.deliverHooks)
	job("epoch file", epochEvery, s.saveEpoch)
	wg.Add(1)
	go func() { defer wg.Done(); s.pushLoop(jctx) }()
	srv := &http.Server{Addr: s.opt.Listen, Handler: s, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }} // ends open streams on shutdown
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	s.log.Info("clrd listening", "addr", s.opt.Listen, "base_url", s.opt.BaseURL, "db", s.opt.DB)
	if !s.baseSet {
		s.log.Info("CLRD_BASE_URL not set: phone links use the address each browser opened clrd on; set it to your public https URL behind a proxy")
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

// wakeEvery is how often snoozed notifications are checked for waking.
var wakeEvery = 15 * time.Second

// jobFailures in a row mark a background job failing in /healthz.
const jobFailures = 3

func (s *Server) every(ctx context.Context, name string, d time.Duration, fn func(context.Context) error) {
	t := time.NewTicker(d)
	defer t.Stop()
	fails := 0
	for {
		if err := fn(ctx); err == nil {
			fails = 0
			s.failing.Delete(name)
		} else if ctx.Err() == nil {
			s.log.Error("background job", "job", name, "err", err)
			if fails++; fails >= jobFailures {
				s.failing.Store(name, true)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// route registers a pattern and remembers it for the openapi check.
func (s *Server) route(pattern string, h func(http.ResponseWriter, *http.Request) error) {
	s.routes = append(s.routes, pattern)
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			s.fail(w, err)
		}
	})
}

// api registers a native route that needs a token (cookie allowed).
// Keep the auth wrapper out of line to share it across API routes.
//
//go:noinline
func (s *Server) api(pattern string, h func(http.ResponseWriter, *http.Request, *Token) error) {
	s.route(pattern, func(w http.ResponseWriter, r *http.Request) error {
		tok := s.auth(r, true)
		if tok == nil {
			return errf(401, "unauthorized", noToken)
		}
		tok.follow = r.URL.Query().Get("subscribed") == "mine" // an app asks to follow its own set (#764, subs.go)
		return h(w, r, tok)
	})
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	status, code, msg := s.failStatus(w, err)
	writeJSON(w, status, map[string]string{"error": msg, "code": code})
}

// failStatus logs a 500 and sets Retry-After, for any error body shape.
func (s *Server) failStatus(w http.ResponseWriter, err error) (int, string, string) {
	status, code, msg := errorStatus(err)
	if ae := (*apiError)(nil); errors.As(err, &ae) && ae.retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(ae.retry.Seconds())))))
	}
	if status == 500 {
		s.log.Error("request failed", "err", err)
	}
	return status, code, msg
}

// writeNotif is writeJSON for a notification tok acted on: a copy, silenced
// as tok's stream gets it (forReader), so a client caching the reply keeps
// the same answer (#588). The copy leaves the committed event untouched.
func writeNotif(w http.ResponseWriter, status int, tok *Token, n *Notification) {
	c := *n
	forReader(tok, &c)
	writeJSON(w, status, &c)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func decodeJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody)).Decode(v); err != nil {
		return errf(400, "bad_request", "bad JSON body: %v", err)
	}
	return nil
}

func (s *Server) routesSetup() {
	s.route("GET /healthz", func(w http.ResponseWriter, r *http.Request) error {
		if err := s.db.PingContext(r.Context()); err != nil {
			return err
		}
		var failing []string // names only: the errors are in the log, not on a public page
		s.failing.Range(func(k, _ any) bool { failing = append(failing, k.(string)); return true })
		if len(failing) > 0 {
			sort.Strings(failing)
			writeJSON(w, 503, map[string]any{"ok": false, "seq": s.CurrentSeq(), "failing": failing})
			return nil
		}
		writeJSON(w, 200, map[string]any{"ok": true, "seq": s.CurrentSeq()})
		return nil
	})
	s.route("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("Vary", "Accept-Encoding")
		if !gzfs.Serve(w, r, serverFiles, "openapi.json") {
			http.ServeFileFS(w, r, serverFiles, "openapi.json")
		}
		return nil
	})
	// Public: only what the binary carries, which is all in the repo (#580).
	s.route("GET /api/v1/version", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write(clrd.VersionJSON())
		return err
	})
	s.route("GET /setup", s.handleSetup)
	s.route("POST /setup", s.handleSetup)
	s.route("POST /api/v1/session", s.handleSession)
	s.oidcRoutes()
	s.settingsRoutes()
	s.fetchRoutes()
	s.watchRoutes()
	s.route("DELETE /api/v1/session", s.handleSignOut)
	s.pairRoutes()
	s.linkRoutes()
	s.agentRoutes()
	s.deviceRoutes()
	s.pushRoutes()
	s.userRoutes()
	s.soundRoutes()
	s.subsRoutes()
	s.approveRoutes()
	s.clearsRoutes()

	s.api("POST /api/v1/notifications", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in PublishInput
		var n *Notification
		var err error
		if isUpload(r) {
			n, err = s.publishMultipart(r, tok)
		} else if err = decodeJSON(r, &in); err == nil {
			n, err = s.Publish(r.Context(), tok, in)
		}
		if err != nil {
			return err
		}
		writeJSON(w, 200, n)
		return nil
	})
	s.api("GET /api/v1/files/{id}", s.serveFile)
	s.api("GET /api/v1/notifications", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		q := r.URL.Query()
		seq := s.CurrentSeq() // before the query, so a ws?since=seq misses nothing
		limit, _ := strconv.Atoi(q.Get("limit"))
		ns, err := s.List(r.Context(), tok, ListQuery{Topics: splitList(q.Get("topic")), State: q.Get("state"),
			Q: q.Get("q"), Before: q.Get("before"), Limit: limit, All: subscribedAll(r)})
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"notifications": ns, "seq": seq, "epoch": s.epoch})
		return nil
	})
	s.api("GET /api/v1/notifications/{id}", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		n, err := s.Get(r.Context(), tok, r.PathValue("id"))
		if err != nil {
			return err
		}
		writeNotif(w, 200, tok, n)
		return nil
	})
	s.api("PATCH /api/v1/notifications/{id}", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in editInput
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		n, err := s.editCard(r.Context(), tok, r.PathValue("id"), in)
		if err != nil {
			return err
		}
		writeNotif(w, 200, tok, n)
		return nil
	})
	for _, action := range []string{"ack", "snooze", "dismiss", "resolve", "reopen"} {
		s.api("POST /api/v1/notifications/{id}/"+action, func(w http.ResponseWriter, r *http.Request, tok *Token) error {
			var in struct {
				For   string     `json:"for"`
				Until *time.Time `json:"until"`
				Via   string     `json:"via"`
			}
			err := decodeJSON(r, &in) // optional for every action but snooze: an old client sends no body
			var until *time.Time
			if action == "snooze" {
				if err != nil {
					return err
				}
				if until, err = snoozeUntil(in.For, in.Until); err != nil {
					return err
				}
			} else if action == "reopen" && err == nil {
				until = in.Until // #473: Undo of a Clear brings a snoozed row back snoozed
			}
			n, err := s.Act(r.Context(), tok, r.PathValue("id"), action, cleanVia(in.Via, "api"), until)
			if err != nil {
				return err
			}
			writeNotif(w, 200, tok, n)
			return nil
		})
	}
	s.api("POST /api/v1/notifications/{id}/reply", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in struct {
			Reply string `json:"reply"`
			Text  string `json:"text"`
			Seq   int64  `json:"seq"`
			Via   string `json:"via"`
		}
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		n, err := s.Reply(r.Context(), tok, r.PathValue("id"), in.Reply, in.Text, cleanVia(in.Via, "api"), in.Seq)
		if err != nil {
			return err
		}
		code := 200
		if n.ID != r.PathValue("id") { // an ask device: the confirm prompt, waiting for an allowed one
			code = 202
		}
		writeNotif(w, code, tok, n)
		return nil
	})
	s.api("POST /api/v1/notifications/{id}/mark", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in struct{ Mark, Note, Link string }
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		if in.Mark == "" {
			return errf(400, "bad_request", "mark must be seen or actioned")
		}
		n, err := s.SetMark(r.Context(), tok, r.PathValue("id"), in.Mark, in.Note, in.Link)
		if err != nil {
			return err
		}
		writeNotif(w, 200, tok, n)
		return nil
	})
	s.api("DELETE /api/v1/notifications/{id}/mark", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		n, err := s.SetMark(r.Context(), tok, r.PathValue("id"), "", "", "")
		if err != nil {
			return err
		}
		writeNotif(w, 200, tok, n)
		return nil
	})
	s.api("POST /api/v1/notifications/clear", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in struct {
			Topic string   `json:"topic"`
			IDs   []string `json:"ids"`
			Via   string   `json:"via"`
		}
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		ids, err := s.Clear(r.Context(), tok, in.Topic, in.IDs, cleanVia(in.Via, "api"))
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"cleared": len(ids), "ids": ids})
		return nil
	})
	s.api("GET /api/v1/topics", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		tok, err := s.viewed(r.Context(), tok, subscribedAll(r))
		if err != nil {
			return err
		}
		ts, err := s.Topics(r.Context(), tok)
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"topics": ts})
		return nil
	})
	s.api("GET /api/v1/format-check", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		by := r.URL.Query().Get("by")
		if by != "" && by != "topic" && by != "sender" {
			return errf(400, "bad_request", `by must be "topic" (the default) or "sender"`)
		}
		out, err := s.FormatCheck(r, tok, r.URL.Query().Get("topic"), by == "sender")
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	s.api("POST /api/v1/format-check/dismiss", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		in := struct {
			Topic     string `json:"topic"`
			Rule      string `json:"rule"`
			SenderID  string `json:"sender_id"`
			Dismissed *bool  `json:"dismissed"`
		}{}
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		if in.Rule == "" {
			return errf(400, "bad_request", `body needs "rule"; to turn the check off for a topic, set "format_check": false on the topic`)
		}
		on := in.Dismissed == nil || *in.Dismissed
		if err := s.SetFormatIgnore(r.Context(), tok, in.Topic, in.Rule, in.SenderID, on); err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"topic": in.Topic, "rule": in.Rule, "sender_id": in.SenderID, "dismissed": on})
		return nil
	})
	s.api("GET /api/v1/counts", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		tok, err := s.viewed(r.Context(), tok, subscribedAll(r))
		if err != nil {
			return err
		}
		c, err := s.Counts(r.Context(), tok)
		if err != nil {
			return err
		}
		if v := r.URL.Query().Get("keep_cleared_days"); v != "" { // preview before shortening the setting
			days, err := strconv.Atoi(v)
			if v == "default" { // what dropping a topic's own value would delete (#336)
				days, err = -1, nil
			} else if err == nil && days < 0 {
				err = strconv.ErrRange
			}
			if err != nil {
				return errf(400, "bad_request", "keep_cleared_days must be a whole number of days or default")
			}
			if c["would_remove"], err = s.WouldRemove(r.Context(), tok, days, r.URL.Query().Get("topic")); err != nil {
				return err
			}
		}
		writeJSON(w, 200, c)
		return nil
	})
	s.api("PUT /api/v1/topics/{topic}", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in struct {
			Icon        *string `json:"icon"`
			StatusIcon  *string `json:"status_icon"` // built-in monochrome Android status bar icon (#1056), "" for default
			Checkin     *string `json:"checkin"`
			FormatCheck *bool   `json:"format_check"` // false turns the format check off for the topic (#320)
			// DeviceActions lets publishers add http and broadcast actions (#401). Admin only.
			DeviceActions *bool `json:"device_actions"`
			KeepResolved  *bool `json:"keep_resolved"`
		}
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		if in.Icon == nil && in.StatusIcon == nil && in.Checkin == nil && in.FormatCheck == nil && in.DeviceActions == nil && in.KeepResolved == nil { // a missing key must not wipe anything
			return errf(400, "bad_request", `body needs "icon" (a URL, or "" to remove it), "status_icon" (a built-in name, or "" for default), "checkin" (like "25h", or "" for off), "format_check", "device_actions" or "keep_resolved" (true or false)`)
		}
		topic, out := r.PathValue("topic"), map[string]any{"topic": r.PathValue("topic")}
		if in.DeviceActions != nil { // checked first, so a publisher's mixed body changes nothing
			if err := tok.need(ScopeAdmin, topic); err != nil {
				return err
			}
		}
		if in.Icon != nil { // checked before the timer changes, so a bad icon changes nothing
			if err := checkImageURL("icon", *in.Icon); err != nil {
				return err
			}
		}
		if in.StatusIcon != nil { // checked before other fields change, so a bad status_icon changes nothing
			if err := checkStatusIcon(*in.StatusIcon); err != nil {
				return err
			}
		}
		if in.Checkin != nil {
			var every time.Duration
			if *in.Checkin != "" {
				d, err := time.ParseDuration(*in.Checkin)
				if err != nil || d == 0 { // only "" turns it off
					return errf(400, "bad_request", `checkin must be a duration like "25h" or "30m"`)
				}
				every = d
			}
			if err := s.SetTopicCheckin(r.Context(), tok, topic, every); err != nil {
				return err
			}
			out["checkin"] = *in.Checkin
		}
		if in.Icon != nil {
			if err := s.SetTopicIcon(r.Context(), tok, topic, *in.Icon); err != nil {
				return err
			}
			out["icon"] = *in.Icon
		}
		if in.StatusIcon != nil {
			if err := s.SetTopicStatusIcon(r.Context(), tok, topic, *in.StatusIcon); err != nil {
				return err
			}
			out["status_icon"] = *in.StatusIcon
		}
		if in.FormatCheck != nil {
			if err := s.SetFormatIgnore(r.Context(), tok, topic, "", "", !*in.FormatCheck); err != nil {
				return err
			}
			out["format_check"] = *in.FormatCheck
		}
		if in.DeviceActions != nil {
			if err := s.SetTopicDeviceActions(r.Context(), tok, topic, *in.DeviceActions); err != nil {
				return err
			}
			out["device_actions"] = *in.DeviceActions
		}
		if in.KeepResolved != nil {
			if err := s.SetTopicKeepResolved(r.Context(), tok, topic, *in.KeepResolved); err != nil {
				return err
			}
			out["keep_resolved"] = *in.KeepResolved
		}
		writeJSON(w, 200, out)
		return nil
	})
	s.api("GET /api/v1/tokens", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		if err := tok.needFullAdmin(); err != nil {
			return err
		}
		ts, err := s.Tokens(r.Context(), time.Time{})
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"tokens": ts})
		return nil
	})
	s.api("POST /api/v1/tokens", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		if err := tok.needFullAdmin(); err != nil {
			return err
		}
		var in struct {
			Name    string   `json:"name"`
			Scopes  []string `json:"scopes"`
			Topics  []string `json:"topics"`
			Grants  []Grant  `json:"grants"`
			Approve string   `json:"approve"`
			User    string   `json:"user"`    // the person it belongs to (#143)
			Expires string   `json:"expires"` // "30d", "12h" or an RFC 3339 time; "" for never (#846)
		}
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		at, err := ParseExpiry(in.Expires)
		if err != nil {
			return err
		}
		if in.Grants != nil && len(in.Grants) == 0 { // empty would mean every topic, not none
			return errf(400, "bad_request", "grants is empty: leave it out for every topic, or list at least one grant")
		}
		// A new token starts denied whoever makes it (#187): raising it is the
		// same change as for any device, PUT /api/v1/devices/{id}/approve.
		if in.Approve != "" && in.Approve != ApproveDenied {
			return errf(400, "bad_request", "a new token starts denied; raise it with PUT /api/v1/devices/{id}/approve")
		}
		t, raw, err := s.createToken(r.Context(), &Token{Name: in.Name, Scopes: in.Scopes, Topics: in.Topics, Grants: in.Grants, Approve: ApproveDenied, User: in.User, ExpiresAt: at})
		if err != nil {
			return err
		}
		writeJSON(w, 200, struct {
			*Token
			Secret string `json:"token"`
		}{t, raw})
		return nil
	})
	s.api("DELETE /api/v1/tokens/{id}", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		if err := s.RevokeToken(r.Context(), tok, r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	s.api("PUT /api/v1/tokens/{id}", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in struct {
			Name string `json:"name"`
		}
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		id := r.PathValue("id")
		if err := s.RenameToken(r.Context(), tok, id, in.Name); err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"id": id, "name": deviceName(in.Name, "")})
		return nil
	})
	s.api("POST /api/v1/tokens/{id}/rotate", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		id := r.PathValue("id")
		raw, err := s.RotateToken(r.Context(), tok, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"id": id, "token": raw})
		return nil
	})
	s.api("GET /api/v1/server", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		if err := tok.need(ScopeAdmin, ""); err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"env": s.effectiveEnv()})
		return nil
	})
	s.api("GET /api/v1/ntfy/ignored", s.handleNtfyIgnored)
	s.api("GET /api/v1/ws", s.handleWS)
	s.api("GET /api/v1/events", s.handleEvents)
	s.api("GET /api/v1/events/sse", s.handleSSE)

	// By external id, for scripts and monitors. No cookie: never a browser.
	for _, action := range []string{"resolve", "ack"} {
		s.route("POST /{topic}/{external_id}/"+action, func(w http.ResponseWriter, r *http.Request) error {
			var in struct {
				Via string `json:"via"`
			}
			_ = decodeJSON(r, &in) // optional: scripts send no body
			n, err := s.ActByKey(r.Context(), s.auth(r, false), r.PathValue("topic"), r.PathValue("external_id"), action, cleanVia(in.Via, "api"))
			if err != nil {
				return err
			}
			writeJSON(w, 200, n)
			return nil
		})
	}
	s.webhookRoutes()
	s.hookOutRoutes()
	s.silenceRoutes()
	s.senderRoutes()
	s.statsRoutes()
	s.ntfyRoutes()
	s.gotifyAppRoutes()
	s.pushoverRoutes()
	s.ntfyAnonymousRoutes()
	s.ntfyOriginRoutes()
	s.hookAllowRoutes()
}

// snoozeUntil reads {"for":"1h"} or {"until":"RFC3339"}.
func snoozeUntil(forStr string, until *time.Time) (*time.Time, error) {
	if until != nil {
		return until, nil
	}
	d, err := parseDuration(forStr)
	if err != nil || d <= 0 {
		return nil, errf(400, "bad_request", "snooze needs \"for\" (like 1h) or \"until\" (RFC3339)")
	}
	t := time.Now().Add(d)
	return &t, nil
}
