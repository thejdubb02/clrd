package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Message formats (spec, Message formatting).
const (
	FormatMarkdown = "markdown"
	FormatText     = "text"
)

// publishFormat picks a notification's format: format if given, else
// ntfy's markdown flag, else Markdown.
func publishFormat(format string, markdown *bool) (string, error) {
	switch {
	case format == FormatMarkdown || format == FormatText:
		return format, nil
	case format != "":
		return "", errf(400, "bad_request", `format must be "markdown" or "text"`)
	case markdown != nil && !*markdown:
		return FormatText, nil
	}
	return FormatMarkdown, nil
}

// ntfyMarkdown reads X-Markdown: yes/true/1 or no/false/0; anything else
// (or nothing) leaves the default.
func ntfyMarkdown(v string) *bool {
	var b bool
	switch strings.ToLower(v) {
	case "yes", "true", "1":
		b = true
	case "no", "false", "0":
	default:
		return nil
	}
	return &b
}

// Settings contains server display options and the asking device's preferences.
type Settings struct {
	ownerDisplay
	RenderFormatting bool `json:"render_formatting"`
	Autolink         bool `json:"autolink"`
	Favicons         bool `json:"favicons"`
	LinkPreviews     bool `json:"link_previews"`
	// TopicPreviews overrides LinkPreviews for one topic.
	TopicPreviews map[string]bool `json:"topic_previews"`
	// TopicTitleOnly hides the message body in system notifications for a topic (#1053).
	TopicTitleOnly map[string]bool `json:"topic_title_only"`
	// SnoozeIntervals are the choices in a Snooze menu, as Go durations
	// ("30m", "4h"). SnoozeDefault is one of them: a plain tap uses it.
	SnoozeIntervals []string `json:"snooze_intervals"`
	SnoozeDefault   string   `json:"snooze_default"`
	// SwipeStart and SwipeEnd are the buttons a swipe toward the start or
	// end of the line reveals (#161), first nearest the screen edge.
	SwipeStart []string `json:"swipe_start"`
	SwipeEnd   []string `json:"swipe_end"`
	// KeepClearedDays is how long a dismissed or resolved notification is
	// kept, counted from when it was cleared; 0 keeps it forever. Stored
	// only once set; until then CLRD_RETENTION decides, and reads show
	// that in whole days (rounded up).
	KeepClearedDays *int `json:"keep_cleared_days"`
	// TopicKeepClearedDays overrides KeepClearedDays for one topic (#262).
	TopicKeepClearedDays map[string]int `json:"topic_keep_cleared_days"`
	// TopicStatusIcons maps topics to built-in monochrome Android status bar
	// icon names (#1056), filled on reads from the topics table.
	TopicStatusIcons map[string]string `json:"topic_status_icons"`
	// ColorRules color matching cards, first match wins (#165, colors.go).
	ColorRules []ColorRule `json:"color_rules"`
	// UnlinkIdleBrowsersDays unlinks a signed-in browser unseen this many
	// days (#765); 0 never does. Stored only once set; reads show the default.
	UnlinkIdleBrowsersDays *int `json:"unlink_idle_browsers_days"`
	// GitHubHooksPaused pauses every outgoing GitHub issue hook server-wide
	// without deleting them (#680). Off (false) by default.
	GitHubHooksPaused bool `json:"github_hooks_paused"`
	// Sound is the asking device's own sound (#282), filled on reads and
	// set with PUT /api/v1/devices/{id}.
	Sound string `json:"sound,omitempty"`
	// Subscriptions is the asking device's owner's topic set (#617, subs.go),
	// filled on reads only.
	Subscriptions *SubSettings `json:"subscriptions,omitempty"`
}

// maxKeepDays is the longest keep_cleared_days a number can ask for (100 years).
const maxKeepDays = 36500

// keepCleared is how long cleared notifications are kept (0 = forever).
func (s *Server) keepCleared(st Settings) time.Duration {
	if st.KeepClearedDays == nil {
		return s.opt.Retention
	}
	return days(*st.KeepClearedDays)
}

// shortestKeep is the shortest time any cleared notification is kept.
func (s *Server) shortestKeep(st Settings) time.Duration {
	shortest := s.opt.Retention
	if keep := s.keepCleared(st); keep > 0 && keep < shortest {
		shortest = keep
	}
	for _, k := range st.TopicKeepClearedDays {
		if d := days(k); d > 0 && d < shortest {
			shortest = d
		}
	}
	return shortest
}

func days(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }

// defaultUnlinkIdleDays is unlink_idle_browsers_days until an admin sets it.
const defaultUnlinkIdleDays = 30

func unlinkIdleDays(st Settings) int {
	if st.UnlinkIdleBrowsersDays == nil {
		return defaultUnlinkIdleDays
	}
	return *st.UnlinkIdleBrowsersDays
}

// prunable picks the cleared notifications prune deletes: final, and last
// changed before the cutoff. The Settings preview counts the same rows.
const prunable = clearedRows + ` AND updated_at < ?`

// WouldRemove counts the cleared notifications tok can read that a keep of
// n days would delete on the next prune run (0 days = forever, so none; -1 =
// the global keep, exactly, for a topic dropping its own value): in topic
// when given, else in the topics with no override of their own.
func (s *Server) WouldRemove(ctx context.Context, tok *Token, n int, topic string) (int, error) {
	if err := tok.need(ScopeRead, topic); err != nil {
		return 0, err
	}
	if n < -1 || n > maxKeepDays {
		return 0, errf(400, "bad_request", "keep_cleared_days must be 0 (forever) to %d", maxKeepDays)
	}
	st, err := s.loadSettings(ctx, s.db)
	if err != nil {
		return 0, err
	}
	keep := days(n)
	if n == -1 {
		keep = s.keepCleared(st)
	}
	if keep == 0 {
		return 0, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT topic, COUNT(*) FROM notifications WHERE `+prunable+` GROUP BY topic`,
		ms(time.Now().Add(-keep)))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	sum := 0
	for rows.Next() {
		var t string
		var k int
		if err := rows.Scan(&t, &k); err != nil {
			return 0, err
		}
		_, own := st.TopicKeepClearedDays[t]
		if tok.may(ScopeRead, t) && (t == topic || topic == "" && !own) {
			sum += k
		}
	}
	return sum, rows.Err()
}

// maxSnooze matches the web form's limit on a snooze duration.
const maxSnooze = 31 * 24 * time.Hour

// checkSnooze validates a snooze list and its default: 1 to 8 different
// durations, each from 1 minute to 31 days, and the default one of them.
func checkSnooze(list []string, def string) error {
	if len(list) < 1 || len(list) > 8 {
		return errf(400, "bad_request", "snooze_intervals needs 1 to 8 durations")
	}
	seen := map[time.Duration]bool{}
	for _, v := range list {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > maxSnooze {
			return errf(400, "bad_request", "snooze interval %q must be a duration like 30m or 4h, from 1m to 744h", v)
		}
		if seen[d] {
			return errf(400, "bad_request", "snooze interval %q is listed twice", v)
		}
		seen[d] = true
	}
	if !slices.Contains(list, def) {
		return errf(400, "bad_request", "snooze_default %q must be one of snooze_intervals", def)
	}
	return nil
}

// swipeActions are the buttons a swipe can reveal.
var swipeActions = []string{"clear", "snooze", "ack", "resolve"}

// swipeList reads one swipe key from a PUT body: an array of 0 to 3 names
// from swipeActions. Repeats across both sides are checked by checkSwipe.
func swipeList(key string, raw json.RawMessage) ([]string, error) {
	bad := errf(400, "bad_request", "%s must be a list of 0 to 3 of: %s", key, strings.Join(swipeActions, ", "))
	var list []string
	if string(raw) == "null" || json.Unmarshal(raw, &list) != nil || len(list) > 3 {
		return nil, bad
	}
	for _, v := range list {
		if !slices.Contains(swipeActions, v) {
			return nil, errf(400, "bad_request", "%s: unknown action %q, use one of: %s", key, v, strings.Join(swipeActions, ", "))
		}
	}
	return list, nil
}

// checkSwipe refuses a button listed twice across both sides.
func checkSwipe(start, end []string) error {
	seen := map[string]string{}
	for _, side := range []struct {
		key  string
		list []string
	}{{"swipe_start", start}, {"swipe_end", end}} {
		for _, v := range side.list {
			if k, ok := seen[v]; ok {
				return errf(400, "bad_request", "%s: %q is already in %s; each action may appear once across swipe_start and swipe_end", side.key, v, k)
			}
			seen[v] = side.key
		}
	}
	return nil
}

func defaultSettings() Settings {
	return Settings{RenderFormatting: true, Autolink: true, Favicons: true, TopicPreviews: map[string]bool{},
		TopicTitleOnly: map[string]bool{}, TopicKeepClearedDays: map[string]int{}, SnoozeIntervals: []string{"1h", "4h"}, SnoozeDefault: "1h",
		SwipeStart: []string{"clear", "snooze"}, SwipeEnd: []string{"ack"}, ColorRules: []ColorRule{}}
}

// SettingsPatch is a PUT body: only the fields given change. A topic
// mapped to null drops its override.
type SettingsPatch struct {
	Theme             *string          `json:"theme"`
	ThemeColors       *ThemeColors     `json:"theme_colors"`
	RenderFormatting  *bool            `json:"render_formatting"`
	Autolink          *bool            `json:"autolink"`
	Favicons          *bool            `json:"favicons"`
	LinkPreviews      *bool            `json:"link_previews"`
	TopicPreviews     map[string]*bool `json:"topic_previews"`
	TopicTitleOnly    map[string]*bool `json:"topic_title_only"`
	SnoozeIntervals   []string         `json:"snooze_intervals"`
	SnoozeDefault     *string          `json:"snooze_default"`
	SwipeStart        json.RawMessage  `json:"swipe_start"` // raw so null is refused, not read as "not given"
	SwipeEnd          json.RawMessage  `json:"swipe_end"`
	KeepClearedDays   *int             `json:"keep_cleared_days"`
	TopicKeep         map[string]*int  `json:"topic_keep_cleared_days"`
	ColorRules        json.RawMessage  `json:"color_rules"` // replaces the whole list; raw so null is refused
	Sound             *string          `json:"sound"`       // this device's own sound
	UnlinkIdle        *int             `json:"unlink_idle_browsers_days"`
	GitHubHooksPaused *bool            `json:"github_hooks_paused"`

	SingleKeyShortcuts *bool `json:"single_key_shortcuts"`
}

// Settings returns the display settings as tok may see them: a token
// limited to some topics only sees those topics' overrides.
func (s *Server) Settings(ctx context.Context, tok *Token) (Settings, error) {
	if err := tok.need(ScopeRead, ""); err != nil {
		return Settings{}, err
	}
	st, err := s.loadSettings(ctx, s.db)
	if err != nil {
		return st, err
	}
	for t := range st.TopicPreviews {
		if !tok.Allows(t) {
			delete(st.TopicPreviews, t)
		}
	}
	for t := range st.TopicTitleOnly {
		if !tok.Allows(t) {
			delete(st.TopicTitleOnly, t)
		}
	}
	for t := range st.TopicKeepClearedDays {
		if !tok.may(ScopeRead, t) {
			delete(st.TopicKeepClearedDays, t)
		}
	}
	rules := st.ColorRules[:0]
	for _, r := range st.ColorRules {
		if r.Topic == "" || tok.Allows(r.Topic) {
			rules = append(rules, r)
		}
	}
	clear(st.ColorRules[len(rules):])
	st.ColorRules = rules
	if st.KeepClearedDays == nil { // filled on reads only, so a save never pins CLRD_RETENTION
		d := int((s.opt.Retention + 24*time.Hour - 1) / (24 * time.Hour))
		st.KeepClearedDays = &d
	}
	if st.UnlinkIdleBrowsersDays == nil {
		d := defaultUnlinkIdleDays
		st.UnlinkIdleBrowsersDays = &d
	}
	sounds, err := s.deviceSounds(ctx, s.db)
	st.Sound = soundOf(sounds, tok.ID)
	if err == nil {
		st.TopicStatusIcons, err = s.topicStatusIcons(ctx, tok)
	}
	if err == nil {
		st.Subscriptions, err = s.subSettings(ctx, tok)
	}
	if err == nil {
		st.ownerDisplay, err = readOwnerDisplay(ctx, s.db, tok.ID)
		if st.SingleKeyShortcuts == nil {
			on := true
			st.SingleKeyShortcuts = &on
		}
	}
	if err == nil {
		err = settingJSON(ctx, s.db, "theme:d:"+tok.ID, &st.DeviceTheme)
	}
	if err == nil {
		err = settingJSON(ctx, s.db, "appearance:d:"+tok.ID, &st.Appearance)
	}
	return st, err
}

func (s *Server) loadSettings(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (Settings, error) {
	st := defaultSettings()
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'display'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return st, err
	}
	if st.TopicPreviews == nil {
		st.TopicPreviews = map[string]bool{}
	}
	if st.TopicTitleOnly == nil {
		st.TopicTitleOnly = map[string]bool{}
	}
	if st.TopicKeepClearedDays == nil {
		st.TopicKeepClearedDays = map[string]int{}
	}
	if st.ColorRules == nil {
		st.ColorRules = []ColorRule{}
	}
	return st, nil
}

// UpdateSettings applies p and tells every live stream. Read scope is
// enough (it is the user's own display). The four switches need a token
// with no topic list; a topic override needs the topic.
func (s *Server) UpdateSettings(ctx context.Context, tok *Token, p SettingsPatch) (Settings, error) {
	if err := tok.need(ScopeRead, ""); err != nil {
		return Settings{}, err
	}
	global := p.RenderFormatting != nil || p.Autolink != nil || p.Favicons != nil || p.LinkPreviews != nil ||
		p.SnoozeIntervals != nil || p.SnoozeDefault != nil || p.KeepClearedDays != nil || p.Sound != nil ||
		p.SwipeStart != nil || p.SwipeEnd != nil || p.ColorRules != nil || p.UnlinkIdle != nil || p.GitHubHooksPaused != nil
	if global && tok.limited() {
		return Settings{}, errf(403, "forbidden", "a token limited to some topics cannot change server-wide settings")
	}
	var swipeStart, swipeEnd []string
	for _, f := range []struct {
		key string
		raw json.RawMessage
		to  *[]string
	}{{"swipe_start", p.SwipeStart, &swipeStart}, {"swipe_end", p.SwipeEnd, &swipeEnd}} {
		if f.raw == nil {
			continue
		}
		list, err := swipeList(f.key, f.raw)
		if err != nil {
			return Settings{}, err
		}
		*f.to = list
	}
	// A keep deletes data, so it needs admin (on the topic, for an override).
	checkKeep := func(topic string, v *int) error {
		if err := tok.need(ScopeAdmin, topic); err != nil {
			return err
		}
		if v != nil && (*v < 0 || *v > maxKeepDays) {
			return errf(400, "bad_request", "keep_cleared_days must be 0 (forever) to %d", maxKeepDays)
		}
		return nil
	}
	if p.KeepClearedDays != nil {
		if err := checkKeep("", p.KeepClearedDays); err != nil {
			return Settings{}, err
		}
	}
	if p.UnlinkIdle != nil { // it signs out everyone's browsers, so a full admin's
		if err := tok.needFullAdmin(); err != nil {
			return Settings{}, err
		}
		if *p.UnlinkIdle < 0 || *p.UnlinkIdle > maxKeepDays {
			return Settings{}, errf(400, "bad_request", "unlink_idle_browsers_days must be 0 (never) to %d", maxKeepDays)
		}
	}
	if p.GitHubHooksPaused != nil { // pauses every GitHub hook server-wide, so a full admin's (#680)
		if err := tok.needFullAdmin(); err != nil {
			return Settings{}, err
		}
	}
	for t, v := range p.TopicKeep { // null drops the override
		if err := validTopic(t); err != nil {
			return Settings{}, err
		}
		if err := checkKeep(t, v); err != nil {
			return Settings{}, err
		}
	}
	for t := range p.TopicPreviews {
		if err := validTopic(t); err != nil {
			return Settings{}, err
		}
		if !tok.Allows(t) {
			return Settings{}, errf(403, "forbidden", "token may not use topic %q", t)
		}
	}
	for t := range p.TopicTitleOnly {
		if err := validTopic(t); err != nil {
			return Settings{}, err
		}
		if !tok.Allows(t) {
			return Settings{}, errf(403, "forbidden", "token may not use topic %q", t)
		}
	}
	var colorRules []ColorRule
	if p.ColorRules != nil {
		var err error
		if colorRules, err = colorRuleList(p.ColorRules); err != nil {
			return Settings{}, err
		}
	}
	if p.Sound != nil && !slices.Contains(soundNames, *p.Sound) { // checked now, set once the rest is saved
		return Settings{}, errf(400, "bad_request", "unknown sound %q, use one of: %s", *p.Sound, strings.Join(soundNames, ", "))
	}
	s.mu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return Settings{}, err
	}
	defer tx.Rollback()
	st, err := s.loadSettings(ctx, tx)
	wasGitHubPaused := st.GitHubHooksPaused
	if err == nil {
		for _, f := range []struct {
			from *bool
			to   *bool
		}{{p.RenderFormatting, &st.RenderFormatting}, {p.Autolink, &st.Autolink}, {p.Favicons, &st.Favicons}, {p.LinkPreviews, &st.LinkPreviews}} {
			if f.from != nil {
				*f.to = *f.from
			}
		}
		for t, v := range p.TopicPreviews {
			if v == nil {
				delete(st.TopicPreviews, t)
			} else {
				st.TopicPreviews[t] = *v
			}
		}
		for t, v := range p.TopicTitleOnly {
			if v == nil || !*v {
				delete(st.TopicTitleOnly, t)
			} else {
				st.TopicTitleOnly[t] = true
			}
		}
		if p.SnoozeIntervals != nil {
			st.SnoozeIntervals = p.SnoozeIntervals
			if p.SnoozeDefault == nil && len(st.SnoozeIntervals) > 0 && !slices.Contains(st.SnoozeIntervals, st.SnoozeDefault) {
				st.SnoozeDefault = st.SnoozeIntervals[0] // the old default left the list
			}
		}
		if p.SnoozeDefault != nil {
			st.SnoozeDefault = *p.SnoozeDefault
		}
		if p.SnoozeIntervals != nil || p.SnoozeDefault != nil {
			err = checkSnooze(st.SnoozeIntervals, st.SnoozeDefault)
		}
		if p.SwipeStart != nil {
			st.SwipeStart = swipeStart
		}
		if p.SwipeEnd != nil {
			st.SwipeEnd = swipeEnd
		}
		if err == nil && (p.SwipeStart != nil || p.SwipeEnd != nil) {
			err = checkSwipe(st.SwipeStart, st.SwipeEnd) // against the pair the PUT leaves
		}
		if p.KeepClearedDays != nil {
			st.KeepClearedDays = p.KeepClearedDays
		}
		if p.ColorRules != nil {
			st.ColorRules = colorRules
		}
		if p.UnlinkIdle != nil {
			st.UnlinkIdleBrowsersDays = p.UnlinkIdle
		}
		if p.GitHubHooksPaused != nil {
			st.GitHubHooksPaused = *p.GitHubHooksPaused
		}
		for t, v := range p.TopicKeep {
			if v == nil {
				delete(st.TopicKeepClearedDays, t)
			} else {
				st.TopicKeepClearedDays[t] = *v
			}
		}
	}
	if err == nil && (p.Theme != nil || p.ThemeColors != nil || p.SingleKeyShortcuts != nil) {
		err = saveOwnerDisplay(ctx, tx, tok, p)
	}
	if err == nil {
		raw, _ := json.Marshal(st)
		if _, err = tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('display', ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(raw)); err == nil {
			if err = githubPauseTransition(ctx, tx, wasGitHubPaused, st.GitHubHooksPaused); err == nil {
				if err = tx.Commit(); err == nil {
					// Fire under s.mu so any publish that acquires s.mu afterwards
					// sees settingsChanged already closed (#1053).
					s.settingsChanged.fire()
				}
			}
		}
	}
	s.mu.Unlock()
	if err == nil && p.Sound != nil {
		_, err = s.SetSound(ctx, tok, tok.ID, *p.Sound)
		if err == nil {
			s.settingsChanged.fire()
		}
	}
	if err != nil {
		return Settings{}, err
	}
	return s.Settings(ctx, tok)
}

// previewsOn reports whether link previews are on for topic ("" = no topic).
func (st Settings) previewsOn(topic string) bool {
	if v, ok := st.TopicPreviews[topic]; ok && topic != "" {
		return v
	}
	return st.LinkPreviews
}

// titleOnly reports whether system notifications for topic hide the body.
func (st Settings) titleOnly(topic string) bool {
	return topic != "" && st.TopicTitleOnly[topic]
}

// signal wakes every waiter once per fire: wait returns a channel that
// closes on the next fire.
type signal struct {
	mu sync.Mutex
	ch chan struct{}
}

func (g *signal) wait() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ch == nil {
		g.ch = make(chan struct{})
	}
	return g.ch
}

func (g *signal) fire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ch != nil {
		close(g.ch)
		g.ch = nil
	}
}

// settingsMsg is the stream message carrying tok's view of the settings.
func (s *Server) settingsMsg(ctx context.Context, tok *Token) ([]byte, error) {
	st, err := s.Settings(ctx, tok)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Type     string   `json:"type"`
		Settings Settings `json:"settings"`
	}{"settings", st})
}

func (s *Server) settingsRoutes() {
	s.api("GET /api/v1/settings", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		st, err := s.Settings(r.Context(), tok)
		if err != nil {
			return err
		}
		writeJSON(w, 200, st)
		return nil
	})
	s.api("PUT /api/v1/settings", func(w http.ResponseWriter, r *http.Request, tok *Token) error {
		var p SettingsPatch
		if err := decodeJSON(r, &p); err != nil {
			return err
		}
		st, err := s.UpdateSettings(r.Context(), tok, p)
		if err != nil {
			return err
		}
		writeJSON(w, 200, st)
		return nil
	})
}
