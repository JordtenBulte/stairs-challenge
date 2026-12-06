package store

// Phase 2: personal login links, climbs logged by contestants with proof, and the review queue.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------- login links

// SetLoginHash stores the hash of a new personal login link; the previous link stops working.
func (s *Store) SetLoginHash(ctx context.Context, contestantID string, hash []byte) error {
	tag, err := s.pool.Exec(ctx, `
		update contestants set login_token_hash = $2, login_link_created_at = now() where id = $1`,
		contestantID, hash)
	if isCode(err, "22P02") || (err == nil && tag.RowsAffected() == 0) {
		return UserError("Contestant not found.")
	}
	return err
}

// ContestantByLoginHash finds the active contestant a login link belongs to.
func (s *Store) ContestantByLoginHash(ctx context.Context, hash []byte) (Contestant, error) {
	var c Contestant
	err := s.pool.QueryRow(ctx, `
		select id::text, display_name from contestants where login_token_hash = $1 and active`, hash).
		Scan(&c.ID, &c.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, UserError("That login link doesn't work anymore.")
	}
	c.Active = true
	return c, err
}

// LoginHash returns an active contestant with their current login hash, to check a session.
func (s *Store) LoginHash(ctx context.Context, contestantID string) (Contestant, []byte, error) {
	var c Contestant
	var hash []byte
	err := s.pool.QueryRow(ctx, `
		select id::text, display_name, login_token_hash from contestants
		where id = $1 and active and login_token_hash is not null`, contestantID).
		Scan(&c.ID, &c.Name, &hash)
	if errors.Is(err, pgx.ErrNoRows) || isCode(err, "22P02") {
		return c, nil, UserError("Not logged in.")
	}
	c.Active = true
	return c, hash, err
}

// ---------------------------------------------------------------- proofs

type Proof struct {
	ID          string
	ClimbID     string
	Role        string // start, end or video
	Path        string
	ContentType string
	Bytes       int64
	TakenAt     *time.Time
	TakenSource string // photo (from the file's metadata) or file (the phone's file date)
	Deleted     bool
	URL         string // filled in by the app: a short-lived link to view the file
}

func (p Proof) IsVideo() bool { return strings.HasPrefix(p.ContentType, "video/") }

func (c Climb) proof(role string) *Proof {
	for i := range c.Proofs {
		if c.Proofs[i].Role == role {
			return &c.Proofs[i]
		}
	}
	return nil
}

func (c Climb) StartProof() *Proof { return c.proof("start") }
func (c Climb) EndProof() *Proof   { return c.proof("end") }
func (c Climb) VideoProof() *Proof { return c.proof("video") }

// PhotoGap is the time between the start and end photo, negative when the end photo is older.
func (c Climb) PhotoGap() (time.Duration, bool) {
	start, end := c.StartProof(), c.EndProof()
	if start == nil || end == nil || start.TakenAt == nil || end.TakenAt == nil {
		return 0, false
	}
	return end.TakenAt.Sub(*start.TakenAt), true
}

// MaxPhotoGap is how far apart start and end photos may be before the app mentions it.
const MaxPhotoGap = 10 * time.Minute

func (c Climb) PhotosReversed() bool {
	gap, ok := c.PhotoGap()
	return ok && gap < 0
}

// PhotoGapMinutes is set when the photos are further apart than MaxPhotoGap.
func (c Climb) PhotoGapMinutes() int {
	gap, ok := c.PhotoGap()
	if !ok {
		return 0
	}
	if gap < 0 {
		gap = -gap
	}
	if gap <= MaxPhotoGap {
		return 0
	}
	return int(gap.Round(time.Minute).Minutes())
}

func (s *Store) attachProofs(ctx context.Context, climbs []*Climb) error {
	if len(climbs) == 0 {
		return nil
	}
	ids := make([]string, len(climbs))
	byID := map[string]*Climb{}
	for i, c := range climbs {
		ids[i] = c.ID
		byID[c.ID] = c
	}
	rows, err := s.pool.Query(ctx, `
		select id::text, climb_id::text, coalesce(role, kind), coalesce(storage_path, ''), coalesce(content_type, ''),
		       coalesce(bytes, 0), taken_at, coalesce(taken_at_source, ''), deleted_at is not null
		from proofs where climb_id = any($1::uuid[])
		order by case role when 'start' then 1 when 'end' then 2 else 3 end`, ids)
	if err != nil {
		return err
	}
	proofs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Proof, error) {
		var p Proof
		err := r.Scan(&p.ID, &p.ClimbID, &p.Role, &p.Path, &p.ContentType, &p.Bytes, &p.TakenAt, &p.TakenSource, &p.Deleted)
		return p, err
	})
	if err != nil {
		return err
	}
	for _, p := range proofs {
		if c := byID[p.ClimbID]; c != nil {
			c.Proofs = append(c.Proofs, p)
		}
	}
	return nil
}

func (s *Store) climbsWithProofs(ctx context.Context, tail string, args ...any) ([]Climb, error) {
	rows, err := s.pool.Query(ctx, s.selectClimbs()+tail, args...)
	if err != nil {
		return nil, err
	}
	climbs, err := pgx.CollectRows(rows, scanClimb)
	if err != nil {
		return nil, err
	}
	ptrs := make([]*Climb, len(climbs))
	for i := range climbs {
		ptrs[i] = &climbs[i]
	}
	return climbs, s.attachProofs(ctx, ptrs)
}

// ---------------------------------------------------------------- contestants' own climbs

// MyClimbs lists a contestant's climbs, newest first.
func (s *Store) MyClimbs(ctx context.Context, contestantID string) ([]Climb, error) {
	return s.climbsWithProofs(ctx, `
	where cl.contestant_id = $1
	order by cl.climbed_at desc, cl.created_at desc
	limit 200`, contestantID)
}

// MyClimb returns one of the contestant's own climbs.
func (s *Store) MyClimb(ctx context.Context, contestantID, id string) (Climb, error) {
	c, err := s.Climb(ctx, id)
	if err == nil && c.ContestantID != contestantID {
		return Climb{}, UserError("Climb not found.")
	}
	return c, err
}

type NewProof struct {
	Role        string // start, end or video
	Path        string
	ContentType string
	Bytes       int64
	TakenAt     *time.Time
	TakenSource string
}

// SaveMyClimb creates (climbID empty) or updates a contestant's climb, which then waits for
// review. proofs is the complete new set. It returns the climb id and the files no longer used,
// for removal from Storage.
func (s *Store) SaveMyClimb(ctx context.Context, contestantID, climbID string, c NewClimb, proofs []NewProof) (string, []string, error) {
	c.ContestantID = contestantID
	if err := c.validate(); err != nil {
		return "", nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback(ctx)

	if climbID == "" {
		err = tx.QueryRow(ctx, `
			insert into climbs (contestant_id, from_flight, to_flight, climbed_at, note, status, source)
			values ($1, $2, $3, $4, nullif($5, ''), 'pending', 'self')
			returning id::text`,
			contestantID, c.FromFlight, c.ToFlight, c.ClimbedAt, strings.TrimSpace(c.Note)).Scan(&climbID)
	} else {
		var tag interface{ RowsAffected() int64 }
		tag, err = tx.Exec(ctx, `
			update climbs set from_flight = $3, to_flight = $4, climbed_at = $5, note = nullif($6, ''), updated_at = now()
			where id = $1 and contestant_id = $2 and status = 'pending'`,
			climbID, contestantID, c.FromFlight, c.ToFlight, c.ClimbedAt, strings.TrimSpace(c.Note))
		if err == nil && tag.RowsAffected() == 0 {
			return "", nil, UserError("This climb was already reviewed, so it can't be changed anymore.")
		}
	}
	switch {
	case isCode(err, "23503"):
		return "", nil, UserError("Unknown floor.")
	case isCode(err, "22P02"):
		return "", nil, UserError("Climb not found.")
	case err != nil:
		return "", nil, err
	}

	// Replace the proof rows; files that are no longer used go back to the caller.
	rows, err := tx.Query(ctx, `
		delete from proofs where climb_id = $1 and deleted_at is null returning coalesce(storage_path, '')`, climbID)
	if err != nil {
		return "", nil, err
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", nil, err
	}
	keep := map[string]bool{}
	for _, p := range proofs {
		keep[p.Path] = true
		kind := "photo"
		if strings.HasPrefix(p.ContentType, "video/") {
			kind = "video"
		}
		_, err := tx.Exec(ctx, `
			insert into proofs (climb_id, storage_path, kind, role, content_type, bytes, taken_at, taken_at_source)
			values ($1, $2, $3, $4, $5, $6, $7, nullif($8, ''))`,
			climbID, p.Path, kind, p.Role, p.ContentType, p.Bytes, p.TakenAt, p.TakenSource)
		if isCode(err, "23505") {
			return "", nil, UserError("That photo is already used for another climb.")
		}
		if err != nil {
			return "", nil, err
		}
	}
	var removed []string
	for _, p := range old {
		if p != "" && !keep[p] {
			removed = append(removed, p)
		}
	}
	return climbID, removed, tx.Commit(ctx)
}

// DeleteMyClimb withdraws a climb that is still waiting for review.
func (s *Store) DeleteMyClimb(ctx context.Context, contestantID, id string) ([]string, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		select exists (select 1 from climbs where id = $1 and contestant_id = $2 and status = 'pending')`,
		id, contestantID).Scan(&exists)
	if isCode(err, "22P02") || (err == nil && !exists) {
		return nil, UserError("This climb was already reviewed, so it can't be withdrawn anymore.")
	}
	if err != nil {
		return nil, err
	}
	return s.deleteClimbs(ctx, `id = $1 and contestant_id = $2 and status = 'pending'`, id, contestantID)
}

// ---------------------------------------------------------------- review

// PendingClimbs is the review queue, oldest first.
func (s *Store) PendingClimbs(ctx context.Context) ([]Climb, error) {
	return s.climbsWithProofs(ctx, `
	where cl.status = 'pending'
	order by cl.created_at
	limit 100`)
}

func (s *Store) PendingCount(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from climbs where status = 'pending'`).Scan(&n)
	return n, err
}

// Review approves or rejects pending climbs. The proof rows are marked deleted and their files
// returned, for removal from Storage; the rows stay as a record that proof existed.
func (s *Store) Review(ctx context.Context, ids []string, approve bool, reason, reviewer string) (int, []string, error) {
	if len(ids) == 0 {
		return 0, nil, UserError("Select at least one climb.")
	}
	status, reason := "approved", strings.TrimSpace(reason)
	if !approve {
		status = "rejected"
		if reason == "" {
			return 0, nil, UserError("Give a reason, so the climber knows what to do differently.")
		}
	} else {
		reason = ""
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	var before map[string]int
	if s.notify && approve {
		if before, err = approvedFloors(ctx, tx); err != nil {
			return 0, nil, err
		}
	}
	rows, err := tx.Query(ctx, `
		update climbs set status = $2, reject_reason = nullif($3, ''), reviewed_by = $4, reviewed_at = now()
		where id = any($1::uuid[]) and status = 'pending'
		returning id::text, contestant_id::text`, ids, status, reason, reviewer)
	var reviewed [][2]string
	if err == nil {
		reviewed, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]string, error) {
			var v [2]string
			err := r.Scan(&v[0], &v[1])
			return v, err
		})
	}
	if isCode(err, "22P02") {
		return 0, nil, UserError("Climb not found.")
	}
	if err != nil {
		return 0, nil, err
	}
	if s.notify {
		for _, v := range reviewed {
			if err := queue(ctx, tx, status, v[1], v[0], ""); err != nil {
				return 0, nil, err
			}
		}
		if approve {
			after, err := approvedFloors(ctx, tx)
			if err == nil {
				err = queueOvertaken(ctx, tx, before, after)
			}
			if err != nil {
				return 0, nil, err
			}
		}
	}
	rows, err = tx.Query(ctx, `
		update proofs set deleted_at = now()
		where climb_id = any($1::uuid[]) and deleted_at is null
		returning coalesce(storage_path, '')`, ids)
	if err != nil {
		return 0, nil, err
	}
	paths, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, nil, err
	}
	if len(reviewed) == 0 {
		return 0, nil, UserError("Those climbs were already reviewed.")
	}
	return len(reviewed), paths, tx.Commit(ctx)
}

// LiveProofPaths lists every file still attached to a climb, so cleanup leaves them alone.
func (s *Store) LiveProofPaths(ctx context.Context) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `select storage_path from proofs where deleted_at is null and storage_path is not null`)
	if err != nil {
		return nil, err
	}
	paths, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := map[string]bool{}
	for _, p := range paths {
		out[p] = true
	}
	return out, err
}
