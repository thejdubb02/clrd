package server

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	atomDefaultLimit = 50
	atomMaxLimit     = 500
	atomTitleMax     = 80
)

// feedAuth authenticates an Atom feed request: Authorization header or ?auth=
// via ntfyAuth, else a plain token in ?token= (for feed readers and dashboards
// that only take a URL), else anonymous when no credential was sent.
// A wrong ?token= returns nil (401), never anonymous.
func (s *Server) feedAuth(r *http.Request) *Token {
	if r.Header.Get("Authorization") == "" && r.URL.Query().Get("auth") == "" {
		if raw := r.URL.Query().Get("token"); raw != "" {
			return s.lookupToken(r.Context(), raw)
		}
	}
	return s.ntfyAuth(r)
}

// ntfyAtom serves GET /{topic}/atom as a read-only Atom 1.0 feed (RFC 4287).
func (s *Server) ntfyAtom(w http.ResponseWriter, r *http.Request) error {
	tok := s.feedAuth(r)
	topic := r.PathValue("topic")
	if err := validTopic(topic); err != nil {
		return err
	}
	if err := tok.need(ScopeRead, topic); err != nil {
		return err
	}

	limit := atomDefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return errf(400, "bad_request", "invalid limit %q", v)
		}
		limit = min(n, atomMaxLimit)
	}

	ns, err := queryNotifications(s.db,
		`SELECT `+notifCols+` FROM notifications
		 WHERE topic = ?
		   AND NOT (state = ? AND snooze_until IS NOT NULL AND snooze_until > ?)
		   AND `+notHidden+`
		 ORDER BY updated_at DESC, id DESC
		 LIMIT ?`,
		topic, Snoozed, ms(now()), tok.ID, limit)
	if err != nil {
		return err
	}
	forReader(tok, ns...)

	base := s.baseFor(r)
	feedURL := base + "/" + topic + "/atom"
	updated := time.Unix(0, 0).UTC()
	for _, n := range ns {
		if n.UpdatedAt.After(updated) {
			updated = n.UpdatedAt.UTC()
		}
	}

	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	buf.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">` + "\n")
	writeXMLElem(&buf, "  ", "id", feedURL)
	writeXMLElem(&buf, "  ", "title", "clrd: "+topic)
	writeXMLElem(&buf, "  ", "updated", updated.Format(time.RFC3339))
	buf.WriteString(`  <link href="`)
	writeXMLEscape(&buf, feedURL)
	buf.WriteString(`" rel="self" type="application/atom+xml"/>` + "\n")
	buf.WriteString(`  <link href="`)
	writeXMLEscape(&buf, base+"/app")
	buf.WriteString(`" rel="alternate" type="text/html"/>` + "\n")
	buf.WriteString("  <author><name>clrd</name></author>\n")
	buf.WriteString("  <generator>clrd</generator>\n")

	for _, n := range ns {
		title, msg := n.shown()
		entryTitle := atomEntryTitle(title, msg, n.Topic)
		buf.WriteString("  <entry>\n")
		writeXMLElem(&buf, "    ", "id", base+"/api/v1/notifications/"+n.ID)
		writeXMLElem(&buf, "    ", "title", entryTitle)
		writeXMLElem(&buf, "    ", "published", n.CreatedAt.UTC().Format(time.RFC3339))
		writeXMLElem(&buf, "    ", "updated", n.UpdatedAt.UTC().Format(time.RFC3339))
		buf.WriteString("    <author><name>")
		writeXMLEscape(&buf, n.Topic)
		buf.WriteString("</name></author>\n")
		if isHTTPURL(n.Click) {
			buf.WriteString(`    <link href="`)
			writeXMLEscape(&buf, n.Click)
			buf.WriteString(`" rel="alternate"/>` + "\n")
		}
		if a := n.Attachment; a != nil && a.URL != "" {
			u := a.URL
			if strings.HasPrefix(u, "/") {
				u = base + u
			}
			if isHTTPURL(u) {
				buf.WriteString(`    <link href="`)
				writeXMLEscape(&buf, u)
				buf.WriteString(`" rel="enclosure"`)
				if a.Type != "" {
					buf.WriteString(` type="`)
					writeXMLEscape(&buf, a.Type)
					buf.WriteByte('"')
				}
				if a.Size > 0 {
					buf.WriteString(` length="`)
					buf.WriteString(strconv.FormatInt(a.Size, 10))
					buf.WriteByte('"')
				}
				buf.WriteString("/>\n")
			}
		}
		writeXMLCategory(&buf, n.Topic)
		for _, tag := range n.Tags {
			if tag != "" && tag != n.Topic {
				writeXMLCategory(&buf, tag)
			}
		}
		buf.WriteString(`    <content type="text">`)
		writeXMLEscape(&buf, msg)
		buf.WriteString("</content>\n")
		buf.WriteString("  </entry>\n")
	}
	buf.WriteString("</feed>\n")

	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(200)
	_, _ = w.Write(buf.Bytes())
	return nil
}

func isHTTPURL(v string) bool {
	if v == "" || !utf8.ValidString(v) || checkImageURL("link", v) != nil {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c <= 0x20 || c == 0x7f {
			return false
		}
		switch c {
		case '<', '>', '"', '{', '}', '|', '\\', '^', '`':
			return false
		case '%':
			if i+2 >= len(v) || !isHex(v[i+1]) || !isHex(v[i+2]) {
				return false
			}
		}
	}
	return true
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func atomEntryTitle(title, msg, topic string) string {
	if s := strings.TrimSpace(title); s != "" {
		return s
	}
	for _, line := range strings.Split(msg, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			if utf8.RuneCountInString(s) > atomTitleMax {
				r := []rune(s)
				return string(r[:atomTitleMax-3]) + "..."
			}
			return s
		}
	}
	return topic
}

func writeXMLElem(buf *bytes.Buffer, indent, name, val string) {
	buf.WriteString(indent)
	buf.WriteByte('<')
	buf.WriteString(name)
	buf.WriteByte('>')
	writeXMLEscape(buf, val)
	buf.WriteString("</")
	buf.WriteString(name)
	buf.WriteString(">\n")
}

func writeXMLCategory(buf *bytes.Buffer, term string) {
	buf.WriteString(`    <category term="`)
	writeXMLEscape(buf, term)
	buf.WriteString(`"/>` + "\n")
}

// writeXMLEscape writes s escaped for XML 1.0 text and attribute values,
// replacing characters disallowed by XML 1.0 with U+FFFD.
func writeXMLEscape(buf *bytes.Buffer, s string) {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			buf.WriteRune(utf8.RuneError)
			i++
			continue
		}
		i += size
		switch r {
		case '&':
			buf.WriteString("&amp;")
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		case '"':
			buf.WriteString("&quot;")
		case '\'':
			buf.WriteString("&#39;")
		default:
			if isValidXMLChar(r) {
				buf.WriteRune(r)
			} else {
				buf.WriteRune(utf8.RuneError)
			}
		}
	}
}

func isValidXMLChar(r rune) bool {
	return r == 0x09 || r == 0x0A || r == 0x0D ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}
