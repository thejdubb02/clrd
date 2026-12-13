package server

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"time"
)

// LiveCardInput is shared by the native publish and progress-card edit paths.
type LiveCardInput struct {
	CheckedAt    *string `json:"checked_at,omitempty"`
	StaleAfter   *string `json:"stale_after,omitempty"`
	KeepResolved *bool   `json:"keep_resolved,omitempty"`
}

type liveCardUpdate struct {
	checkedAt    *time.Time
	staleAfter   *string
	keepResolved *bool
}

func (in LiveCardInput) parse() (liveCardUpdate, error) {
	out := liveCardUpdate{staleAfter: in.StaleAfter, keepResolved: in.KeepResolved}
	if in.CheckedAt != nil {
		t, err := time.Parse(time.RFC3339, *in.CheckedAt)
		if err != nil {
			return out, errf(400, "bad_request", "checked_at must be an RFC3339 timestamp, like 2026-12-13T14:32:00Z; got %q", *in.CheckedAt)
		}
		if t.After(time.Now()) {
			return out, errf(400, "bad_request", "checked_at must be at or before the server's current time; got %q", *in.CheckedAt)
		}
		t = t.UTC().Truncate(time.Millisecond)
		out.checkedAt = &t
	}
	if in.StaleAfter != nil && *in.StaleAfter != "" {
		d, err := time.ParseDuration(*in.StaleAfter)
		switch {
		case err != nil:
			return out, errf(400, "bad_request", "stale_after must be a duration like 10m, or an empty string to turn it off; got %q", *in.StaleAfter)
		case d < time.Minute:
			return out, errf(400, "bad_request", "stale_after must be at least 1m; got %q", *in.StaleAfter)
		case d > 720*time.Hour:
			return out, errf(400, "bad_request", "stale_after must be at most 720h; got %q", *in.StaleAfter)
		case d%time.Second != 0:
			return out, errf(400, "bad_request", "stale_after must be a whole number of seconds; got %q", *in.StaleAfter)
		}
	}
	return out, nil
}

func (u liveCardUpdate) apply(n *Notification, assumeChecked bool, t time.Time) {
	if u.staleAfter != nil {
		n.StaleAfter = *u.staleAfter
	}
	if u.keepResolved != nil {
		n.KeepResolved = u.keepResolved
	}
	checked := u.checkedAt
	if checked == nil && (assumeChecked || n.CheckedAt != nil || n.StaleAfter != "") {
		checked = &t
	}
	if checked != nil && (n.CheckedAt == nil || checked.After(*n.CheckedAt)) {
		n.CheckedAt = checked
	}
}

func (n *Notification) setStaleAt() {
	n.StaleAt = nil
	if n.CheckedAt != nil && n.StaleAfter != "" && !n.Final() {
		d, _ := time.ParseDuration(n.StaleAfter)
		at := n.CheckedAt.Add(d)
		n.StaleAt = &at
	}
}

// samePublish distinguishes a keyed heartbeat from an edit or reschedule.
// In particular a heartbeat leaves the current reply and repeat budget alone.
func samePublish(n *Notification, in PublishInput, format string, repeat *Repeat, t time.Time) bool {
	repeatsMatch := n.Repeat == nil && repeat == nil ||
		n.Repeat != nil && repeat != nil && n.Repeat.Every == repeat.Every && n.Repeat.Left+n.Repeat.Count == repeat.Left
	return n.Title == in.Title && n.Message == in.Message && n.Format == format &&
		n.Priority == in.Priority && slices.Equal(n.Tags, in.Tags) && n.Click == in.Click &&
		n.Icon == in.Icon && reflect.DeepEqual(n.Actions, in.Actions) && n.Color == in.Color &&
		reflect.DeepEqual(n.Attachment, in.Attachment) && n.file == in.file && slices.Equal(n.Devices, in.Devices) &&
		n.muted == in.muted && n.RequestedTopic == in.requested && (!in.Pinned || n.Pinned) &&
		repeatsMatch &&
		(in.SnoozeUntil == nil || !in.SnoozeUntil.After(t) ||
			(n.SnoozeUntil != nil && n.SnoozeUntil.Equal(in.SnoozeUntil.UTC().Truncate(time.Millisecond))))
}

func (s *Server) SetTopicKeepResolved(ctx context.Context, tok *Token, topic string, keep bool) error {
	if err := validTopic(topic); err != nil {
		return err
	}
	if err := tok.need(ScopePublish, topic); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO topics (topic, keep_resolved) VALUES (?, ?)
		ON CONFLICT(topic) DO UPDATE SET keep_resolved = excluded.keep_resolved`, topic, keep)
	return err
}

// recordRecovery runs inside the state change transaction. An explicit
// option on the resolve wins over the saved publish option and the topic.
func recordRecovery(ctx context.Context, tx *sql.Tx, n *Notification, u liveCardUpdate) error {
	keep := u.keepResolved
	if keep == nil {
		keep = n.KeepResolved
	}
	if keep == nil {
		var topicKeep bool
		if err := tx.QueryRowContext(ctx, `SELECT keep_resolved FROM topics WHERE topic = ?`, n.Topic).Scan(&topicKeep); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		keep = &topicKeep
	}
	t := now()
	// Resolve confirms the monitored state too, even when it clears the card.
	// The client may have sent a recovery time recorded before this request.
	if u.checkedAt != nil {
		t = *u.checkedAt
	}
	if *keep {
		n.RecoveredAt, n.CheckedAt = &t, &t
	} else if n.ExternalID != "" || n.CheckedAt != nil || u.checkedAt != nil {
		n.CheckedAt = &t
	}
	return nil
}
