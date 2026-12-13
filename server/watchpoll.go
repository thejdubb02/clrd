package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// pollWatches uses a small batch and the guarded fetcher's eight request
// slots. Never hold the write lock while waiting on an upstream service.
func (s *Server) pollWatches(ctx context.Context) error {
	watches, err := s.readWatches(ctx, `WHERE next_at <= ? ORDER BY next_at, id LIMIT 16`, ms(now()))
	if err != nil {
		return err
	}
	results := make([]error, len(watches))
	var wg sync.WaitGroup
	for i, w := range watches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = s.pollWatch(ctx, w)
		}()
	}
	wg.Wait()
	return errors.Join(results...)
}

func (s *Server) pollWatch(ctx context.Context, due *Watch) error {
	tok, err := s.watchToken(ctx, s.db, due.owner)
	if err != nil {
		return err
	}
	var result watchResult
	if tok != nil && tok.may(ScopePublish, due.Topic) && (due.EndsAt == nil || now().Before(*due.EndsAt)) {
		result = s.sampleWatch(ctx, &due.WatchInput)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, err = s.write(ctx, func(tx *sql.Tx) ([]Event, error) {
		w, err := scanWatch(tx.QueryRowContext(ctx, `SELECT `+watchCols+` FROM watches WHERE id = ? AND next_at = ?`, due.ID, ms(due.NextAt)))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil // deleted or already checked while the request was running
		}
		if err != nil {
			return nil, err
		}
		t := now()
		// An immediate SQLite transaction holds the write lock while the
		// inherited grant and expiry lookups read the last committed state.
		tok, err := s.watchToken(ctx, tx, w.owner)
		if err != nil {
			return nil, err
		}
		if tok == nil || !tok.may(ScopePublish, w.Topic) || (w.EndsAt != nil && !t.Before(*w.EndsAt)) {
			return nil, removeWatch(ctx, tx, w.ID)
		}
		if !result.attempted {
			return nil, nil
		}
		return s.applyWatch(ctx, tx, tok, w, result, t)
	})
	return err
}

type watchResult struct {
	attempted bool
	value     float64
	problem   string
	offline   bool // a transport failure can start a health incident after three misses
}

func (s *Server) sampleWatch(ctx context.Context, w *WatchInput) watchResult {
	result := watchResult{attempted: true}
	u, err := s.watchURL(w.URL)
	if err != nil {
		result.problem = "Source URL is blocked; use an allowed address and port."
		return result
	}
	limit := int64(fetchMax)
	if w.Rule == "status_not_200" {
		limit = 0
	}
	body, _, status, err := s.watchFetch.getStatus(ctx, u, limit)
	switch {
	case errors.Is(err, errBlocked):
		result.problem = "Source address or port is blocked; use a public source or ask the admin to allow it."
	case errors.Is(err, errFetchTooLarge):
		result.problem = "Source response exceeds 1 MiB; use a smaller JSON endpoint."
	case status != 0 && w.Rule == "status_not_200":
		result.value = float64(status)
	case status != 0 && err != nil:
		result.problem = fmt.Sprintf("Source returned HTTP %d; use a JSON endpoint that returns HTTP 200.", status)
	case err != nil:
		result.problem = "Cannot reach the source; check its URL and availability."
		result.offline = true
	default:
		if value, ok := watchNumber(body, w.FieldPath); ok {
			result.value = value
		} else {
			result.problem = "Source must return JSON with a finite number at field_path; check the response and path."
		}
	}
	return result
}

var pointerUnescape = strings.NewReplacer("~1", "/", "~0", "~")

func validWatchPath(path string) bool {
	if strings.HasPrefix(path, "/") {
		// RFC 6901 escapes are ~0 and ~1. Every other ~ is a typo.
		return !strings.Contains(strings.NewReplacer("~0", "", "~1", "").Replace(path), "~")
	}
	return path != "" && !strings.HasPrefix(path, ".") && !strings.HasSuffix(path, ".") && !strings.Contains(path, "..")
}

func watchNumber(body []byte, path string) (float64, bool) {
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return 0, false
	}
	parts := strings.Split(path, ".")
	if strings.HasPrefix(path, "/") {
		parts = strings.Split(path[1:], "/")
		for i, part := range parts {
			parts[i] = pointerUnescape.Replace(part)
		}
	}
	for _, key := range parts {
		switch node := value.(type) {
		case map[string]any:
			value = node[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(node) || strconv.Itoa(i) != key {
				return 0, false
			}
			value = node[i]
		default:
			return 0, false
		}
	}
	switch n := value.(type) {
	case float64:
		return n, true
	case string:
		if v, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			return v, true
		}
	}
	return 0, false
}

func (w *Watch) crossed(v float64) bool {
	p := w.previous.Float64
	if w.Rule == "status_not_200" {
		return v != 200 && (!w.previous.Valid || p == 200)
	}
	if !w.previous.Valid {
		return false
	}
	switch w.Rule {
	case "above":
		return p <= *w.Threshold && v > *w.Threshold
	case "below":
		return p >= *w.Threshold && v < *w.Threshold
	default: // changes_by_percent, relative to the last valid sample
		return p != 0 && math.Abs(percentChange(p, v)) >= *w.Threshold
	}
}

func percentChange(base, value float64) float64 {
	if diff := value - base; !math.IsInf(diff, 0) {
		return diff / math.Abs(base) * 100
	}
	return (value/math.Abs(base) - math.Copysign(1, base)) * 100
}

func (s *Server) applyWatch(ctx context.Context, tx *sql.Tx, tok *Token, w *Watch, result watchResult, t time.Time) ([]Event, error) {
	var card *Notification
	if w.CardID != "" {
		n, err := getNotification(ctx, tx, "id = ?", w.CardID)
		switch {
		case isNotFound(err) || (err == nil && n.Final()):
			// Some retention policies can remove the card itself.
			if w.End != "never" {
				return nil, removeWatch(ctx, tx, w.ID)
			}
			w.CardID = ""
		case err != nil:
			return nil, err
		default:
			card = n
		}
	}

	eventType := EventUpdated
	if result.problem != "" {
		w.LastError = result.problem
		if w.failures == watchFailures {
			return nil, saveWatchCheck(ctx, tx, w, t)
		}
		w.failures++
		if w.failures < watchFailures {
			return nil, saveWatchCheck(ctx, tx, w, t)
		}
		switch {
		case card != nil:
			card.Message += "\n\nSource not answering."
			card.CheckedAt = &t
		case w.Rule == "status_not_200" && result.offline && w.crossed(0):
			// No HTTP response is also an outage after three misses.
			eventType = EventCreated
		}
	} else {
		w.failures, w.LastError = 0, ""
		if card == nil && w.crossed(result.value) {
			eventType = EventCreated
		}
		if card != nil {
			w.refreshCard(card, result.value, t)
		}
	}

	if eventType == EventCreated {
		if err := s.publishLimit(tok, w.Topic); err != nil {
			// Preserve the crossing baseline and try again at the next check.
			// Keep a transport outage one failure away from its first alert.
			if result.problem != "" {
				w.failures--
			}
			w.LastError = "Publish rate limit reached; the watch will retry on its next check."
			return nil, saveWatchCheck(ctx, tx, w, t)
		}
		var err error
		card, err = s.newWatchCard(ctx, tx, tok, w, result.value, t)
		if err != nil {
			return nil, err
		}
	}
	if result.problem == "" || eventType == EventCreated {
		w.previous = sql.NullFloat64{Float64: result.value, Valid: true}
	}
	if err := saveWatchCheck(ctx, tx, w, t); err != nil || card == nil {
		return nil, err
	}
	e := Event{Type: eventType, Notification: card}
	if eventType == EventUpdated {
		e.Via = viaWatchCheck
	}
	return []Event{e}, nil
}

func saveWatchCheck(ctx context.Context, tx *sql.Tx, w *Watch, t time.Time) error {
	interval, err := time.ParseDuration(w.Interval)
	if err != nil {
		return err
	}
	next := t.Add(interval)
	if w.EndsAt != nil && w.EndsAt.Before(next) {
		next = *w.EndsAt
	}
	_, err = tx.ExecContext(ctx, `UPDATE watches SET next_at = ?, card_id = ?, previous = ?, fired = ?, recovered_at = ?, failures = ?, last_error = ? WHERE id = ?`,
		ms(next), w.CardID, w.previous, w.fired, w.recoveredAt, w.failures, w.LastError, w.ID)
	return err
}

func (s *Server) newWatchCard(ctx context.Context, tx *sql.Tx, tok *Token, w *Watch, value float64, t time.Time) (*Notification, error) {
	icon := ""
	if err := tx.QueryRowContext(ctx, `SELECT icon FROM topics WHERE topic = ?`, w.Topic).Scan(&icon); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	sender, err := topIn(ctx, tx, tok.ID)
	if err != nil {
		return nil, err
	}
	card := &Notification{ID: s.newID(t), Topic: w.Topic, Format: FormatText, Priority: 3, Icon: icon,
		State: Active, StateBy: tok.Name, StateByID: tok.ID, CreatedAt: t, CheckedAt: &t, Tags: []string{}, Actions: []Action{}, sender: sender}
	card.Title, card.Message = w.render(value)
	w.CardID = card.ID
	w.fired, w.recoveredAt = value, 0
	return card, nil
}

func (w *Watch) render(value float64) (string, string) {
	text := strconv.FormatFloat(value, 'f', -1, 64)
	if len(text) > 32 {
		text = strconv.FormatFloat(value, 'g', -1, 64)
	}
	if w.Rule == "status_not_200" {
		if value == 0 {
			text = "source not answering"
		} else {
			text = "HTTP " + text
		}
	}
	message := strings.ReplaceAll(w.Message, "{value}", text)
	if !strings.Contains(w.Title, "{value}") && !strings.Contains(w.Message, "{value}") {
		message += "\n\nCurrent value: " + text
	}
	return strings.ReplaceAll(w.Title, "{value}", text), message
}

func (w *Watch) refreshCard(n *Notification, value float64, t time.Time) {
	n.Title, n.Message = w.render(value)
	n.CheckedAt = &t
	if w.Rule == "status_not_200" {
		if value != 200 {
			w.recoveredAt = 0
			n.Message += "\n\nStill down."
			return
		}
		if w.recoveredAt == 0 {
			w.recoveredAt = ms(t)
		}
		n.Message += "\n\nBack up at " + fromMS(w.recoveredAt).Format("15:04 UTC") + "."
		return
	}
	base := w.fired
	diff := value - base
	if math.IsInf(diff, 0) {
		return
	}
	n.Message += fmt.Sprintf("\n\nChange since alert: %+.8g", diff)
	if base != 0 {
		if pct := percentChange(base, value); !math.IsInf(pct, 0) {
			n.Message += fmt.Sprintf(" (%+.2f%%)", pct)
		}
	}
	n.Message += "."
}
