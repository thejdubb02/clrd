package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	watchEvery    = 5 * time.Second
	watchMin      = time.Minute
	watchMax      = 24 * time.Hour
	watchDuration = 365 * 24 * time.Hour
	watchLimit    = 10
	watchFailures = 3
	viaWatchCheck = "watch_check"
)

// WatchInput is the specification stored with each watch.
type WatchInput struct {
	Topic     string   `json:"topic"`
	URL       string   `json:"url"`
	FieldPath string   `json:"field_path,omitempty"`
	Interval  string   `json:"interval"`
	Rule      string   `json:"rule"`
	Threshold *float64 `json:"threshold,omitempty"`
	Title     string   `json:"title"`
	Message   string   `json:"message"`
	End       string   `json:"end"`
	Duration  string   `json:"duration,omitempty"`
}

// Watch is the watch specification and its current polling state.
type Watch struct {
	WatchInput
	ID        string     `json:"id"`
	NextAt    time.Time  `json:"next_at"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
	CardID    string     `json:"card_id,omitempty"`
	LastError string     `json:"last_error,omitempty"`

	owner       string
	previous    sql.NullFloat64
	fired       float64
	recoveredAt int64
	failures    int
}

func parseWatchAllow(raw string) ([]netip.AddrPort, error) {
	var allow []netip.AddrPort
	for _, entry := range splitList(raw) {
		ap, err := netip.ParseAddrPort(entry)
		if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" {
			return nil, fmt.Errorf("CLRD_WATCH_ALLOW: expected an IP address with a port, like 127.0.0.1:8081")
		}
		allow = append(allow, netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()))
	}
	return allow, nil
}

func newWatchFetcher(allow []netip.AddrPort) *fetcher {
	f := newGuardedFetcher("", func(ip netip.Addr, port string) bool {
		if publicFetchAddress(ip, port) {
			return true
		}
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && slices.Contains(allow, netip.AddrPortFrom(ip.Unmap(), uint16(n)))
	})
	f.client.Transport.(*http.Transport).MaxResponseHeaderBytes = fetchMax
	redirect := f.client.CheckRedirect
	f.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Referer") // query parameters can contain the source's API key
		return redirect(req, via)
	}
	return f
}

func (s *Server) watchURL(raw string) (*url.URL, error) {
	if len(raw) > 2048 {
		return nil, errf(400, "bad_request", "url must be at most 2048 bytes")
	}
	u, err := url.Parse(raw)
	if err != nil || checkURL(u) != nil || u.Hostname() == "" || u.Fragment != "" {
		return nil, errf(400, "bad_request", "url must be an absolute HTTP or HTTPS source URL without user info or a fragment")
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if !s.watchFetch.allow(ip, port) {
			return nil, errf(400, "bad_request", "url address or port is blocked; use a public address on port 80 or 443, or ask the admin to allow the source")
		}
	} else if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return nil, errf(400, "bad_request", "url port must be between 1 and 65535")
	}
	return u, nil
}

func watchDelay(field, value string, ceiling time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	switch {
	case err != nil:
		return 0, errf(400, "bad_request", "%s must be a duration like 5m, got %q", field, value)
	case d < watchMin:
		return 0, errf(400, "bad_request", "%s must be at least 1m, got %s", field, value)
	case d > ceiling:
		return 0, errf(400, "bad_request", "%s must be at most %s, got %s", field, ceiling, value)
	default:
		return d, nil
	}
}

func (s *Server) validateWatch(in *WatchInput) (time.Duration, error) {
	if _, err := s.watchURL(in.URL); err != nil {
		return 0, err
	}
	if in.Interval == "" {
		in.Interval = "5m"
	}
	if _, err := watchDelay("interval", in.Interval, watchMax); err != nil {
		return 0, err
	}
	switch in.Rule {
	case "above", "below", "changes_by_percent":
		if len(in.FieldPath) > 256 || !validWatchPath(in.FieldPath) {
			return 0, errf(400, "bad_request", "field_path must be a dot path like bitcoin.usd or a JSON Pointer like /bitcoin/usd (1 to 256 bytes)")
		}
		if in.Threshold == nil || math.IsNaN(*in.Threshold) || math.IsInf(*in.Threshold, 0) {
			return 0, errf(400, "bad_request", "threshold must be a finite number for rule %s", in.Rule)
		}
		if in.Rule == "changes_by_percent" && *in.Threshold <= 0 {
			return 0, errf(400, "bad_request", "threshold must be greater than zero for changes_by_percent")
		}
	case "status_not_200":
		if in.FieldPath != "" || in.Threshold != nil {
			return 0, errf(400, "bad_request", "omit field_path and threshold for status_not_200")
		}
	default:
		return 0, errf(400, "bad_request", "rule must be above, below, changes_by_percent or status_not_200")
	}
	if strings.TrimSpace(in.Title) == "" || utf8.RuneCountInString(in.Title) > 200 {
		return 0, errf(400, "bad_request", "title must be 1 to 200 characters")
	}
	if strings.TrimSpace(in.Message) == "" || utf8.RuneCountInString(in.Message) > 2000 {
		return 0, errf(400, "bad_request", "message must be 1 to 2000 characters; use {value} for the checked value")
	}
	if in.End == "" {
		in.End = "cleared"
	}
	switch in.End {
	case "duration":
		return watchDelay("duration", in.Duration, watchDuration)
	case "cleared", "never":
		if in.Duration != "" {
			return 0, errf(400, "bad_request", "use end=duration to set duration")
		}
	default:
		return 0, errf(400, "bad_request", "end must be cleared, duration or never")
	}
	return 0, nil
}

const watchCols = `id, owner, spec, next_at, ends_at, card_id, previous, fired, recovered_at, failures, last_error`

func scanWatch(r scanner) (*Watch, error) {
	w := new(Watch)
	var spec string
	var next int64
	var ends sql.NullInt64
	if err := r.Scan(&w.ID, &w.owner, &spec, &next, &ends, &w.CardID,
		&w.previous, &w.fired, &w.recoveredAt, &w.failures, &w.LastError); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(spec), &w.WatchInput); err != nil {
		return nil, err
	}
	w.NextAt = fromMS(next)
	if ends.Valid {
		end := fromMS(ends.Int64)
		w.EndsAt = &end
	}
	return w, nil
}

func (s *Server) CreateWatch(ctx context.Context, tok *Token, in WatchInput) (*Watch, error) {
	if err := validTopic(in.Topic); err != nil {
		return nil, err
	}
	if err := tok.need(ScopePublish, in.Topic); err != nil {
		return nil, err
	}
	duration, err := s.validateWatch(&in)
	if err != nil {
		return nil, err
	}
	w := &Watch{WatchInput: in, owner: tok.ID}
	spec, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	_, err = s.write(ctx, func(tx *sql.Tx) ([]Event, error) {
		current, err := s.watchToken(ctx, tx, tok.ID)
		if err != nil {
			return nil, err
		}
		if err := current.need(ScopePublish, in.Topic); err != nil {
			return nil, err
		}
		w.NextAt = now()
		w.ID = s.newID(w.NextAt)
		if duration != 0 {
			end := w.NextAt.Add(duration)
			w.EndsAt = &end
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO watches (id, owner, spec, next_at, ends_at)
			SELECT ?, ?, ?, ?, ? WHERE (SELECT count(*) FROM watches WHERE owner = ? AND (ends_at IS NULL OR ends_at > ?)) < ?`,
			w.ID, w.owner, string(spec), ms(w.NextAt), nullMS(w.EndsAt), w.owner, ms(w.NextAt), watchLimit)
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil, errf(409, "conflict", "this token has %d watches; delete one before creating another", watchLimit)
		}
		return nil, nil
	})
	return w, err
}

// Watches lists the caller's own watches on topics it can still publish to.
// Source URLs can carry API keys, so even other publishers cannot list them.
func (s *Server) Watches(ctx context.Context, tok *Token) ([]*Watch, error) {
	if err := tok.need(ScopePublish, ""); err != nil {
		return nil, err
	}
	watches, err := s.readWatches(ctx, `WHERE owner = ? AND (ends_at IS NULL OR ends_at > ?) ORDER BY id`, tok.ID, ms(now()))
	if err != nil {
		return nil, err
	}
	visible := watches[:0]
	for _, w := range watches {
		if tok.may(ScopePublish, w.Topic) {
			visible = append(visible, w)
		}
	}
	return visible, nil
}

func (s *Server) readWatches(ctx context.Context, where string, args ...any) ([]*Watch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+watchCols+` FROM watches `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Watch{}
	for rows.Next() {
		w, err := scanWatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Server) DeleteWatch(ctx context.Context, tok *Token, id string) error {
	if err := tok.need(ScopePublish, ""); err != nil {
		return err
	}
	var topic string
	err := s.db.QueryRowContext(ctx, `SELECT json_extract(spec, '$.topic') FROM watches WHERE id = ? AND owner = ?`, id, tok.ID).Scan(&topic)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !tok.may(ScopePublish, topic)) {
		return errf(404, "not_found", "watch not found; list this token's watches to get its id")
	}
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM watches WHERE id = ? AND owner = ?`, id, tok.ID)
	return err
}

func removeWatch(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM watches WHERE id = ?`, id)
	return err
}

// Detach standing watches, and end all other watches tied to a cleared card
// in the same transaction, even if someone reopens it before the next poll.
func endClearedWatch(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE watches SET card_id = '' WHERE card_id = ? AND json_extract(spec, '$.end') = 'never'`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM watches WHERE card_id = ?`, id)
	return err
}

func (s *Server) watchRoutes() {
	s.api("POST /api/v1/watches", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var in WatchInput
		decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil {
			return errf(400, "bad_request", "bad watch JSON: %v", err)
		}
		if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
			return errf(400, "bad_request", "send one watch JSON object per request")
		}
		out, err := s.CreateWatch(r.Context(), tok, in)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, out)
		return nil
	})
	s.api("GET /api/v1/watches", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		out, err := s.Watches(r.Context(), tok)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"watches": out})
		return nil
	})
	s.api("DELETE /api/v1/watches/{id}", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		if err := s.DeleteWatch(r.Context(), tok, r.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// Reuse the effective grant and inherited expiry checks without updating
// last_seen_at on behalf of an unattended watch.
func (s *Server) watchToken(ctx context.Context, q querier, id string) (*Token, error) {
	tok, err := scanToken(q.QueryRowContext(ctx, `SELECT `+tokenCols+` FROM tokens WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil {
		err = s.withUser(ctx, tok)
	}
	if err == nil {
		err = s.withEnds(ctx, tok)
	}
	if err != nil || tok.expired() {
		return nil, err
	}
	return tok, nil
}
