package server

import (
	"bytes"
	"context"
	"image"
	_ "image/gif" // register the first-frame decoder
	"image/jpeg"
	"image/png"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
)

const (
	cardImageMax       = 5 << 20 // response bytes, before decoding
	cardImagePixels    = 8 << 20 // decoded pixels, before resizing
	cardImageDimension = 8192
	cardImageEdge      = 1024
)

// Use a separate connection pool so opting into an address for card images
// cannot open it to previews, favicons or Web Push.
func newImageFetcher(extra []netip.AddrPort) *fetcher {
	f := newFetcher("")
	f.sem = make(chan struct{}, 2)
	if len(extra) != 0 {
		allowed := slices.Clone(extra)
		public := f.allow
		f.allow = func(ip netip.Addr, port string) bool {
			n, err := strconv.ParseUint(port, 10, 16)
			return public(ip, port) || err == nil && slices.Contains(allowed, netip.AddrPortFrom(ip.Unmap(), uint16(n)))
		}
	}
	return f
}

func cardImageURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	if checkImageURL("image", raw) == nil {
		u, _ := url.Parse(raw)
		if checkURL(u) == nil {
			return u, nil
		}
	}
	return nil, errf(400, "bad_request", "image must be an http(s) URL without credentials, at most 2048 bytes")
}

// A sender route can create multiple cards. Decode once, then give each
// successful target its own attachment so deleting one keeps the others.
type cardImageSource struct {
	url       *url.URL
	attempted bool
	data      []byte
	name      string
}

func (s *Server) stageCardImage(ctx context.Context, in *PublishInput) string {
	src := in.imageSource
	if src == nil || in.file != "" {
		return ""
	}
	if !src.attempted {
		src.attempted = true
		src.data, src.name = s.imageFetch.cardImage(ctx, src.url, min(cardImageMax, s.opt.AttachmentMax))
	}
	if len(src.data) == 0 {
		return ""
	}
	name := src.name
	if a := in.Attachment; a != nil && a.URL == in.Image {
		name = a.Name // ntfy's filename is the label for this attachment
	}
	id, a, err := s.storeAttachment(name, bytes.NewReader(src.data))
	if err != nil {
		return ""
	}
	in.file, in.Attachment = id, a
	return id
}

func (f *fetcher) cardImage(ctx context.Context, u *url.URL, maxBytes int64) ([]byte, string) {
	// Bound concurrent downloads and decodes. Busy image workers must never
	// hold up sending the text of a notification.
	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	default:
		return nil, ""
	}
	b, _, err := f.download(ctx, u, maxBytes)
	if err != nil {
		return nil, ""
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || max(cfg.Width, cfg.Height) > cardImageDimension ||
		cfg.Width > cardImagePixels/cfg.Height {
		return nil, ""
	}
	switch format {
	case "png", "jpeg", "gif":
	default:
		return nil, ""
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, ""
	}
	img = fitCardImage(img)

	// Re-encode pixels so the served file carries no source metadata or
	// trailing payload. GIFs show their first frame.
	var out bytes.Buffer
	name := "image.png"
	if format == "jpeg" {
		name = "image.jpg"
		err = jpeg.Encode(&out, img, nil)
	} else {
		err = png.Encode(&out, img)
	}
	if err != nil || int64(out.Len()) > maxBytes {
		return nil, ""
	}
	return out.Bytes(), name
}

func fitCardImage(src image.Image) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long := max(w, h)
	if long <= cardImageEdge {
		return src
	}
	dw, dh := max(1, w*cardImageEdge/long), max(1, h*cardImageEdge/long)
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			dst.Set(x, y, src.At(b.Min.X+(2*x+1)*w/(2*dw), b.Min.Y+(2*y+1)*h/(2*dh)))
		}
	}
	return dst
}
