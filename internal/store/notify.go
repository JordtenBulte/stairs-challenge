package store

// Phase 4: the queue of personal Teams messages, and its settings.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SetNotify turns queueing messages on or off (off when no Teams webhook is configured).
func (s *Store) SetNotify(on bool) { s.notify = on }

func (s *Store) Notifying() bool { return s.notify }

// approvedFloors returns the approved floors of each active contestant, as seen by q
// (inside a transaction, that includes its own changes).
func approvedFloors(ctx context.Context, q pgx.Tx) (map[string]int, error) {
	rows, err := q.Query(ctx, `
		select c.id::text, coalesce(sum(cl.floors) filter (where cl.status = 'approved'), 0)::int
		from contestants c left join climbs cl on cl.contestant_id = c.id
		where c.active
		group by c.id`)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// queueOvertaken queues a message for everyone who was ahead of (or level with) a climber
// before a change and is behind after it. Contestants without floors aren't told: everyone
// passes them with their first climb.
func queueOvertaken(ctx context.Context, tx pgx.Tx, before, after map[string]int) error {
	for climber, now := range after {
		if now <= before[climber] {
			continue
		}
		for other, theirs := range after {
			if other == climber || theirs == 0 || before[climber] > before[other] || now <= theirs {
				continue
			}
			if err := queue(ctx, tx, "overtaken", other, "", climber); err != nil {
				return err
			}
		}
	}
	return nil
}

func queue(ctx context.Context, tx pgx.Tx, kind, contestantID, climbID, aboutID string) error {
	_, err := tx.Exec(ctx, `
		insert into notifications (kind, contestant_id, climb_id, about_id)
		values ($1, $2::uuid, nullif($3, '')::uuid, nullif($4, '')::uuid)`, kind, contestantID, climbID, aboutID)
	return err
}

// Notification is one queued message.
type Notification struct {
	ID           string
	Kind         string
	ContestantID string
	ClimbID      string
	AboutID      string
	CreatedAt    time.Time
	Attempts     int
}

// ClaimNotifications takes the waiting messages for sending. A claim expires after two
// minutes, so messages from a sender that crashed are picked up again.
func (s *Store) ClaimNotifications(ctx context.Context) ([]Notification, error) {
	rows, err := s.pool.Query(ctx, `
		update notifications set claimed_at = now(), attempts = attempts + 1
		where id in (
			select id from notifications
			where sent_at is null and dropped is null and attempts < $1 and contestant_id is not null
			  and (claimed_at is null or claimed_at < now() - interval '2 minutes')
			order by created_at
			limit 200
			for update skip locked)
		returning id::text, kind, contestant_id::text, coalesce(climb_id::text, ''),
		          coalesce(about_id::text, ''), created_at, attempts`, MaxAttempts)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Notification, error) {
		var n Notification
		err := r.Scan(&n.ID, &n.Kind, &n.ContestantID, &n.ClimbID, &n.AboutID, &n.CreatedAt, &n.Attempts)
		return n, err
	})
}

// MaxAttempts is how often a message is tried before it counts as failed.
const MaxAttempts = 3

func (s *Store) MarkSent(ctx context.Context, ids []string, recipient string) error {
	_, err := s.pool.Exec(ctx, `
		update notifications set sent_at = now(), recipient = $2, error = null, claimed_at = null
		where id = any($1::uuid[])`, ids, recipient)
	return err
}

func (s *Store) MarkDropped(ctx context.Context, ids []string, reason string) error {
	_, err := s.pool.Exec(ctx, `
		update notifications set dropped = $2, claimed_at = null where id = any($1::uuid[])`, ids, reason)
	return err
}

func (s *Store) MarkFailed(ctx context.Context, ids []string, msg string) error {
	_, err := s.pool.Exec(ctx, `
		update notifications set error = $2, claimed_at = null where id = any($1::uuid[])`, ids, msg)
	return err
}

// LogNotification records a message that was sent right away (review alerts, tests).
func (s *Store) LogNotification(ctx context.Context, kind, recipient string, sendErr error) error {
	var errText *string
	if sendErr != nil {
		e := sendErr.Error()
		errText = &e
	}
	_, err := s.pool.Exec(ctx, `
		insert into notifications (kind, recipient, attempts, sent_at, error)
		values ($1, $2, 1, case when $3::text is null then now() end, $3)`, kind, recipient, errText)
	return err
}

// OvertakenToldSince reports whether the contestant got a "passed you" message since t.
func (s *Store) OvertakenToldSince(ctx context.Context, contestantID string, t time.Time) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		select exists (select 1 from notifications
		               where contestant_id = $1 and kind = 'overtaken' and sent_at >= $2)`, contestantID, t).Scan(&ok)
	return ok, err
}

// NotifyPrefs are the messages a contestant wants. All is the main switch: when it's off,
// nothing is sent, and the others keep their values for when it's turned on again.
type NotifyPrefs struct {
	All       bool
	Approved  bool // ✅ a climb is approved
	Rejected  bool // a climb isn't approved, with the reason
	Overtaken bool // someone passed them on the leaderboard
}

// Wants reports whether a message of this kind may be sent.
func (p NotifyPrefs) Wants(kind string) bool {
	switch kind {
	case "approved":
		return p.All && p.Approved
	case "rejected":
		return p.All && p.Rejected
	case "overtaken":
		return p.All && p.Overtaken
	}
	return false
}

const notifyPrefsCols = `notify_enabled, notify_approved, notify_rejected, notify_overtaken`

// NotifyContact is what the sender needs to know about a recipient.
type NotifyContact struct {
	ID, Name, Email string
	Active          bool
	Prefs           NotifyPrefs
}

func (s *Store) NotifyContacts(ctx context.Context) (map[string]NotifyContact, error) {
	rows, err := s.pool.Query(ctx, `
		select id::text, display_name, coalesce(email, ''), active, `+notifyPrefsCols+` from contestants`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (NotifyContact, error) {
		var c NotifyContact
		err := r.Scan(&c.ID, &c.Name, &c.Email, &c.Active, &c.Prefs.All, &c.Prefs.Approved, &c.Prefs.Rejected, &c.Prefs.Overtaken)
		return c, err
	})
	out := map[string]NotifyContact{}
	for _, c := range list {
		out[c.ID] = c
	}
	return out, err
}

func (s *Store) NotifyPrefs(ctx context.Context, contestantID string) (NotifyPrefs, error) {
	var p NotifyPrefs
	err := s.pool.QueryRow(ctx, `select `+notifyPrefsCols+` from contestants where id = $1`, contestantID).
		Scan(&p.All, &p.Approved, &p.Rejected, &p.Overtaken)
	if errors.Is(err, pgx.ErrNoRows) || isCode(err, "22P02") {
		return p, UserError("Contestant not found.")
	}
	return p, err
}

// SetNotifyPrefs saves a contestant's message choices. With the main switch off, the
// per-type switches keep their saved values (the form may not even send them then).
func (s *Store) SetNotifyPrefs(ctx context.Context, contestantID string, p NotifyPrefs) error {
	_, err := s.pool.Exec(ctx, `
		update contestants set
			notify_enabled   = $2,
			notify_approved  = case when $2 then $3 else notify_approved end,
			notify_rejected  = case when $2 then $4 else notify_rejected end,
			notify_overtaken = case when $2 then $5 else notify_overtaken end
		where id = $1`, contestantID, p.All, p.Approved, p.Rejected, p.Overtaken)
	return err
}

// SentNotification is a line in the admin's message log.
type SentNotification struct {
	Kind      string
	Name      string // contestant, or "" for the admin
	About     string // overtaken: who passed
	Recipient string
	CreatedAt time.Time
	SentAt    *time.Time
	Dropped   string
	Error     string
	Attempts  int
}

func (n SentNotification) Waiting() bool {
	return n.SentAt == nil && n.Dropped == "" && n.Attempts < MaxAttempts
}

func (s *Store) RecentNotifications(ctx context.Context, limit int) ([]SentNotification, error) {
	rows, err := s.pool.Query(ctx, `
		select n.kind, coalesce(c.display_name, ''), coalesce(a.display_name, ''), coalesce(n.recipient, ''),
		       n.created_at, n.sent_at, coalesce(n.dropped, ''), coalesce(n.error, ''), n.attempts
		from notifications n
		left join contestants c on c.id = n.contestant_id
		left join contestants a on a.id = n.about_id
		order by coalesce(n.sent_at, n.created_at) desc
		limit $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (SentNotification, error) {
		var n SentNotification
		err := r.Scan(&n.Kind, &n.Name, &n.About, &n.Recipient, &n.CreatedAt, &n.SentAt, &n.Dropped, &n.Error, &n.Attempts)
		return n, err
	})
}

func (s *Store) WaitingNotifications(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
		select count(*) from notifications
		where sent_at is null and dropped is null and attempts < $1 and contestant_id is not null`, MaxAttempts).Scan(&n)
	return n, err
}

// CleanupNotifications forgets messages older than 60 days.
func (s *Store) CleanupNotifications(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `delete from notifications where created_at < now() - interval '60 days'`)
	return err
}

// ---------------------------------------------------------------- review alerts for the admin

// ReviewAlerts are the admin's settings for "new climbs to review" messages.
type ReviewAlerts struct {
	Email string
	Hours int // at most one alert per this many hours; 0 = for every climb; -1 = off
}

// ReviewAlertChoices are the intervals offered on the admin page.
var ReviewAlertChoices = []int{0, 1, 2, 4, 8, 24, -1}

const (
	settingAlertEmail = "review_alert_email"
	settingAlertHours = "review_alert_hours"
	settingAlertLast  = "review_alert_last"
)

func (s *Store) ReviewAlerts(ctx context.Context) (ReviewAlerts, time.Time, error) {
	ra := ReviewAlerts{Hours: 2}
	set, err := s.settings(ctx, settingAlertEmail, settingAlertHours, settingAlertLast)
	if err != nil {
		return ra, time.Time{}, err
	}
	ra.Email = set[settingAlertEmail]
	if h, err := strconv.Atoi(set[settingAlertHours]); err == nil {
		ra.Hours = h
	}
	last, _ := time.Parse(time.RFC3339Nano, set[settingAlertLast])
	return ra, last, nil
}

func (s *Store) SetReviewAlerts(ctx context.Context, ra ReviewAlerts) error {
	ra.Email = strings.ToLower(strings.TrimSpace(ra.Email))
	if ra.Email != "" && (!strings.Contains(ra.Email, "@") || strings.ContainsAny(ra.Email, " ,;")) {
		return UserError("Enter one work email address for the review alerts.")
	}
	valid := false
	for _, h := range ReviewAlertChoices {
		valid = valid || h == ra.Hours
	}
	if !valid {
		return UserError("Pick how often you'd like review alerts.")
	}
	_, err := s.pool.Exec(ctx, `
		insert into settings (key, value) values ($1, $2), ($3, $4)
		on conflict (key) do update set value = excluded.value`,
		settingAlertEmail, ra.Email, settingAlertHours, strconv.Itoa(ra.Hours))
	return err
}

// ClaimReviewAlert moves the "last alert" time from last to now, unless another sender
// already did: only one of two simultaneous senders sends the alert.
func (s *Store) ClaimReviewAlert(ctx context.Context, last, now time.Time) (bool, error) {
	old := ""
	if !last.IsZero() {
		old = last.Format(time.RFC3339Nano)
	}
	tag, err := s.pool.Exec(ctx, `
		insert into settings (key, value) values ($1, $3)
		on conflict (key) do update set value = excluded.value where settings.value = $2`,
		settingAlertLast, old, now.Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ReleaseReviewAlert puts the "last alert" time back after a failed send, so it's tried again.
func (s *Store) ReleaseReviewAlert(ctx context.Context, last, claimed time.Time) error {
	old := ""
	if !last.IsZero() {
		old = last.Format(time.RFC3339Nano)
	}
	_, err := s.pool.Exec(ctx, `update settings set value = $2 where key = $1 and value = $3`,
		settingAlertLast, old, claimed.Format(time.RFC3339Nano))
	return err
}

// NewPending lists the climbs contestants sent for review after t, still waiting.
type NewPending struct {
	Name   string
	Floors int
}

func (s *Store) PendingSince(ctx context.Context, t time.Time) ([]NewPending, error) {
	rows, err := s.pool.Query(ctx, `
		select c.display_name, cl.floors
		from climbs cl join contestants c on c.id = cl.contestant_id
		where cl.status = 'pending' and cl.source = 'self' and cl.created_at > $1
		order by cl.created_at`, t)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (NewPending, error) {
		var p NewPending
		err := r.Scan(&p.Name, &p.Floors)
		return p, err
	})
}

// Unclaim hands messages back to the queue untried, when the sender ran out of time.
func (s *Store) Unclaim(ctx context.Context, ids []string) error {
	_, err := s.pool.Exec(ctx, `
		update notifications set claimed_at = null, attempts = greatest(attempts - 1, 0)
		where id = any($1::uuid[])`, ids)
	return err
}
