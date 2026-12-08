package server

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strings"
	"testing"
)

type atomFeedXML struct {
	XMLName   xml.Name       `xml:"http://www.w3.org/2005/Atom feed"`
	ID        string         `xml:"id"`
	Title     string         `xml:"title"`
	Updated   string         `xml:"updated"`
	Generator string         `xml:"generator"`
	Author    string         `xml:"author>name"`
	Links     []atomLinkXML  `xml:"link"`
	Entries   []atomEntryXML `xml:"entry"`
}

type atomLinkXML struct {
	Href   string `xml:"href,attr"`
	Rel    string `xml:"rel,attr"`
	Type   string `xml:"type,attr"`
	Length string `xml:"length,attr"`
}

type atomEntryXML struct {
	ID         string            `xml:"id"`
	Title      string            `xml:"title"`
	Published  string            `xml:"published"`
	Updated    string            `xml:"updated"`
	Author     string            `xml:"author>name"`
	Links      []atomLinkXML     `xml:"link"`
	Categories []atomCategoryXML `xml:"category"`
	Content    atomContentXML    `xml:"content"`
}

type atomCategoryXML struct {
	Term string `xml:"term,attr"`
}

type atomContentXML struct {
	Type string `xml:"type,attr"`
	Body string `xml:",chardata"`
}

func parseAtom(t *testing.T, body string) atomFeedXML {
	t.Helper()
	var f atomFeedXML
	if err := xml.Unmarshal([]byte(body), &f); err != nil {
		t.Fatalf("invalid Atom XML: %v\n%s", err, body)
	}
	return f
}

func TestNtfyAtomFeed(t *testing.T) {
	s, ts, admin := newTest(t)
	ctx := context.Background()

	// Create a read-only token scoped to "alerts" and a publish-only token.
	_, readAlerts, err := s.CreateToken(ctx, "rss-alerts", ApproveDenied, []string{ScopeRead}, []string{"alerts"})
	if err != nil {
		t.Fatal(err)
	}
	_, pubOnly, err := s.CreateToken(ctx, "pub-only", ApproveDenied, []string{ScopePublish}, []string{"alerts"})
	if err != nil {
		t.Fatal(err)
	}

	// Empty topic feed returns valid Atom XML with no entries.
	code, body := raw(t, "GET", ts.URL+"/alerts/atom?token="+readAlerts, "", "", nil)
	if code != 200 {
		t.Fatalf("empty feed: %d %s", code, body)
	}
	empty := parseAtom(t, body)
	if len(empty.Entries) != 0 || empty.Title != "clrd: alerts" || empty.Updated == "" {
		t.Fatalf("unexpected empty feed: %+v", empty)
	}

	// Publish notifications: one with title, click, tags, XML special chars and a control char;
	// one without title (fallback from message); one delayed; one on another topic.
	if code, body := raw(t, "POST", ts.URL+"/alerts", admin, "Body with <script> & \"quotes\" and \x00null", map[string]string{
		"Title":  "Disk <91%> & full",
		"Tags":   "disk,warning",
		"Click":  "https://status.example.com/disk",
		"Attach": "https://files.example.com/report.txt",
	}); code != 200 {
		t.Fatalf("publish 1: %d %s", code, body)
	}
	if code, body := raw(t, "POST", ts.URL+"/alerts", admin, "First line title\nSecond line body", nil); code != 200 {
		t.Fatalf("publish 2: %d %s", code, body)
	}
	if code, body := raw(t, "POST", ts.URL+"/alerts", admin, "Future delayed alert", map[string]string{
		"Delay": "2h",
	}); code != 200 {
		t.Fatalf("publish delayed: %d %s", code, body)
	}
	if code, body := raw(t, "POST", ts.URL+"/deploys", admin, "Deployed v2", map[string]string{
		"Title": "Deploy done",
	}); code != 200 {
		t.Fatalf("publish deploys: %d %s", code, body)
	}

	// Fetch with ?token= and verify headers and content.
	req, _ := http.NewRequest("GET", ts.URL+"/alerts/atom?token="+readAlerts, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("feed status %d: %s", resp.StatusCode, b)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/atom+xml; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if rp := resp.Header.Get("Referrer-Policy"); rp != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q", rp)
	}
	xmlStr := string(b)
	if strings.Contains(xmlStr, readAlerts) {
		t.Fatal("feed XML leaked the token in the response")
	}

	feed := parseAtom(t, xmlStr)
	if feed.ID != ts.URL+"/alerts/atom" {
		t.Fatalf("feed id = %q, want %q", feed.ID, ts.URL+"/alerts/atom")
	}
	if feed.Author != "clrd" || feed.Generator != "clrd" {
		t.Fatalf("author=%q generator=%q", feed.Author, feed.Generator)
	}
	// Delayed notification is excluded by default; 2 alerts should appear newest first.
	if len(feed.Entries) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(feed.Entries), feed.Entries)
	}
	if feed.Entries[0].Title != "First line title" {
		t.Fatalf("entry 0 fallback title = %q", feed.Entries[0].Title)
	}
	e1 := feed.Entries[1]
	if !strings.Contains(e1.Title, "Disk <91%> & full") {
		t.Fatalf("entry 1 title = %q", e1.Title)
	}
	if e1.Content.Type != "text" || !strings.Contains(e1.Content.Body, "<script> & \"quotes\" and \ufffdnull") {
		t.Fatalf("entry 1 content = %+v", e1.Content)
	}
	if e1.Author != "alerts" || e1.Published == "" || e1.Updated == "" {
		t.Fatalf("entry 1 metadata = %+v", e1)
	}
	var gotClick, gotEnclosure bool
	for _, l := range e1.Links {
		if l.Rel == "alternate" && l.Href == "https://status.example.com/disk" {
			gotClick = true
		}
		if l.Rel == "enclosure" && l.Href == "https://files.example.com/report.txt" {
			gotEnclosure = true
		}
	}
	if !gotClick || !gotEnclosure {
		t.Fatalf("entry 1 links = %+v", e1.Links)
	}
	cats := map[string]bool{}
	for _, c := range e1.Categories {
		cats[c.Term] = true
	}
	if !cats["alerts"] || !cats["disk"] || !cats["warning"] {
		t.Fatalf("entry 1 categories = %+v", e1.Categories)
	}

	// ?scheduled=1 includes the delayed notification.
	if code, body := raw(t, "GET", ts.URL+"/alerts/atom?scheduled=1&token="+readAlerts, "", "", nil); code != 200 {
		t.Fatalf("scheduled=1: %d %s", code, body)
	} else if f := parseAtom(t, body); len(f.Entries) != 3 {
		t.Fatalf("scheduled=1 got %d entries, want 3", len(f.Entries))
	}

	// ?limit=1 returns only the newest entry; invalid limit returns 400.
	if code, body := raw(t, "GET", ts.URL+"/alerts/atom?limit=1&token="+readAlerts, "", "", nil); code != 200 {
		t.Fatalf("limit=1: %d %s", code, body)
	} else if f := parseAtom(t, body); len(f.Entries) != 1 || f.Entries[0].Title != "First line title" {
		t.Fatalf("limit=1 entries = %+v", f.Entries)
	}
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom?limit=0&token="+readAlerts, "", "", nil); code != 400 {
		t.Fatalf("limit=0: got %d, want 400", code)
	}
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom?state=bogus&token="+readAlerts, "", "", nil); code != 400 {
		t.Fatalf("state=bogus: got %d, want 400", code)
	}

	// Dismiss one notification: default state=all still includes it, state=active excludes it.
	firstID := strings.TrimPrefix(feed.Entries[0].ID, ts.URL+"/api/v1/notifications/")
	if code, body := raw(t, "POST", ts.URL+"/api/v1/notifications/"+firstID+"/dismiss", admin, "", nil); code != 200 {
		t.Fatalf("dismiss: %d %s", code, body)
	}
	if code, body := raw(t, "GET", ts.URL+"/alerts/atom?token="+readAlerts, "", "", nil); code != 200 {
		t.Fatalf("default after dismiss: %d", code)
	} else if f := parseAtom(t, body); len(f.Entries) != 2 {
		t.Fatalf("default after dismiss: got %d entries, want 2", len(f.Entries))
	}
	if code, body := raw(t, "GET", ts.URL+"/alerts/atom?state=active&token="+readAlerts, "", "", nil); code != 200 {
		t.Fatalf("state=active: %d", code)
	} else if f := parseAtom(t, body); len(f.Entries) != 1 {
		t.Fatalf("state=active: got %d entries, want 1", len(f.Entries))
	}

	// Auth checks: Bearer, Basic, ?auth=, wrong ?token=, publish-only, wrong topic, no creds.
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom", "", "", map[string]string{"Authorization": "Bearer " + readAlerts}); code != 200 {
		t.Fatalf("Bearer auth: %d", code)
	}
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom", readAlerts, "", nil); code != 200 {
		t.Fatalf("Basic auth: %d", code)
	}
	if code, body := raw(t, "GET", ts.URL+"/alerts/atom?auth="+basicAuthParam(readAlerts), "", "", nil); code != 200 {
		t.Fatalf("?auth= param: %d %s", code, body)
	} else if strings.Contains(body, basicAuthParam(readAlerts)) {
		t.Fatal("feed XML leaked ?auth= param")
	}
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom", "", "", nil); code != 401 {
		t.Fatalf("no creds: got %d, want 401", code)
	}
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom?token=clrd_invalidtoken000000000000000000", "", "", nil); code != 401 {
		t.Fatalf("bad ?token=: got %d, want 401", code)
	}
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom?token="+pubOnly, "", "", nil); code != 403 {
		t.Fatalf("publish-only token: got %d, want 403", code)
	}
	if code, _ := raw(t, "GET", ts.URL+"/deploys/atom?token="+readAlerts, "", "", nil); code != 403 {
		t.Fatalf("wrong topic: got %d, want 403", code)
	}

	// Multi-topic feed and deduplication.
	if code, body := raw(t, "GET", ts.URL+"/alerts,deploys,alerts/atom?token="+admin, "", "", nil); code != 200 {
		t.Fatalf("multi-topic: %d %s", code, body)
	} else {
		mf := parseAtom(t, body)
		if mf.Title != "clrd: alerts, deploys" || len(mf.Entries) != 3 {
			t.Fatalf("multi-topic feed: title=%q entries=%d", mf.Title, len(mf.Entries))
		}
	}

	// Cross-origin request is refused by ntfyCORS.
	if code, _ := raw(t, "GET", ts.URL+"/alerts/atom?token="+readAlerts, "", "", map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("cross-origin: got %d, want 403", code)
	}
}

func TestNtfyAtomAnonymousAndBadToken(t *testing.T) {
	s, ts, admin := newTest(t)

	// Enable anonymous read on "public".
	if code, body := raw(t, "PUT", ts.URL+"/api/v1/ntfy/anonymous", admin, `{"grants":[{"topic":"public","scopes":["read"]}]}`, nil); code != 200 {
		t.Fatalf("enable anonymous: %d %s", code, body)
	}
	if code, body := raw(t, "POST", ts.URL+"/public", admin, "Public update", map[string]string{"Title": "Status"}); code != 200 {
		t.Fatalf("publish public: %d %s", code, body)
	}

	// Anonymous request with no credentials succeeds on "public" and is 403 on "private".
	if code, body := raw(t, "GET", ts.URL+"/public/atom", "", "", nil); code != 200 {
		t.Fatalf("anon public: %d %s", code, body)
	} else if f := parseAtom(t, body); len(f.Entries) != 1 || f.Entries[0].Title != "Status" {
		t.Fatalf("anon public entries: %+v", f.Entries)
	}
	if code, _ := raw(t, "GET", ts.URL+"/private/atom", "", "", nil); code != 403 {
		t.Fatalf("anon private: got %d, want 403", code)
	}

	// A wrong ?token= must still be 401, never fall back to anonymous.
	if code, _ := raw(t, "GET", ts.URL+"/public/atom?token=clrd_notavalidtoken000000000000000", "", "", nil); code != 401 {
		t.Fatalf("bad ?token= with anon enabled: got %d, want 401", code)
	}
	_ = s
}
