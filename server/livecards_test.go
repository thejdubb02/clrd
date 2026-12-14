package server

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLiveCardLifecycle(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := t.Context()
	const path = "/api/v1/notifications"
	post := func(body map[string]any) map[string]any {
		t.Helper()
		code, n := call(t, ts, "POST", path, admin, body)
		if code != 200 {
			t.Fatalf("publish: %d %v", code, n)
		}
		return n
	}
	checked := time.Now().Add(-20 * time.Minute).UTC().Truncate(time.Second)
	body := map[string]any{"topic": "infra", "external_id": "api", "message": "API is down", "checked_at": checked.Format(time.RFC3339),
		"stale_after": "10m", "keep_resolved": true, "pinned": true, "repeat": "5m"}
	first := post(body)
	id := first["id"].(string)
	if first["checked_at"] != body["checked_at"] || first["stale_at"] != checked.Add(10*time.Minute).Format(time.RFC3339) {
		t.Fatalf("first check: %v", first)
	}
	checked = checked.Add(time.Minute)
	body["checked_at"] = checked.Format(time.RFC3339)
	again := post(body)
	if again["id"] != id || again["checked_at"] != body["checked_at"] ||
		again["repeat"].(map[string]any)["next"] != first["repeat"].(map[string]any)["next"] {
		t.Fatalf("heartbeat changed more than the check time: %v", again)
	}
	var qseq int64
	var quiet bool
	if err := s.db.QueryRowContext(ctx, `SELECT n.qseq, COALESCE(json_extract(e.data, '$.check_only'), 0)
		FROM notifications n JOIN events e ON e.seq = n.seq WHERE n.id = ?`, id).Scan(&qseq, &quiet); err != nil || float64(qseq) != first["seq"] || !quiet {
		t.Fatalf("heartbeat should be quiet and leave reply buttons valid: qseq=%d, quiet=%v, err=%v", qseq, quiet, err)
	}
	if code, n := call(t, ts, "PATCH", path+"/"+id, admin, map[string]any{"checked_at": checked.Add(time.Minute).Format(time.RFC3339)}); code != 200 || n["message"] != body["message"] || n["stale_after"] != "10m" {
		t.Fatalf("patch heartbeat: %d %v", code, n)
	}
	post(map[string]any{"topic": "infra", "external_id": "other", "message": "Other is down"})
	recovered := post(map[string]any{"topic": "infra", "external_id": "api", "status": "resolved"})
	if recovered["state"] != "resolved" || recovered["recovered_at"] == nil || recovered["pinned"] == true || recovered["id"] != id {
		t.Fatalf("recovery: %v", recovered)
	}
	_, list := call(t, ts, "GET", path, admin, nil)
	if len(list["notifications"].([]any)) != 2 {
		t.Fatalf("recovery missing from open snapshot: %v", list)
	}
	_, counts := call(t, ts, "GET", "/api/v1/counts", admin, nil)
	if counts["inbox"] != 2.0 || counts["cleared"] != 0.0 || counts["resolved"] != 1.0 {
		t.Fatalf("recovery counts: %v", counts)
	}
	if code, _ := call(t, ts, "POST", path+"/"+id+"/ack", admin, nil); code != 409 {
		t.Fatalf("acknowledging a resolved card: %d", code)
	}
	if next := post(body); next["id"] == id {
		t.Fatalf("new incident reused a resolved row: %v", next)
	}
	if code, n := call(t, ts, "POST", path+"/clear", admin, map[string]any{"ids": []string{id}}); code != 200 || n["cleared"] != 1.0 {
		t.Fatalf("bulk clear recovered card: %d %v", code, n)
	}
	if code, n := call(t, ts, "GET", path+"/"+id, admin, nil); code != 200 || n["state"] != "dismissed" {
		t.Fatalf("read dismissed recovery: %d %v", code, n)
	}
	if code, n := call(t, ts, "POST", path+"/"+id+"/reopen", admin, nil); code != 200 ||
		n["state"] != "resolved" || n["recovered_at"] != recovered["recovered_at"] {
		t.Fatalf("undo restores note without reopening the incident: %d %v", code, n)
	}
}

func TestLiveCardTopicAndValidation(t *testing.T) {
	_, ts, admin := newTest(t)
	const path = "/api/v1/notifications"
	if code, n := call(t, ts, "PUT", "/api/v1/topics/infra", admin, map[string]any{"keep_resolved": true}); code != 200 || n["keep_resolved"] != true {
		t.Fatalf("set topic default: %d %v", code, n)
	}
	for _, tc := range []struct {
		name     string
		override any
		want     bool
	}{{"inherit", nil, true}, {"override", false, false}} {
		_, n := call(t, ts, "POST", path, admin, map[string]any{"topic": "infra", "external_id": tc.name, "message": "down", "keep_resolved": tc.override})
		_, got := call(t, ts, "POST", "/infra/"+tc.name+"/resolve", admin, nil)
		if got["id"] != n["id"] || (got["recovered_at"] != nil) != tc.want {
			t.Fatalf("resolve %s: %v", tc.name, got)
		}
	}
	for _, tc := range []struct {
		key   string
		value any
		want  string
	}{
		{"checked_at", "yesterday", "checked_at must be an RFC3339 timestamp"},
		{"stale_after", "10s", "stale_after must be at least 1m"},
		{"stale_after", "800h", "stale_after must be at most 720h"},
		{"stale_after", "later", "stale_after must be a duration"},
	} {
		code, n := call(t, ts, "POST", path, admin, map[string]any{"topic": "infra", tc.key: tc.value})
		if code != 400 || !strings.Contains(n["error"].(string), tc.want) {
			t.Fatalf("validation %s: %d %v", tc.key, code, n)
		}
	}
}

func TestLiveCardRecoveryRespectsLocalClearAndRetention(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := t.Context()
	phone := mkToken(t, s, "local-clear-phone", []string{ScopeRead}, nil)
	phoneID := s.lookupToken(ctx, phone).ID
	if code, n := call(t, ts, "PUT", "/api/v1/devices/"+phoneID+"/clears", phone, map[string]bool{"everywhere": false}); code != 200 {
		t.Fatalf("set local clear: %d %v", code, n)
	}
	const path = "/api/v1/notifications"
	_, first := call(t, ts, "POST", path, admin, map[string]any{
		"topic": "infra", "external_id": "api", "message": "down", "keep_resolved": true,
	})
	id := first["id"].(string)
	if code, n := call(t, ts, "POST", path+"/"+id+"/dismiss", phone, nil); code != 200 || n["state"] != "dismissed" {
		t.Fatalf("local clear: %d %v", code, n)
	}
	since := s.CurrentSeq()
	if code, n := call(t, ts, "POST", "/infra/api/resolve", admin, nil); code != 200 || n["recovered_at"] == nil {
		t.Fatalf("recover locally hidden incident: %d %v", code, n)
	}
	_, other := call(t, ts, "POST", path, admin, map[string]any{"topic": "infra", "message": "other"})
	res, lines := openStream(t, ts.URL+"/api/v1/events/sse?since="+strconv.FormatInt(since, 10), phone)
	defer res.Body.Close()
	if m := nextNotif(t, lines); m["seq"] != other["seq"] {
		t.Fatalf("replayed recovery to the phone that hid it: %v", m)
	}
	if code, n := call(t, ts, "GET", path+"/"+id, phone, nil); code != 200 || n["state"] != "dismissed" {
		t.Fatalf("recovery undid local clear: %d %v", code, n)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE notifications SET updated_at = ? WHERE id = ?", ms(now().Add(-1000*24*time.Hour)), id); err != nil {
		t.Fatal(err)
	}
	if err := s.prune(ctx); err != nil {
		t.Fatal(err)
	}
	if code, n := call(t, ts, "GET", path+"/"+id, admin, nil); code != 200 || n["recovered_at"] == nil {
		t.Fatalf("old recovery should wait for a clear: %d %v", code, n)
	}
}
