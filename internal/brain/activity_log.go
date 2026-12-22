package brain

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	// DefaultActivityLogLimit is the default row cap for ListActivityLog.
	DefaultActivityLogLimit = 50
	// MaxActivityLogLimit is the upper row cap for ListActivityLog.
	MaxActivityLogLimit = 500
	// MaxActivityRefIDRunes is the upper rune cap for activity_log ref_id.
	MaxActivityRefIDRunes = 240
)

const activityLogAllowedTagsText = "session, proposal, dream, auto, release, bug, note"

var allowedActivityTags = map[string]bool{
	"session":  true,
	"proposal": true,
	"dream":    true,
	"auto":     true,
	"release":  true,
	"bug":      true,
	"note":     true,
}

// ActivityLogEntry is one reverse-chronological activity log row from brain.db.
type ActivityLogEntry struct {
	Date      string `json:"date"`
	Time      string `json:"time"`
	Tag       string `json:"tag"`
	Summary   string `json:"summary"`
	RefID     string `json:"ref_id"`
	CreatedAt string `json:"created_at"`
}

// ActivityLogQuery filters ListActivityLog results.
type ActivityLogQuery struct {
	Limit int
	Tag   string
	Since string
}

// AppendActivityLog resolves scope/repo_id via scopeForOptions, defaults empty
// Date/Time from local wall clock o.Now() (or time.Now()) and CreatedAt from
// UTC RFC3339, validates Date/Time/Tag/Summary/ID, redacts and elides UUIDs,
// caps Summary at trail.MaxLogEntryRunes, and INSERT OR IGNOREs keyed by
// (scope, ref_id).
func AppendActivityLog(o Options, entry trail.LogEntry) (bool, error) {
	scope, repoID, err := scopeForOptions(o)
	if err != nil {
		return false, err
	}
	norm, err := normalizeActivityEntry(o.now(), entry)
	if err != nil {
		return false, err
	}
	st, err := openStore(o.Home)
	if err != nil {
		return false, err
	}
	defer st.close()
	var inserted bool
	err = st.tx(func(c *sql.Conn) error {
		res, err := c.ExecContext(context.Background(),
			`INSERT OR IGNORE INTO activity_log(scope, repo_id, date, time, tag, summary, ref_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			scope, repoID, norm.Date, norm.Time, norm.Tag, norm.Summary, norm.RefID, norm.CreatedAt)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		inserted = n > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return inserted, nil
}

// ListActivityLog reads activity_log via openStoreReadOnly without creating or
// upgrading brain.db. Returns (nil, nil) if brain.db does not exist or ver < 7.
func ListActivityLog(o Options, q ActivityLogQuery) ([]ActivityLogEntry, error) {
	scope, _, err := scopeForOptions(o)
	if err != nil {
		return nil, err
	}
	tag, since, limit, err := validateActivityQuery(q)
	if err != nil {
		return nil, err
	}
	st, ver, err := openStoreReadOnly(o.Home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer st.close()
	if ver < 7 {
		return nil, nil
	}
	return queryActivityLog(st.db, scope, tag, since, limit)
}

func scopeForOptions(o Options) (scope, repoID string, err error) {
	if o.Global {
		return "", "", usage("activity log does not support --global")
	}
	dir := strings.TrimSpace(o.Repo)
	if dir == "" {
		dir = strings.TrimSpace(o.Dir)
	}
	if dir == "" {
		return "", "", refuse("brain: project directory is required")
	}
	if mainRoot, _, rerr := trail.Roots(dir); rerr == nil {
		return mainRoot, ResolveRepoID(mainRoot), nil
	} else if !errors.Is(rerr, trail.ErrNotCheckout) {
		return "", "", refuse("%v", rerr)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", "", refuse("%v", err)
	}
	clean := filepath.Clean(abs)
	return clean, ResolveRepoID(clean), nil
}

// NormalizeActivityRefID applies the activity_log ref_id pipeline: redaction,
// UUID elision, and control-character/whitespace sanitization.
func NormalizeActivityRefID(raw string) string {
	return activityLogSanitize(syncTodoElideUUIDs(redact.Redact(raw)))
}

func normalizeActivityEntry(now time.Time, entry trail.LogEntry) (ActivityLogEntry, error) {
	date := strings.TrimSpace(entry.Date)
	if date == "" {
		date = now.Format("2006-01-02")
	} else if err := validateActivityDate(date); err != nil {
		return ActivityLogEntry{}, err
	}
	tm := strings.TrimSpace(entry.Time)
	if tm == "" {
		tm = now.Format("15:04")
	} else if err := validateActivityTime(tm); err != nil {
		return ActivityLogEntry{}, err
	}
	tag, err := validateActivityTag(entry.Tag)
	if err != nil {
		return ActivityLogEntry{}, err
	}
	refID := NormalizeActivityRefID(entry.ID)
	if refID == "" {
		return ActivityLogEntry{}, usage("activity log entry requires non-empty id")
	}
	if utf8.RuneCountInString(refID) > MaxActivityRefIDRunes {
		return ActivityLogEntry{}, usage("activity log ref_id exceeds %d runes", MaxActivityRefIDRunes)
	}
	summary := capActivitySummary(
		activityLogSanitize(syncTodoElideUUIDs(redact.Redact(entry.Summary))),
		trail.MaxLogEntryRunes,
	)
	if summary == "" {
		return ActivityLogEntry{}, usage("activity log entry requires non-empty summary")
	}
	return ActivityLogEntry{
		Date:      date,
		Time:      tm,
		Tag:       tag,
		Summary:   summary,
		RefID:     refID,
		CreatedAt: now.UTC().Format(time.RFC3339),
	}, nil
}

func validateActivityQuery(q ActivityLogQuery) (tag, since string, limit int, err error) {
	if q.Tag != "" {
		tag, err = validateActivityTag(q.Tag)
		if err != nil {
			return "", "", 0, err
		}
	}
	if q.Since != "" {
		if err := validateActivityDate(q.Since); err != nil {
			return "", "", 0, err
		}
		since = q.Since
	}
	limit = q.Limit
	switch {
	case limit <= 0:
		limit = DefaultActivityLogLimit
	case limit > MaxActivityLogLimit:
		limit = MaxActivityLogLimit
	}
	return tag, since, limit, nil
}

func queryActivityLog(db *sql.DB, scope, tag, since string, limit int) ([]ActivityLogEntry, error) {
	where := []string{"scope = ?"}
	args := []any{scope}
	if tag != "" {
		where = append(where, "tag = ?")
		args = append(args, tag)
	}
	if since != "" {
		where = append(where, "date >= ?")
		args = append(args, since)
	}
	args = append(args, limit)
	q := `SELECT date, time, tag, summary, ref_id, created_at FROM activity_log WHERE ` +
		strings.Join(where, " AND ") +
		` ORDER BY date DESC, time DESC, lid DESC LIMIT ?`
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActivityLogEntry
	for rows.Next() {
		var e ActivityLogEntry
		if err := rows.Scan(&e.Date, &e.Time, &e.Tag, &e.Summary, &e.RefID, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func safeActivityErrVal(s string) string {
	return capActivitySummary(activityLogSanitize(syncTodoElideUUIDs(redact.Redact(s))), 64)
}

func validateActivityTag(raw string) (string, error) {
	cleaned := activityLogSanitize(syncTodoElideUUIDs(redact.Redact(raw)))
	if cleaned == "" || !allowedActivityTags[cleaned] || raw != cleaned {
		return "", usage("invalid activity log tag %q (allowed: %s)", safeActivityErrVal(raw), activityLogAllowedTagsText)
	}
	return cleaned, nil
}

func validateActivityDate(s string) error {
	if len(s) != 10 {
		return usage("invalid activity log date %q (want YYYY-MM-DD)", safeActivityErrVal(s))
	}
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return usage("invalid activity log date %q (want YYYY-MM-DD)", safeActivityErrVal(s))
	}
	return nil
}

func validateActivityTime(s string) error {
	if len(s) != 5 {
		return usage("invalid activity log time %q (want HH:MM)", safeActivityErrVal(s))
	}
	if _, err := time.Parse("15:04", s); err != nil {
		return usage("invalid activity log time %q (want HH:MM)", safeActivityErrVal(s))
	}
	return nil
}

func activityLogSanitize(s string) string {
	s = strings.ToValidUTF8(s, "\ufffd")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == '\t' || r == '\u2028' || r == '\u2029',
			unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func capActivitySummary(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if maxRunes > 3 {
		return strings.TrimRight(string(r[:maxRunes-3]), " ") + "..."
	}
	return string(r[:maxRunes])
}
