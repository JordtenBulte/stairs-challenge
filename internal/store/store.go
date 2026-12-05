// Package store holds all database access.
package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrUser is wrapped around errors that are safe and useful to show to the admin.
var ErrUser = errors.New("")

// UserError builds an error whose message is safe to show to the admin.
func UserError(format string, args ...any) error {
	return fmt.Errorf("%w"+format, append([]any{ErrUser}, args...)...)
}

type Store struct {
	pool *pgxpool.Pool
}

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
	return &Store{pool: pool}, nil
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
}

// Leaderboard returns active contestants, best first. Equal scores share a rank.
func (s *Store) Leaderboard(ctx context.Context) ([]Standing, error) {
	rows, err := s.pool.Query(ctx, `
		select id::text, display_name, coalesce(department, ''), floors, climbs, last_climb_at
		from leaderboard
		order by floors desc, climbs asc, display_name`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Standing, error) {
		var st Standing
		err := r.Scan(&st.ID, &st.Name, &st.Department, &st.Floors, &st.Climbs, &st.LastClimbAt)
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
}

func (s *Store) Contestants(ctx context.Context) ([]Contestant, error) {
	rows, err := s.pool.Query(ctx, `
		select c.id::text, c.display_name, coalesce(c.email, ''), coalesce(c.department, ''), c.active,
		       coalesce(sum(cl.floors) filter (where cl.status = 'approved'), 0)::int,
		       count(cl.id) filter (where cl.status = 'approved')::int,
		       c.created_at
		from contestants c
		left join climbs cl on cl.contestant_id = c.id
		group by c.id
		order by c.active desc, lower(c.display_name)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Contestant, error) {
		var c Contestant
		err := r.Scan(&c.ID, &c.Name, &c.Email, &c.Department, &c.Active, &c.Floors, &c.Climbs, &c.CreatedAt)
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
}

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
	_, err := s.pool.Exec(ctx, `
		insert into climbs (contestant_id, from_flight, to_flight, climbed_at, note,
		                    status, source, reviewed_by, reviewed_at)
		values ($1, $2, $3, $4, nullif($5, ''), 'approved', 'admin', $6, now())`,
		c.ContestantID, c.FromFlight, c.ToFlight, c.ClimbedAt, strings.TrimSpace(c.Note), reviewer)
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

const selectClimbs = `
	select cl.id::text, c.id::text, c.display_name, cl.from_flight, cl.to_flight, f1.label, f2.label,
	       cl.floors, cl.climbed_at, cl.status, cl.source, coalesce(cl.note, '')
	from climbs cl
	join contestants c on c.id = cl.contestant_id
	join floors f1 on f1.flight = cl.from_flight
	join floors f2 on f2.flight = cl.to_flight`

func scanClimb(r pgx.CollectableRow) (Climb, error) {
	var c Climb
	err := r.Scan(&c.ID, &c.ContestantID, &c.ContestantName, &c.FromFlight, &c.ToFlight, &c.FromLabel, &c.ToLabel,
		&c.Floors, &c.ClimbedAt, &c.Status, &c.Source, &c.Note)
	return c, err
}

// Climb returns one climb by id.
func (s *Store) Climb(ctx context.Context, id string) (Climb, error) {
	rows, err := s.pool.Query(ctx, selectClimbs+` where cl.id = $1`, id)
	if err == nil {
		var c Climb
		c, err = pgx.CollectExactlyOneRow(rows, scanClimb)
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
	rows, err := s.pool.Query(ctx, selectClimbs+`
	order by cl.climbed_at desc, cl.created_at desc
	limit $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanClimb)
}

func (s *Store) DeleteClimb(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `delete from climbs where id = $1`, id)
	if isCode(err, "22P02") {
		return UserError("Climb not found.")
	}
	return err
}

func isCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}
