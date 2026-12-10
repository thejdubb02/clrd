package clrd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type hit struct{ method, uri, body, auth string }

func fake(t *testing.T) (*Client, *[]hit) {
	var hits []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hits = append(hits, hit{r.Method, r.URL.RequestURI(), string(b), r.Header.Get("Authorization")})
		switch {
		case strings.HasPrefix(r.URL.Path, "/missing"):
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"no open notification","code":"not_found"}`)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/notifications"):
			io.WriteString(w, `{"notifications":[{"id":"01J","state":"active"}]}`)
		default:
			io.WriteString(w, `{"id":"01J","state":"active"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL+"/", "clrd_test"), &hits
}

func TestSend(t *testing.T) {
	c, hits := fake(t)
	n, err := c.Send(context.Background(), Message{Topic: "infra", Message: "Disk 91%", Priority: 4, ID: "disk-build"})
	if err != nil || n.ID != "01J" {
		t.Fatal(n, err)
	}
	h := (*hits)[0]
	var body map[string]any
	json.Unmarshal([]byte(h.body), &body)
	if h.uri != "/api/v1/notifications" || body["external_id"] != "disk-build" || body["priority"] != 4.0 || h.auth != "Bearer clrd_test" {
		t.Fatalf("%+v", h)
	}
	if _, ok := body["title"]; ok {
		t.Fatal("empty title sent")
	}
}

func TestSendOptions(t *testing.T) {
	c, hits := fake(t)
	at := time.Date(2040, 2, 1, 10, 0, 0, 0, time.UTC)
	_, err := c.Send(context.Background(), Message{
		Topic: "builds", Message: "Done", ID: "build-42",
		Icon: "https://example.com/build.png", Attachment: &Attachment{URL: "https://example.com/report.pdf"},
		Actions: []Action{{Label: "Copy", Copy: "build-42"}}, Reopen: true,
		Color: "#225588", Format: "text", SnoozeUntil: &at, Expires: "1h", Repeat: "5m",
		RepeatTimes: 3, Devices: []string{"work"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err := json.Unmarshal([]byte((*hits)[0].body), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"topic":"builds","message":"Done","external_id":"build-42",
		"icon":"https://example.com/build.png","attachment":{"url":"https://example.com/report.pdf"},
		"actions":[{"label":"Copy","copy":"build-42"}],"reopen":true,"color":"#225588","format":"text",
		"snooze_until":"2040-02-01T10:00:00Z","expires":"1h","repeat":"5m","repeat_times":3,"devices":["work"]}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("send body: got %v, want %v", got, want)
	}
}

func TestPaths(t *testing.T) {
	c, hits := fake(t)
	ctx := context.Background()
	c.Resolve(ctx, "infra", "disk/build")
	c.ResolveID(ctx, "01J")
	c.Ack(ctx, "infra", "k")
	c.AckID(ctx, "01J")
	c.Dismiss(ctx, "01J")
	c.Snooze(ctx, "01J", "30m")
	c.Get(ctx, "01J")
	list, err := c.List(ctx, "infra", "")
	c.Mark(ctx, "01J", "actioned", "filed #5", "")
	c.Unmark(ctx, "01J")
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	want := []string{
		"POST /infra/disk%2Fbuild/resolve",
		"POST /api/v1/notifications/01J/resolve",
		"POST /infra/k/ack",
		"POST /api/v1/notifications/01J/ack",
		"POST /api/v1/notifications/01J/dismiss",
		"POST /api/v1/notifications/01J/snooze",
		"GET /api/v1/notifications/01J",
		"GET /api/v1/notifications?state=open&topic=infra",
		"POST /api/v1/notifications/01J/mark",
		"DELETE /api/v1/notifications/01J/mark",
	}
	for i, w := range want {
		if got := (*hits)[i].method + " " + (*hits)[i].uri; got != w {
			t.Errorf("%d: %s, want %s", i, got, w)
		}
	}
	if (*hits)[5].body != `{"for":"30m"}` {
		t.Errorf("snooze body %s", (*hits)[5].body)
	}
	if (*hits)[8].body != `{"link":"","mark":"actioned","note":"filed #5"}` {
		t.Errorf("mark body %s", (*hits)[8].body)
	}
}

func TestNoDefaultServer(t *testing.T) {
	t.Setenv("CLRD_URL", "")
	_, err := New("", "clrd_test").Resolve(context.Background(), "infra", "nope")
	if err == nil || !strings.Contains(err.Error(), "set CLRD_URL") {
		t.Fatal(err)
	}
}

func TestError(t *testing.T) {
	c, _ := fake(t)
	c.URL += "/missing"
	_, err := c.Resolve(context.Background(), "infra", "nope")
	var e *Error
	if !errors.As(err, &e) || e.Status != 404 || e.Code != "not_found" {
		t.Fatal(err)
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	var got []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL+"/api/v1/notifications", http.StatusFound))
	defer srv.Close()
	for _, c := range []*Client{New(srv.URL, "clrd_test"), {URL: srv.URL, Token: "clrd_test"}} {
		_, err := c.Send(context.Background(), Message{Topic: "infra", Message: "x"})
		var e *Error
		if !errors.As(err, &e) || e.Status != 302 || !strings.Contains(e.Message, other.URL) {
			t.Fatal(err)
		}
	}
	if len(got) != 0 {
		t.Fatalf("redirect followed, token sent on: %q", got)
	}
}

func TestReadmeLinksRepo(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "(https://github.com/thejdubb02/clrd)") {
		t.Fatal("sdk/go/README.md must link to https://github.com/thejdubb02/clrd")
	}
}

func TestErrorUsesHTTPStatus(t *testing.T) {
	for _, status := range []string{`200`, `"wrong type"`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"forbidden","code":"denied","status":`+status+`}`)
		}))
		_, err := New(srv.URL, "clrd_test").Get(context.Background(), "n1")
		srv.Close()
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Message != "forbidden" {
			t.Errorf("body status %s: got %v", status, err)
		}
	}
}
