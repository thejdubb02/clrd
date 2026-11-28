package server

import (
	"context"
	"testing"
)

func TestDeviceAppearance(t *testing.T) {
	s, ts, admin := newTest(t)
	owner := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	id, browser := browserIn(t, s, ts, owner, installA)
	other := mkToken(t, s, "other", []string{ScopeRead}, nil)
	target := "/api/v1/devices/" + id
	const settings = "/api/v1/settings"

	read := func(tok string, want any) {
		t.Helper()
		if code, st := call(t, ts, "GET", settings, tok, nil); code != 200 || st["appearance"] != want {
			t.Fatalf("appearance: got %d %v, want %v", code, st, want)
		}
	}
	read(browser.Value, nil)
	if code, out := call(t, ts, "PUT", target, other, map[string]any{"appearance": "dark"}); code != 404 {
		t.Fatalf("unrelated caller could change device: %d %v", code, out)
	}
	if code, out := call(t, ts, "PUT", target, owner, map[string]any{"appearance": "dark", "theme": "midnight"}); code != 200 || out["appearance"] != "dark" || out["theme"] != "midnight" {
		t.Fatalf("set device display: %d %v", code, out)
	}
	if code, out := call(t, ts, "PUT", target, owner, map[string]any{"appearance": "", "theme": ""}); code != 400 {
		t.Fatalf("accepted an invalid appearance: %d %v", code, out)
	}
	read(browser.Value, "dark")
	read(owner, nil)
	read(admin, nil)
	if code, out := call(t, ts, "PUT", "/api/v1/devices/this", browser.Value, map[string]any{"appearance": "system"}); code != 200 || out["appearance"] != "system" || out["theme"] != "midnight" {
		t.Fatalf("explicit System or theme lost: %d %v", code, out)
	}
	read(browser.Value, "system")
	if code, out := call(t, ts, "DELETE", target, owner, nil); code != 204 {
		t.Fatalf("unlink browser: %d %v", code, out)
	}
	var count int
	if err := s.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM settings WHERE key = ?", "appearance:d:"+id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("appearance after unlink: %d rows, %v", count, err)
	}
}

func TestDeviceAppearanceAfterSigningInAgain(t *testing.T) {
	s, ts, _ := newTest(t)
	owner := mkToken(t, s, "laptop", []string{ScopeRead}, nil)
	oldID, old := browserIn(t, s, ts, owner, installA)
	if code, out := call(t, ts, "PUT", "/api/v1/devices/this", old.Value, map[string]any{"appearance": "dark"}); code != 200 || out["appearance"] != "dark" {
		t.Fatalf("set appearance: %d %v", code, out)
	}
	code, device, current := signIn(t, ts, `{"token":"`+owner+`","install":"`+installA+`"}`, firefoxLinux, old)
	if code != 200 || current == nil || device["id"] == oldID {
		t.Fatalf("replace browser session: %d %v", code, device)
	}
	if code, out := call(t, ts, "GET", "/api/v1/settings", current.Value, nil); code != 200 || out["appearance"] != "dark" {
		t.Fatalf("replacement lost the appearance: %d %v", code, out)
	}
}
