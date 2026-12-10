package server

import "testing"

func TestPinnedNotification(t *testing.T) {
	_, ts, admin := newTest(t)
	const publish = "/api/v1/notifications"
	post := func(t *testing.T, path string, body any, wantPin bool) map[string]any {
		t.Helper()
		code, n := call(t, ts, "POST", path, admin, body)
		if code < 200 || code >= 300 || (n["pinned"] == true) != wantPin {
			t.Fatalf("POST %s: status %d, want pinned=%v, got %v", path, code, wantPin, n)
		}
		return n
	}
	for _, final := range []string{"resolve", "dismiss"} {
		t.Run(final, func(t *testing.T) {
			n := post(t, publish, map[string]any{"topic": "on-call", "external_id": final, "pinned": true}, true)
			path := publish + "/" + n["id"].(string)
			post(t, path+"/ack", nil, true)
			post(t, publish, map[string]any{"topic": "on-call", "external_id": final, "message": "updated"}, true)
			if code, read := call(t, ts, "GET", path, admin, nil); code != 200 || read["pinned"] != true {
				t.Fatalf("GET %s: %d %v", path, code, read)
			}
			post(t, path+"/"+final, nil, false)
			post(t, path+"/reopen", nil, false)
		})
	}
	if code, _ := call(t, ts, "POST", publish, admin, map[string]any{"topic": "on-call", "live": true, "pinned": true}); code != 400 {
		t.Fatalf("pinned live publish: got %d, want 400", code)
	}
}

func TestPinnedRefusesTraySwipe(t *testing.T) {
	_, ts, admin := newTest(t)
	const publish = "/api/v1/notifications"
	_, n := call(t, ts, "POST", publish, admin, map[string]any{"topic": "on-call", "pinned": true})
	path := publish + "/" + n["id"].(string) + "/dismiss"
	if code, body := call(t, ts, "POST", path, admin, map[string]any{"via": "tray_swipe"}); code != 409 {
		t.Fatalf("tray swipe on a pin: got %d %v, want 409", code, body)
	}
	if code, body := call(t, ts, "POST", path, admin, map[string]any{"via": "api"}); code != 200 || body["state"] != "dismissed" {
		t.Fatalf("deliberate clear of a pin: %d %v", code, body)
	}
	_, plain := call(t, ts, "POST", publish, admin, map[string]any{"topic": "on-call"})
	if code, _ := call(t, ts, "POST", publish+"/"+plain["id"].(string)+"/dismiss", admin, map[string]any{"via": "tray_swipe"}); code != 200 {
		t.Fatalf("tray swipe on an unpinned row: got %d, want 200", code)
	}
}

func TestPinnedPublishOnlyResponse(t *testing.T) {
	s, ts, admin := newTest(t)
	const path = "/api/v1/notifications"
	code, n := call(t, ts, "POST", path, admin, map[string]any{"topic": "triage", "external_id": "shared", "pinned": true})
	if code != 200 || n["pinned"] != true {
		t.Fatalf("create pin: %d %v", code, n)
	}
	writer := mkToken(t, s, "writer", []string{ScopePublish}, []string{"triage"})
	code, updated := call(t, ts, "POST", path, writer, map[string]any{"topic": "triage", "external_id": "shared", "message": "update"})
	if code != 200 || updated["pinned"] != nil {
		t.Fatalf("publish-only update exposed an existing pin: %d %v", code, updated)
	}
	code, read := call(t, ts, "GET", path+"/"+n["id"].(string), admin, nil)
	if code != 200 || read["pinned"] != true {
		t.Fatalf("pin lost on update: %d %v", code, read)
	}
}
