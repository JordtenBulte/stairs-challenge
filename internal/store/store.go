// Package store holds all database access.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"stairs-challenge/internal/fun"
)

// ErrUser is wrapped around errors that are safe and useful to show to the admin.
var ErrUser = errors.New("")

// UserError builds an error whose message is safe to show to the admin.
func UserError(format string, args ...any) error {
	return fmt.Errorf("%w"+format, append([]any{ErrUser}, args...)...)
}

type Store struct {
	pool *pgxpool.Pool
	tz   string // IANA time zone for "same day" questions, e.g. Asia/Kuala_Lumpur

	notify bool // queue Teams messages (Phase 4)
}

// StreakClimbs is how many climbs in one day earn the 🔥.
const StreakClimbs = fun.OnFireClimbs

var tzName = regexp.MustCompile(`^[A-Za-z0-9_+\-/]+$`)

// SetTimeZone sets the zone that decides which climbs fall on the same day.
func (s *Store) SetTimeZone(name string) error {
	if !tzName.MatchString(name) {
		return fmt.Errorf("invalid time zone %q", name)
	}
	s.tz = name
	return nil
}

// localDate is SQL for the local calendar date of a timestamptz expression. The zone is
// checked by SetTimeZone, so it is safe to inline.
func (s *Store) localDate(expr string) string {
	return "((" + expr + ") at time zone '" + s.tz + "')::date"
}

// Pool exposes the connection pool, for Supabase Storage's file list.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Open connects to Postgres. It is tuned for Supabase's transaction pooler (port 6543),
// which does not support named prepared statements, and for short-lived serverless instances.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.MaxConns = 4
	cfg.MaxConnIdleTime = time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool, tz: "Asia/Kuala_Lumpur"}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.pool.QueryRow(ctx, "select 1").Scan(&one)
}

// ---------------------------------------------------------------- leaderboard

type Standing struct {
	Rank        int
	ID          string
	Name        string
	Department  string
	Floors      int
	Climbs      int
	LastClimbAt *time.Time
	Today       int // approved climbs today
}

func (st Standing) OnFire() bool { return st.Today >= StreakClimbs }

// Leaderboard returns active contestants, best first, over all time. Equal scores share a rank.
func (s *Store) Leaderboard(ctx context.Context) ([]Standing, error) {
	return s.LeaderboardBetween(ctx, nil, nil)
}

// LeaderboardBetween counts only approved climbs from from (inclusive) to to (exclusive);
// nil means no limit. Every active contestant is listed, also with 0 floors.
func (s *Store) LeaderboardBetween(ctx context.Context, from, to *time.Time) ([]Standing, error) {
	rows, err := s.pool.Query(ctx, `
		select c.id::text, c.display_name, coalesce(c.department, ''),
		       coalesce(sum(cl.floors), 0)::int, count(cl.id)::int, max(cl.climbed_at),
		       count(cl.id) filter (where `+s.localDate("cl.climbed_at")+` = `+s.localDate("now()")+`)::int
		from contestants c
		left join climbs cl on cl.contestant_id = c.id and cl.status = 'approved'
		     and ($1::timestamptz is null or cl.climbed_at >= $1)
		     and ($2::timestamptz is null or cl.climbed_at < $2)
		where c.active
		group by c.id
		order by 4 desc, 5 asc, c.display_name`, from, to)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Standing, error) {
		var st Standing
		err := r.Scan(&st.ID, &st.Name, &st.Department, &st.Floors, &st.Climbs, &st.LastClimbAt, &st.Today)
		return st, err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		if i > 0 && out[i].Floors == out[i-1].Floors {
			out[i].Rank = out[i-1].Rank
		} else {
			out[i].Rank = i + 1
		}
	}
	return out, nil
}

// ClimbDays returns, per contestant, the days with approved climbs, for badges and streaks.
func (s *Store) ClimbDays(ctx context.Context) (map[string][]fun.Day, error) {
	rows, err := s.pool.Query(ctx, `
		select contestant_id::text, `+s.localDate("climbed_at")+`, count(*)::int, sum(floors)::int
		from climbs where status = 'approved'
		group by 1, 2
		order by 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]fun.Day{}
	for rows.Next() {
		var id string
		var d fun.Day
		if err := rows.Scan(&id, &d.Date, &d.Climbs, &d.Floors); err != nil {
			return nil, err
		}
		out[id] = append(out[id], d)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- contestants

type Contestant struct {
	ID         string
	Name       string
	Email      string
	Department string
	Active     bool
	Floors     int
	Climbs     int
	CreatedAt  time.Time
	LinkAt     *time.Time // when the current personal login link was made
}

func (s *Store) Contestants(ctx context.Context) ([]Contestant, error) {
	rows, err := s.pool.Query(ctx, `
		select c.id::text, c.display_name, coalesce(c.email, ''), coalesce(c.department, ''), c.active,
		       coalesce(sum(cl.floors) filter (where cl.status = 'approved'), 0)::int,
		       count(cl.id) filter (where cl.status = 'approved')::int,
		       c.created_at, c.login_link_created_at
		from contestants c
		left join climbs cl on cl.contestant_id = c.id
		group by c.id
		order by c.active desc, lower(c.display_name)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Contestant, error) {
		var c Contestant
		err := r.Scan(&c.ID, &c.Name, &c.Email, &c.Department, &c.Active, &c.Floors, &c.Climbs, &c.CreatedAt, &c.LinkAt)
		return c, err
	})
}

func (s *Store) AddContestant(ctx context.Context, name, email, department string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return UserError("Name is required.")
	}
	_, err := s.pool.Exec(ctx, `
		insert into contestants (display_name, email, department)
		values ($1, nullif(lower($2), ''), nullif($3, ''))`,
		name, strings.TrimSpace(email), strings.TrimSpace(department))
	if isCode(err, "23505") {
		return UserError("A contestant with email %q already exists.", email)
	}
	return err
}

// Contestant returns one contestant by id.
func (s *Store) Contestant(ctx context.Context, id string) (Contestant, error) {
	var c Contestant
	err := s.pool.QueryRow(ctx, `
		select id::text, display_name, coalesce(email, ''), coalesce(department, ''), active, created_at
		from contestants where id = $1`, id).
		Scan(&c.ID, &c.Name, &c.Email, &c.Department, &c.Active, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) || isCode(err, "22P02") {
		return c, UserError("Contestant not found.")
	}
	return c, err
}

// UpdateContestant changes a contestant's name, email and team. Their climbs stay with them.
func (s *Store) UpdateContestant(ctx context.Context, id, name, email, department string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return UserError("Name is required.")
	}
	email = strings.TrimSpace(email)
	tag, err := s.pool.Exec(ctx, `
		update contestants
		set display_name = $2, email = nullif(lower($3), ''), department = nullif($4, '')
		where id = $1`,
		id, name, email, strings.TrimSpace(department))
	switch {
	case isCode(err, "23505"):
		return UserError("Another contestant already uses email %q.", email)
	case isCode(err, "22P02"), err == nil && tag.RowsAffected() == 0:
		return UserError("Contestant not found.")
	}
	return err
}

func (s *Store) SetContestantActive(ctx context.Context, id string, active bool) error {
	tag, err := s.pool.Exec(ctx, `update contestants set active = $2 where id = $1`, id, active)
	if err == nil && tag.RowsAffected() == 0 {
		return UserError("Contestant not found.")
	}
	return err
}

// ---------------------------------------------------------------- floors

type Floor struct {
	Flight int
	Label  string
}

func (s *Store) Floors(ctx context.Context) ([]Floor, error) {
	rows, err := s.pool.Query(ctx, `select flight, label from floors order by flight`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Floor, error) {
		var f Floor
		err := r.Scan(&f.Flight, &f.Label)
		return f, err
	})
}

// SetFloorLabels replaces the floor list: labels[0] is the ground floor (flight 0),
// labels[n] is the label of the floor reached after n flights of stairs.
func (s *Store) SetFloorLabels(ctx context.Context, labels []string) error {
	if len(labels) < 2 {
		return UserError("Enter at least two floors (ground floor and one more).")
	}
	seen := map[string]bool{}
	for _, l := range labels {
		key := strings.ToLower(l)
		if seen[key] {
			return UserError("Floor %q appears twice.", l)
		}
		seen[key] = true
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Climbs store flights, not labels. Adding floors below or in between (e.g. basements, which
	// move G from flight 0 to flight 3) would silently relabel every logged climb, so move each
	// climb along with its floor's label. Floors whose label disappeared keep their flight number.
	old, err := s.Floors(ctx)
	if err != nil {
		return err
	}
	newFlight := map[string]int{}
	for i, l := range labels {
		newFlight[strings.ToLower(l)] = i
	}
	var moveFrom, moveTo []int32
	for _, f := range old {
		if nf, ok := newFlight[strings.ToLower(f.Label)]; ok && nf != f.Flight {
			moveFrom = append(moveFrom, int32(f.Flight))
			moveTo = append(moveTo, int32(nf))
		}
	}

	for i, l := range labels {
		if _, err := tx.Exec(ctx, `
			insert into floors (flight, label) values ($1, $2)
			on conflict (flight) do update set label = excluded.label`, i, l); err != nil {
			return err
		}
	}
	if len(moveFrom) > 0 {
		// One statement, so the from < to check only sees each climb's final floors.
		_, err := tx.Exec(ctx, `
			with m as (select * from unnest($1::int[], $2::int[]) as m(old, new))
			update climbs cl set
				from_flight = coalesce((select new from m where old = cl.from_flight), cl.from_flight),
				to_flight   = coalesce((select new from m where old = cl.to_flight), cl.to_flight)
			where cl.from_flight = any($1::int[]) or cl.to_flight = any($1::int[])`, moveFrom, moveTo)
		if isCode(err, "23514") {
			return UserError("With this order some logged climbs would go down. Check the order of the floors.")
		}
		if err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `delete from floors where flight >= $1`, len(labels)); err != nil {
		if isCode(err, "23503") {
			return UserError("Some climbs use floors above %q. Delete those climbs first, or keep the floors.", labels[len(labels)-1])
		}
		return err
	}
	return tx.Commit(ctx)
}

// DefaultFloors are the floors preselected when logging a climb.
type DefaultFloors struct {
	From, To int // flights
}

const (
	settingDefaultFrom = "default_from_floor"
	settingDefaultTo   = "default_to_floor"
)

// DefaultFloors returns the preselected start and end floor for new climbs. They are stored as
// labels, so they stay put when floors are added. Without a setting: G (else the lowest) → top.
func (s *Store) DefaultFloors(ctx context.Context, floors []Floor) (DefaultFloors, error) {
	lowest, top := floors[0].Flight, floors[len(floors)-1].Flight
	d := DefaultFloors{From: lowest, To: top}
	set, err := s.settings(ctx, settingDefaultFrom, settingDefaultTo)
	if err != nil {
		return d, err
	}
	fromLabel := set[settingDefaultFrom]
	if fromLabel == "" {
		fromLabel = "G"
	}
	for _, f := range floors {
		if strings.EqualFold(f.Label, fromLabel) {
			d.From = f.Flight
		}
		if strings.EqualFold(f.Label, set[settingDefaultTo]) {
			d.To = f.Flight
		}
	}
	if d.From >= d.To { // odd settings: fall back to something that can be submitted
		d = DefaultFloors{From: lowest, To: top}
	}
	return d, nil
}

// SetDefaultFloors stores the preselected start and end floor, given as flights, by label.
func (s *Store) SetDefaultFloors(ctx context.Context, from, to int) error {
	if from >= to {
		return UserError("The default end floor must be above the default start floor.")
	}
	tag, err := s.pool.Exec(ctx, `
		insert into settings (key, value)
		select v.key, f.label
		from (values ($1::text, $3::int), ($2::text, $4::int)) as v(key, flight)
		join floors f on f.flight = v.flight
		on conflict (key) do update set value = excluded.value`,
		settingDefaultFrom, settingDefaultTo, from, to)
	if err == nil && tag.RowsAffected() != 2 {
		return UserError("Unknown floor.")
	}
	return err
}

const (
	settingSteps  = "steps_per_flight"
	settingStepCm = "step_height_cm"
)

// Height returns the stairwell's steps per flight and step height, or the defaults.
func (s *Store) Height(ctx context.Context) (fun.Height, error) {
	h := fun.DefaultHeight
	set, err := s.settings(ctx, settingSteps, settingStepCm)
	if err != nil {
		return h, err
	}
	if n, err := strconv.Atoi(set[settingSteps]); err == nil && n > 0 {
		h.Steps = n
	}
	if cm, err := strconv.ParseFloat(set[settingStepCm], 64); err == nil && cm > 0 {
		h.StepCm = cm
	}
	return h, nil
}

func (s *Store) SetHeight(ctx context.Context, h fun.Height) error {
	if h.Steps < 1 || h.Steps > 60 {
		return UserError("Steps per flight should be between 1 and 60.")
	}
	if h.StepCm < 10 || h.StepCm > 25 {
		return UserError("A step is usually 15–20 cm high. Enter a height between 10 and 25 cm.")
	}
	_, err := s.pool.Exec(ctx, `
		insert into settings (key, value) values ($1, $2), ($3, $4)
		on conflict (key) do update set value = excluded.value`,
		settingSteps, strconv.Itoa(h.Steps), settingStepCm, strconv.FormatFloat(h.StepCm, 'f', -1, 64))
	return err
}

const settingHolidays = "holidays"

type holidayJSON struct {
	Date string `json:"date"` // 2006-01-02
	Name string `json:"name"`
}

// Holidays returns the public holidays that don't break streaks, sorted by date. Until the
// admin changes the list, it is fun.DefaultHolidays.
func (s *Store) Holidays(ctx context.Context) (fun.Holidays, error) {
	set, err := s.settings(ctx, settingHolidays)
	if err != nil {
		return nil, err
	}
	raw, ok := set[settingHolidays]
	if !ok {
		return append(fun.Holidays(nil), fun.DefaultHolidays...), nil
	}
	var list []holidayJSON
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, fmt.Errorf("holidays setting: %w", err)
	}
	hs := make(fun.Holidays, 0, len(list))
	for _, h := range list {
		if d, err := time.Parse(time.DateOnly, h.Date); err == nil {
			hs = append(hs, fun.Holiday{Date: d, Name: h.Name})
		}
	}
	sort.Slice(hs, func(i, j int) bool { return hs[i].Date.Before(hs[j].Date) })
	return hs, nil
}

// AddHoliday adds a public holiday, or renames the one on that date.
func (s *Store) AddHoliday(ctx context.Context, date, name string) (fun.Holiday, error) {
	d, err := time.Parse(time.DateOnly, strings.TrimSpace(date))
	if err != nil || d.Year() < 2020 || d.Year() > 2100 {
		return fun.Holiday{}, UserError("Pick a date for the holiday.")
	}
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		name = "Public holiday"
	}
	if len([]rune(name)) > 80 {
		return fun.Holiday{}, UserError("Keep the name under 80 characters.")
	}
	hs, err := s.Holidays(ctx)
	if err != nil {
		return fun.Holiday{}, err
	}
	h := fun.Holiday{Date: d, Name: name}
	out := fun.Holidays{h}
	for _, x := range hs {
		if !x.Date.Equal(d) {
			out = append(out, x)
		}
	}
	return h, s.saveHolidays(ctx, out)
}

func (s *Store) DeleteHoliday(ctx context.Context, date string) error {
	hs, err := s.Holidays(ctx)
	if err != nil {
		return err
	}
	var out fun.Holidays
	for _, x := range hs {
		if x.Date.Format(time.DateOnly) != date {
			out = append(out, x)
		}
	}
	return s.saveHolidays(ctx, out)
}

func (s *Store) saveHolidays(ctx context.Context, hs fun.Holidays) error {
	sort.Slice(hs, func(i, j int) bool { return hs[i].Date.Before(hs[j].Date) })
	list := make([]holidayJSON, 0, len(hs)) // an empty list stays empty: no defaults coming back
	for _, h := range hs {
		list = append(list, holidayJSON{h.Date.Format(time.DateOnly), h.Name})
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		insert into settings (key, value) values ($1, $2)
		on conflict (key) do update set value = excluded.value`, settingHolidays, string(b))
	return err
}

func (s *Store) settings(ctx context.Context, keys ...string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `select key, value from settings where key = any($1)`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- climbs

type Climb struct {
	ID             string
	ContestantID   string
	ContestantName string
	FromFlight     int
	ToFlight       int
	FromLabel      string
	ToLabel        string
	Floors         int
	ClimbedAt      time.Time
	Status         string
	Source         string
	Note           string
	RejectReason   string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DayClimbs      int // the contestant's climbs that day, rejected ones not counted
	Proofs         []Proof
}

func (c Climb) OnFire() bool { return c.DayClimbs >= StreakClimbs }

// Edited reports whether the contestant changed the climb after sending it.
func (c Climb) Edited() bool { return c.UpdatedAt.Sub(c.CreatedAt) > time.Minute }

type NewClimb struct {
	ContestantID string
	FromFlight   int
	ToFlight     int
	ClimbedAt    time.Time
	Note         string
}

func (c NewClimb) validate() error {
	if c.ContestantID == "" {
		return UserError("Choose a contestant.")
	}
	if c.FromFlight >= c.ToFlight {
		return UserError("The end floor must be above the start floor — only climbing up counts.")
	}
	if c.ClimbedAt.After(time.Now().Add(5 * time.Minute)) {
		return UserError("That climb is in the future.")
	}
	return nil
}

// AddAdminClimb records a climb entered by the admin. Those are approved immediately.
func (s *Store) AddAdminClimb(ctx context.Context, c NewClimb, reviewer string) error {
	if err := c.validate(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var before map[string]int
	if s.notify {
		if before, err = approvedFloors(ctx, tx); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `
		insert into climbs (contestant_id, from_flight, to_flight, climbed_at, note,
		                    status, source, reviewed_by, reviewed_at)
		values ($1, $2, $3, $4, nullif($5, ''), 'approved', 'admin', $6, now())`,
		c.ContestantID, c.FromFlight, c.ToFlight, c.ClimbedAt, strings.TrimSpace(c.Note), reviewer)
	if err == nil && s.notify {
		var after map[string]int
		if after, err = approvedFloors(ctx, tx); err == nil {
			err = queueOvertaken(ctx, tx, before, after)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	switch {
	case isCode(err, "23503"):
		return UserError("Unknown contestant or floor.")
	case isCode(err, "22P02"):
		return UserError("Unknown contestant.")
	}
	return err
}

// UpdateClimb corrects a logged climb. Its review status stays as it was.
func (s *Store) UpdateClimb(ctx context.Context, id string, c NewClimb) error {
	if err := c.validate(); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		update climbs
		set contestant_id = $2, from_flight = $3, to_flight = $4, climbed_at = $5, note = nullif($6, '')
		where id = $1`,
		id, c.ContestantID, c.FromFlight, c.ToFlight, c.ClimbedAt, strings.TrimSpace(c.Note))
	switch {
	case isCode(err, "23503"):
		return UserError("Unknown contestant or floor.")
	case isCode(err, "22P02"), err == nil && tag.RowsAffected() == 0:
		return UserError("Climb not found.")
	}
	return err
}

func (s *Store) selectClimbs() string {
	return `
	select cl.id::text, c.id::text, c.display_name, cl.from_flight, cl.to_flight, f1.label, f2.label,
	       cl.floors, cl.climbed_at, cl.status, cl.source, coalesce(cl.note, ''),
	       coalesce(cl.reject_reason, ''), cl.created_at, cl.updated_at,
	       (select count(*) from climbs x
	        where x.contestant_id = cl.contestant_id and x.status <> 'rejected'
	          and ` + s.localDate("x.climbed_at") + ` = ` + s.localDate("cl.climbed_at") + `)::int
	from climbs cl
	join contestants c on c.id = cl.contestant_id
	join floors f1 on f1.flight = cl.from_flight
	join floors f2 on f2.flight = cl.to_flight`
}

func scanClimb(r pgx.CollectableRow) (Climb, error) {
	var c Climb
	err := r.Scan(&c.ID, &c.ContestantID, &c.ContestantName, &c.FromFlight, &c.ToFlight, &c.FromLabel, &c.ToLabel,
		&c.Floors, &c.ClimbedAt, &c.Status, &c.Source, &c.Note,
		&c.RejectReason, &c.CreatedAt, &c.UpdatedAt, &c.DayClimbs)
	return c, err
}

// Climb returns one climb by id.
func (s *Store) Climb(ctx context.Context, id string) (Climb, error) {
	rows, err := s.pool.Query(ctx, s.selectClimbs()+` where cl.id = $1`, id)
	if err == nil {
		var c Climb
		c, err = pgx.CollectExactlyOneRow(rows, scanClimb)
		if err == nil {
			err = s.attachProofs(ctx, []*Climb{&c})
		}
		if err == nil {
			return c, nil
		}
	}
	if errors.Is(err, pgx.ErrNoRows) || isCode(err, "22P02") {
		return Climb{}, UserError("Climb not found.")
	}
	return Climb{}, err
}

func (s *Store) RecentClimbs(ctx context.Context, limit int) ([]Climb, error) {
	rows, err := s.pool.Query(ctx, s.selectClimbs()+`
	order by cl.climbed_at desc, cl.created_at desc
	limit $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanClimb)
}

// DeleteClimb removes a climb and returns its proof files, for removal from Storage.
func (s *Store) DeleteClimb(ctx context.Context, id string) ([]string, error) {
	paths, err := s.deleteClimbs(ctx, `id = $1`, id)
	if isCode(err, "22P02") {
		return nil, UserError("Climb not found.")
	}
	return paths, err
}

// deleteClimbs deletes the climbs matching where (on table climbs) and returns their live proof files.
func (s *Store) deleteClimbs(ctx context.Context, where string, args ...any) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		with gone as (delete from climbs where `+where+` returning id)
		select p.storage_path from proofs p
		where p.climb_id in (select id from gone) and p.deleted_at is null and p.storage_path is not null`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func isCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}
