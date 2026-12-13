package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWatchAPI(t *testing.T) {
	s, ts, admin := newTest(t)
	writer := mkToken(t, s, "market writer", []string{ScopePublish}, []string{"market"})
	reader := mkToken(t, s, "market reader", []string{ScopeRead}, []string{"market"})
	const path = "/api/v1/watches"
	in := map[string]any{"topic": "market", "url": "https://example.com/price", "field_path": "bitcoin.usd",
		"rule": "above", "threshold": 100000, "title": "BTC", "message": "Now {value}"}
	if code, out := call(t, ts, "POST", path, reader, in); code != 403 {
		t.Fatalf("read-only create: %d %v", code, out)
	}
	in["interval"] = "10s"
	if code, out := call(t, ts, "POST", path, writer, in); code != 400 || out["error"] != "interval must be at least 1m, got 10s" {
		t.Fatalf("short interval: %d %v", code, out)
	}
	delete(in, "interval")
	code, out := call(t, ts, "POST", path, writer, in)
	if code != 201 || out["interval"] != "5m" || out["end"] != "cleared" {
		t.Fatalf("create: %d %v", code, out)
	}
	id, _ := out["id"].(string)
	if code, out := call(t, ts, "GET", path, writer, nil); code != 200 || len(out["watches"].([]any)) != 1 {
		t.Fatalf("list: %d %v", code, out)
	}
	if code, out := call(t, ts, "GET", path, admin, nil); code != 200 || len(out["watches"].([]any)) != 0 {
		t.Fatalf("another token's list: %d %v", code, out)
	}
	if code, out := call(t, ts, "DELETE", path+"/"+id, admin, nil); code != 404 {
		t.Fatalf("another token's delete: %d %v", code, out)
	}
	if code, out := call(t, ts, "DELETE", path+"/"+id, writer, nil); code != 204 {
		t.Fatalf("delete: %d %v", code, out)
	}
}

func watchSource(t *testing.T, s *Server, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	address := netip.MustParseAddrPort(upstream.Listener.Addr().String())
	s.watchFetch.client.CloseIdleConnections()
	s.watchFetch = newWatchFetcher([]netip.AddrPort{address})
	return upstream
}

func nextWatchCheck(t *testing.T, s *Server) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE watches SET next_at = ?`, ms(now().Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	if err := s.pollWatches(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func priceWatch(source string) WatchInput {
	limit := 100.0
	return WatchInput{Topic: "market", URL: source, FieldPath: "data.amount", Interval: "1m",
		Rule: "above", Threshold: &limit, Title: "BTC: {value}", Message: "Now {value}", End: "cleared"}
}

func watchEvents(s *Server, t *testing.T) func(kind string) Event {
	t.Helper()
	stream, done := s.Subscribe()
	t.Cleanup(done)
	return func(kind string) Event {
		t.Helper()
		select {
		case e := <-stream:
			if e.Type != kind {
				t.Fatalf("got %s event, want %s: %s", e.Type, kind, e.Raw)
			}
			return e
		default:
			t.Fatalf("expected event %s", kind)
			return Event{}
		}
	}
}

func TestWatchPriceLifecycle(t *testing.T) {
	s, ts, rawToken := newTest(t)
	ctx := context.Background()
	tok := s.lookupToken(ctx, rawToken)
	events := watchEvents(s, t)
	var price atomic.Int32
	var fail atomic.Bool
	source := watchSource(t, s, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "service unavailable", 503)
			return
		}
		fmt.Fprintf(w, `{"data":{"amount":"%d"}}`, price.Load())
	})
	price.Store(99)
	w, err := s.CreateWatch(ctx, tok, priceWatch(source.URL))
	if err != nil {
		t.Fatal(err)
	}
	nextWatchCheck(t, s)
	if s.CurrentSeq() != 0 {
		t.Fatal("first price is a baseline")
	}
	price.Store(101)
	nextWatchCheck(t, s)
	created := events(EventCreated)
	id := created.Notification.ID
	if created.Notification.CheckedAt == nil || created.Notification.Message != "Now 101" || !rings(created) {
		t.Fatalf("first alert: %s", created.Raw)
	}

	if _, err := s.Act(ctx, tok, id, "ack", "test", nil); err != nil {
		t.Fatal(err)
	}
	events(EventState)
	price.Store(105)
	nextWatchCheck(t, s)
	updated := events(EventUpdated)
	card, err := s.Get(ctx, tok, id)
	if err != nil || card.CheckedAt == nil || card.CheckedAt.Before(*created.Notification.CheckedAt) {
		t.Fatalf("checked_at was not stored: %+v, %v", card, err)
	}
	if rings(updated) || updated.Via != viaWatchCheck || card.State != Acknowledged ||
		card.Title != "BTC: 105" || card.Message != "Now 105\n\nChange since alert: +4 (+3.96%)." {
		t.Fatalf("refresh should be quiet and keep the same acknowledged card: %s", updated.Raw)
	}

	fail.Store(true)
	nextWatchCheck(t, s)
	nextWatchCheck(t, s)
	if s.CurrentSeq() != updated.Seq {
		t.Fatal("source should get three tries before a notice")
	}
	nextWatchCheck(t, s)
	failed := events(EventUpdated)
	if rings(failed) || !strings.Contains(failed.Notification.Message, "Source not answering.") {
		t.Fatalf("failure notice: %s", failed.Raw)
	}
	nextWatchCheck(t, s)
	if s.CurrentSeq() != failed.Seq {
		t.Fatal("a continuing failure should not produce more events")
	}

	fail.Store(false)
	price.Store(106)
	nextWatchCheck(t, s)
	recovered := events(EventUpdated)
	if recovered.Notification.ID != id || strings.Contains(recovered.Notification.Message, "not answering") {
		t.Fatalf("recovery must refresh the existing card: %s", recovered.Raw)
	}
	// ntfy cannot apply the refresh silently. The refreshes are
	// skipped on its stream while the normal state event survives.
	code, body := raw(t, "GET", ts.URL+"/market/json?poll=1&since=all", rawToken, "", nil)
	if code != 200 || strings.Count(body, `"event":"message"`) != 1 || strings.Contains(body, "105") || strings.Contains(body, "not answering") {
		t.Fatalf("ntfy should emit the initial alert only: %d %s", code, body)
	}

	if _, err := s.Act(ctx, tok, id, "dismiss", "test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Act(ctx, tok, id, "reopen", "test", nil); err != nil {
		t.Fatal(err)
	}
	watches, err := s.Watches(ctx, tok)
	if err != nil || len(watches) != 0 {
		t.Fatalf("clear followed by reopen must end the watch %s: %v %v", w.ID, watches, err)
	}
}

func TestWatchStandingHealthAndTimedEnd(t *testing.T) {
	s, _, rawToken := newTest(t)
	ctx := context.Background()
	tok := s.lookupToken(ctx, rawToken)
	events := watchEvents(s, t)
	var status, requests atomic.Int32
	status.Store(503)
	source := watchSource(t, s, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(int(status.Load()))
		fmt.Fprint(w, "plain text status page")
	})
	in := WatchInput{Topic: "infra", URL: source.URL, Rule: "status_not_200", Title: "Health",
		Message: "State: {value}.", End: "never", Interval: "1m"}
	if _, err := s.CreateWatch(ctx, tok, in); err != nil {
		t.Fatal(err)
	}
	nextWatchCheck(t, s)
	alert := events(EventCreated)
	if alert.Notification.Message != "State: HTTP 503." {
		t.Fatalf("status alert: %s", alert.Raw)
	}
	nextWatchCheck(t, s)
	down := events(EventUpdated)
	if !strings.Contains(down.Notification.Message, "Still down.") {
		t.Fatalf("still down: %s", down.Raw)
	}

	id := alert.Notification.ID
	if _, err := s.Act(ctx, tok, id, "resolve", "test", nil); err != nil {
		t.Fatal(err)
	}
	cleared := events(EventState)
	nextWatchCheck(t, s)
	if s.CurrentSeq() != cleared.Seq {
		t.Fatal("standing watch must not fire again while the same outage continues")
	}
	status.Store(200)
	nextWatchCheck(t, s)
	status.Store(500)
	nextWatchCheck(t, s)
	second := events(EventCreated)
	if second.Notification.ID == id {
		t.Fatal("new outage must have a new card")
	}
	status.Store(200)
	nextWatchCheck(t, s)
	up := events(EventUpdated)
	if up.Notification.ID != second.Notification.ID || !strings.Contains(up.Notification.Message, "Back up at ") {
		t.Fatalf("health recovery: %s", up.Raw)
	}
	nextWatchCheck(t, s)
	if again := events(EventUpdated); again.Notification.Message != up.Notification.Message {
		t.Fatalf("recovery time should remain stable: %s", again.Raw)
	}

	in.End, in.Duration = "duration", "1m"
	timed, err := s.CreateWatch(ctx, tok, in)
	if err != nil || timed.EndsAt == nil || timed.EndsAt.Sub(timed.NextAt) != time.Minute {
		t.Fatalf("timed watch: %+v %v", timed, err)
	}
	past := ms(now().Add(-time.Second))
	if _, err := s.db.Exec(`UPDATE watches SET ends_at = ?, next_at = ? WHERE id = ?`, past, past, timed.ID); err != nil {
		t.Fatal(err)
	}
	before := requests.Load()
	if err := s.pollWatches(ctx); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != before {
		t.Fatal("expired watch contacted the source")
	}
	active, err := s.Watches(ctx, tok)
	if err != nil || len(active) != 1 || active[0].End != "never" {
		t.Fatalf("only the standing watch should remain: %+v %v", active, err)
	}
}

func TestWatchAllowRedirectAndLimits(t *testing.T) {
	s, _, rawToken := newTest(t)
	ctx := context.Background()
	tok := s.lookupToken(ctx, rawToken)
	var received atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received.Add(1) }))
	defer private.Close()
	source := watchSource(t, s, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			fmt.Fprint(w, strings.Repeat(" ", fetchMax+1))
			return
		}
		http.Redirect(w, r, private.URL, http.StatusFound)
	})
	if _, err := s.CreateWatch(ctx, tok, priceWatch(private.URL)); err == nil {
		t.Fatal("private address should be refused unless explicitly allowed")
	}
	spec := priceWatch(source.URL)
	if v := s.sampleWatch(ctx, &spec); !strings.Contains(v.problem, "blocked") || received.Load() != 0 {
		t.Fatalf("redirect to private source should be blocked: %+v, %d requests", v, received.Load())
	}
	spec.URL += "/large"
	if v := s.sampleWatch(ctx, &spec); !strings.Contains(v.problem, "1 MiB") {
		t.Fatalf("large response should be refused: %+v", v)
	}

	for range watchLimit {
		if _, err := s.CreateWatch(ctx, tok, priceWatch(source.URL)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateWatch(ctx, tok, priceWatch(source.URL)); err == nil || !strings.Contains(err.Error(), "delete one") {
		t.Fatalf("watch cap: %v", err)
	}
	if err := s.DeleteToken(ctx, tok.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM watches`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("revocation must remove the watches: %d %v", count, err)
	}
}

func TestWatchNumericRulesAndPaths(t *testing.T) {
	value, ok := watchNumber([]byte(`{"quotes":[{"Global Quote":{"05. price":"42.25"}}]}`), "/quotes/0/Global Quote/05. price")
	if !ok || value != 42.25 {
		t.Fatalf("JSON Pointer with an array and a key containing a dot: %v %v", value, ok)
	}
	for _, body := range []string{`{"value":"NaN"}`, `{"value":"Inf"}`, `{"value":true}`, `{"value":10}{}`} {
		if _, ok := watchNumber([]byte(body), "value"); ok {
			t.Errorf("invalid numeric data accepted: %s", body)
		}
	}
	previous, limit := 100.0, 5.0
	for _, test := range []struct {
		rule string
		v    float64
		want bool
	}{
		{"below", 4, true},
		{"below", 5, false},
		{"changes_by_percent", 95, true},
		{"changes_by_percent", 105, true},
		{"changes_by_percent", 96, false},
	} {
		w := Watch{WatchInput: WatchInput{Rule: test.rule, Threshold: &limit}, previous: sql.NullFloat64{Float64: previous, Valid: true}}
		if got := w.crossed(test.v); got != test.want {
			t.Errorf("%s %g: got %v, want %v", test.rule, test.v, got, test.want)
		}
	}
}

func TestWatchDeletedDuringPollDoesNotFire(t *testing.T) {
	s, _, rawToken := newTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok := s.lookupToken(ctx, rawToken)
	entered, deleted := make(chan struct{}), make(chan struct{})
	source := watchSource(t, s, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-deleted:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	w, err := s.CreateWatch(ctx, tok, WatchInput{Topic: "infra", URL: source.URL, Rule: "status_not_200", Title: "Health", Message: "{value}"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.pollWatches(ctx) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("worker did not start the request")
	}
	err = s.DeleteWatch(ctx, tok, w.ID)
	close(deleted)
	if pollErr := <-done; err != nil || pollErr != nil || s.CurrentSeq() != 0 {
		t.Fatalf("deleted watch must not fire: delete %v, poll %v, seq %d", err, pollErr, s.CurrentSeq())
	}
}
