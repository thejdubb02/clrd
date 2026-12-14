package server

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCardImageURLValidation(t *testing.T) {
	_, ts, admin := newTest(t)
	for _, invalid := range []string{"/poster.png", "data:image/png;base64,AAA", "https://user:password@example.com/cover", "https://example.com/" + strings.Repeat("a", 2048)} {
		code, body := call(t, ts, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "media", "image": invalid})
		message, _ := body["error"].(string)
		if code != http.StatusBadRequest || !strings.Contains(message, "image must be an http(s) URL") {
			t.Fatalf("invalid image URL: status %d, response %v", code, body)
		}
	}
}

func TestCardImageLifecycle(t *testing.T) {
	s, ts, admin := newTest(t)
	var source bytes.Buffer
	if err := png.Encode(&source, image.NewPaletted(image.Rect(0, 0, 1600, 800), color.Palette{color.White})); err != nil {
		t.Fatal(err)
	}
	origin, hits := counter(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("publish credentials reached the origin")
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(source.Bytes())
		w.Write([]byte("discard this trailer"))
	})
	allowCardImageOrigin(t, s, origin.URL)

	body := map[string]any{"topic": "media", "external_id": "film", "message": "Ready", "image": origin.URL + "/cover"}
	post := func() map[string]any {
		t.Helper()
		code, n := call(t, ts, "POST", "/api/v1/notifications", admin, body)
		if code != 200 || n["message"] != "Ready" {
			t.Fatalf("publish: %d %v", code, n)
		}
		return n
	}
	n := post()
	a := attachment(t, n)
	file := a["url"].(string)
	if !strings.HasPrefix(file, "/api/v1/files/") || a["type"] != "image/png" || n["image"] != nil || hits.Load() != 1 {
		t.Fatalf("card image: %v (origin hits %d)", n, hits.Load())
	}
	res, b := download(t, ts, file, admin)
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" ||
		!strings.HasPrefix(res.Header.Get("Content-Disposition"), "inline") || err != nil ||
		cfg.Width != 1024 || cfg.Height != 512 || bytes.Contains(b, []byte("discard this trailer")) {
		t.Fatalf("stored file: status %d, headers %v, dimensions %dx%d, error %v", res.StatusCode, res.Header, cfg.Width, cfg.Height, err)
	}
	other := mkToken(t, s, "unrelated reader", []string{ScopeRead}, []string{"elsewhere"})
	if res, _ := download(t, ts, file, other); res.StatusCode != 403 {
		t.Fatalf("read outside topic: %d", res.StatusCode)
	}
	if hits.Load() != 1 {
		t.Fatal("viewing a stored image contacted the origin")
	}
	replacement := post()
	newFile := attachment(t, replacement)["url"].(string)
	if replacement["id"] != n["id"] || newFile == file || hits.Load() != 2 || len(files(t, s)) != 1 {
		t.Fatalf("image replacement: %v, files %v", replacement, files(t, s))
	}
	if res, _ := download(t, ts, file, admin); res.StatusCode != 404 {
		t.Fatalf("replaced picture still available: %d", res.StatusCode)
	}
	id := n["id"].(string)
	if code, _ := call(t, ts, "POST", "/api/v1/notifications/"+id+"/dismiss", admin, nil); code != 200 {
		t.Fatalf("dismiss: %d", code)
	}
	if _, err := s.db.Exec("UPDATE notifications SET updated_at = 0 WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(s.opt.Attachments, filepath.Base(newFile)), old, old); err != nil {
		t.Fatal(err)
	}
	if err := s.prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if res, _ := download(t, ts, newFile, admin); res.StatusCode != 404 || len(files(t, s)) != 0 {
		t.Fatalf("image kept after retention: %d, files %v", res.StatusCode, files(t, s))
	}
}

// The tests exercise the same exact address and port opt-in as the CLI.
func allowCardImageOrigin(t *testing.T, s *Server, raw string) {
	t.Helper()
	ap := netip.MustParseAddrPort(mustURL(raw).Host)
	s.imageFetch = newImageFetcher([]netip.AddrPort{ap})
	t.Cleanup(s.imageFetch.client.CloseIdleConnections)
}

func TestCardImageBestEffort(t *testing.T) {
	s, ts, admin := newTest(t)
	var buf, wide bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&wide, image.NewRGBA(image.Rect(0, 0, cardImageDimension+1, 1))); err != nil {
		t.Fatal(err)
	}
	blocked, hits := counter(t, func(w http.ResponseWriter, _ *http.Request) { w.Write(buf.Bytes()) })
	origin, calls := counter(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		switch r.URL.Path {
		case "/redirect.png":
			http.Redirect(w, r, blocked.URL, http.StatusFound)
		case "/oversize.png":
			w.Write(make([]byte, cardImageMax+1))
		case "/wide.png":
			w.Write(wide.Bytes())
		case "/broken.png":
			w.Write(buf.Bytes()[:32])
		case "/svg.png":
			w.Write([]byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"))
		case "/timeout.png":
			<-r.Context().Done()
		case "/poster.png":
			w.Write(buf.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	noPicture := func(url string) {
		t.Helper()
		code, n := call(t, ts, "POST", "/api/v1/notifications", admin, map[string]any{
			"topic": "media", "message": "Keep the text", "image": url,
		})
		if code != 200 || n["attachment"] != nil || n["message"] != "Keep the text" || len(files(t, s)) != 0 {
			t.Fatalf("optional image %s: %d %v, files %v", url, code, n, files(t, s))
		}
	}
	noPicture(origin.URL + "/poster.png") // blocked by default
	if calls.Load() != 0 {
		t.Fatal("the default fetcher contacted a private origin")
	}
	allowCardImageOrigin(t, s, origin.URL)
	for _, p := range []string{"/missing.png", "/redirect.png", "/oversize.png", "/wide.png", "/broken.png", "/svg.png"} {
		noPicture(origin.URL + p)
	}
	if hits.Load() != 0 {
		t.Fatal("an allowed origin redirected to a blocked destination")
	}
	if _, _, err := s.fetch.get(t.Context(), mustURL(origin.URL+"/poster.png"), cardImageMax); err == nil {
		t.Fatal("card image opt-in leaked into previews and favicons")
	}
	// File quota includes pictures, with text-only fallback after a full store.
	s.opt.AttachmentTotal = 1
	noPicture(origin.URL + "/poster.png")
	s.opt.AttachmentTotal = cardImageMax
	// Disk errors have the same fallback.
	s.opt.Attachments += "/missing"
	code, out := call(t, ts, "POST", "/api/v1/notifications", admin, map[string]any{"topic": "media", "image": origin.URL + "/poster.png"})
	if code != 200 || out["attachment"] != nil {
		t.Fatalf("disk failure: %d %v", code, out)
	}
	s.opt.Attachments = strings.TrimSuffix(s.opt.Attachments, "/missing")
	s.imageFetch.client.Timeout = 50 * time.Millisecond
	noPicture(origin.URL + "/timeout.png")
}

func TestCardImageCompatibility(t *testing.T) {
	s, ts, admin := newTest(t)
	var jpg, animated bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 4, 2)), nil); err != nil {
		t.Fatal(err)
	}
	frame := image.NewPaletted(image.Rect(0, 0, 4, 2), color.Palette{color.Black, color.White})
	if err := gif.EncodeAll(&animated, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{1, 1}}); err != nil {
		t.Fatal(err)
	}
	origin, hits := counter(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cover":
			w.Write(jpg.Bytes())
		case "/movie":
			w.Write(animated.Bytes())
		default:
			http.NotFound(w, r)
		}
	})
	allowCardImageOrigin(t, s, origin.URL)
	code, out := raw(t, "POST", ts.URL+"/ntfy-media", admin, "An episode", map[string]string{
		"Attach": origin.URL + "/cover", "Filename": "Episode.jpg",
	})
	a := ntfyDecode(t, out).Attachment
	if code != 200 || a == nil || a.Name != "Episode.jpg" || a.Type != "image/jpeg" || !strings.Contains(a.URL, "/api/v1/files/") {
		t.Fatalf("ntfy Attach: %d %s", code, out)
	}
	code, out = raw(t, "POST", ts.URL+"/", admin, `{"topic":"ntfy-media","attach":"`+origin.URL+`/movie"}`, nil)
	a = ntfyDecode(t, out).Attachment
	if code != 200 || a == nil || a.Type != "image/png" || !strings.Contains(a.URL, "/api/v1/files/") {
		t.Fatalf("ntfy JSON attach: %d %s", code, out)
	}
	code, out = raw(t, "POST", ts.URL+"/ntfy-media", admin, "No picture", map[string]string{"Attach": origin.URL + "/missing.png"})
	a = ntfyDecode(t, out).Attachment
	if code != 200 || a == nil || a.URL != origin.URL+"/missing.png" || a.Type != "application/octet-stream" {
		t.Fatalf("ntfy fallback must stay a plain link: %d %s", code, out)
	}

	for _, tc := range []struct{ template, payload string }{
		{"arr", `{"series":{"title":"Show","images":[{"coverType":"banner","remoteUrl":"` + origin.URL + `/missing"},{"coverType":"poster","remoteUrl":"` + origin.URL + `/cover"}]}}`},
		{"arr", `{"movie":{"title":"Film","images":[{"coverType":"poster","url":"` + origin.URL + `/cover"}]}}`},
		{"jellyfin", `{"name":"Film","poster":"` + origin.URL + `/cover"}`},
	} {
		if code, out := raw(t, "POST", ts.URL+"/webhook-media?template="+tc.template, admin, tc.payload, nil); code != 200 {
			t.Fatalf("%s webhook: %d %s", tc.template, code, out)
		}
		a := attachment(t, latest(t, ts.URL, admin, "webhook-media"))
		if a["type"] != "image/jpeg" || !strings.HasPrefix(a["url"].(string), "/api/v1/files/") {
			t.Fatalf("%s image: %v", tc.template, a)
		}
	}
	if hits.Load() != 6 {
		t.Fatalf("origin got %d fetches, want 6", hits.Load())
	}
}

func TestCardImageFetchOnceWhenRouted(t *testing.T) {
	s, ts, admin := newTest(t)
	origin, hits := counter(t, func(w http.ResponseWriter, _ *http.Request) {
		png.Encode(w, image.NewRGBA(image.Rect(0, 0, 4, 2)))
	})
	allowCardImageOrigin(t, s, origin.URL)
	svc := mkToken(t, s, "media sender", []string{ScopePublish}, []string{"media"})
	id := s.lookupToken(t.Context(), svc).ID
	call(t, ts, "POST", "/api/v1/notifications", svc, PublishInput{Topic: "media"})
	if code, out := call(t, ts, "PUT", "/api/v1/senders/"+id, admin, map[string]any{
		"routes": map[string][]string{"media": {"shows", "films"}},
	}); code != 200 {
		t.Fatalf("route setup: %d %v", code, out)
	}
	staleAfter := "10m"
	image := PublishInput{
		Topic: "media", Image: origin.URL, ExternalID: "episode",
		LiveCardInput: LiveCardInput{StaleAfter: &staleAfter},
	}
	if code, out := call(t, ts, "POST", "/api/v1/notifications", svc, image); code != 200 {
		t.Fatalf("route publish: %d %v", code, out)
	}
	showCard, filmCard := latest(t, ts.URL, admin, "shows"), latest(t, ts.URL, admin, "films")
	if showCard["stale_after"] != staleAfter || filmCard["stale_after"] != staleAfter {
		t.Fatalf("route lost the freshness threshold: %v, %v", showCard, filmCard)
	}
	shows := attachment(t, showCard)["url"].(string)
	films := attachment(t, filmCard)["url"].(string)
	if hits.Load() != 1 || shows == films || len(files(t, s)) != 2 {
		t.Fatalf("route fetched %d times, files %s and %s", hits.Load(), shows, films)
	}
	call(t, ts, "POST", "/api/v1/notifications", admin, PublishInput{Topic: "shows", ExternalID: "episode"})
	if res, _ := download(t, ts, films, admin); res.StatusCode != 200 || len(files(t, s)) != 1 {
		t.Fatalf("replacing one route touched the other copy: %d, files %v", res.StatusCode, files(t, s))
	}
}

func TestCardImageExplicitOnly(t *testing.T) {
	s, ts, admin := newTest(t)
	origin, hits := counter(t, func(w http.ResponseWriter, _ *http.Request) {
		png.Encode(w, image.NewRGBA(image.Rect(0, 0, 4, 2)))
	})
	allowCardImageOrigin(t, s, origin.URL)
	cover := origin.URL + "/poster.png"
	for _, in := range []PublishInput{
		{Topic: "media", Icon: cover, Attachment: &Attachment{URL: cover}},
		{Topic: "media", Image: cover, Live: true},
	} {
		if code, out := call(t, ts, "POST", "/api/v1/notifications", admin, in); code != 200 {
			t.Fatalf("publish: %d %v", code, out)
		}
	}
	read := mkToken(t, s, "reader", []string{ScopeRead}, nil)
	if code, _ := call(t, ts, "POST", "/api/v1/notifications", read, PublishInput{Topic: "media", Image: cover}); code != 403 {
		t.Fatalf("publish without scope: %d", code)
	}
	preview := map[string]any{"payload": map[string]string{"poster": cover}, "template": Webhook{Title: "A poster", Image: `{{get . "poster"}}`}}
	code, out := call(t, ts, "POST", "/api/v1/topics/media/templates/custom/preview", admin, preview)
	if code != 200 || out["notifications"].([]any)[0].(map[string]any)["image"] != cover {
		t.Fatalf("template preview: %d %v", code, out)
	}
	if code, n := upload(t, ts, admin, map[string]any{"topic": "media", "image": cover}, "my.png", pngBytes, false); code != 200 ||
		attachment(t, n)["name"] != "my.png" {
		t.Fatalf("multipart takes precedence: %d %v", code, n)
	}
	if hits.Load() != 0 {
		t.Fatalf("unneeded fetches: %d", hits.Load())
	}
}

func TestCardImageAllowEnv(t *testing.T) {
	t.Setenv("CLRD_IMAGE_ALLOW", "127.0.0.1:8096, [fd00::1]:443")
	opts, err := ConfigFromEnv()
	if err != nil || len(opts.ImageAllow) != 2 {
		t.Fatalf("valid list: %v %v", opts.ImageAllow, err)
	}
	for _, v := range []string{"192.168.2.1", "host:443", "127.0.0.1:0", "[fe80::1%eth0]:80"} {
		t.Setenv("CLRD_IMAGE_ALLOW", v)
		if _, err := ConfigFromEnv(); err == nil || !strings.Contains(err.Error(), "must be an IP address and port") {
			t.Errorf("invalid image allow %q: %v", v, err)
		}
	}
}
