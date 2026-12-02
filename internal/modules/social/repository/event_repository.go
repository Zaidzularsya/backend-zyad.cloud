package repository

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// EventRepository writes social_events (append-only, monthly partitions) and
// maintains its partitions.
type EventRepository struct {
	db *database.Pool
}

func NewEventRepository(db *database.Pool) *EventRepository { return &EventRepository{db: db} }

// Insert writes all events in one statement. An empty PostID is stored as NULL
// (server events such as follow/hide have no post). Events naming a post that
// does not exist are dropped silently (spec §6.9): the client cannot tell
// known ids apart.
func (r *EventRepository) Insert(ctx context.Context, events []domain.Event) error {
	if len(events) == 0 {
		return nil
	}
	users := make([]*string, len(events))
	posts := make([]*string, len(events))
	types := make([]string, len(events))
	surfaces := make([]*string, len(events))
	dwells := make([]*int32, len(events))
	times := make([]time.Time, len(events))
	for i, e := range events {
		users[i] = e.UserID
		if e.PostID != "" {
			p := e.PostID
			posts[i] = &p
		}
		types[i] = e.Type
		if e.Surface != "" {
			s := e.Surface
			surfaces[i] = &s
		}
		if e.DwellMS != nil {
			d := int32(*e.DwellMS)
			dwells[i] = &d
		}
		times[i] = e.CreatedAt
	}
	_, err := r.db.Exec(ctx, `
		INSERT INTO social_events (user_id, post_id, type, surface, dwell_ms, created_at)
		SELECT v.user_id::uuid, v.post_id::uuid, v.type, v.surface, v.dwell_ms, v.created_at
		FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::int[], $6::timestamptz[])
			AS v(user_id, post_id, type, surface, dwell_ms, created_at)
		WHERE v.post_id IS NULL OR EXISTS (SELECT 1 FROM social_posts p WHERE p.id = v.post_id::uuid)`,
		users, posts, types, surfaces, dwells, times)
	if err != nil {
		return fmt.Errorf("insert social events: %w", err)
	}
	return nil
}

const (
	partitionPrefix = "social_events_"
	// Arbitrary constant key: serializes concurrent maintenance runs.
	partitionLockKey = 7305190001
)

var monthlyPartitionName = regexp.MustCompile(`^social_events_(\d{4})(\d{2})$`)

func monthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// EnsurePartitions creates the monthly partitions for the month of now and
// monthsAhead more (UTC bounds, same as the migration), then drops monthly
// partitions that end before the start of the month retainMonths ago. The
// default partition is never dropped. Names come from dates only.
//
// Dropping is irreversible, so it is defended twice: retainMonths must be at
// least 1, and the cut-off is computed from the earlier of now and the
// database clock, so a worker clock running ahead cannot drop live months.
func (r *EventRepository) EnsurePartitions(ctx context.Context, now time.Time, monthsAhead, retainMonths int) (created, dropped []string, err error) {
	if retainMonths < 1 {
		return nil, nil, fmt.Errorf("ensure partitions: retainMonths must be >= 1, got %d", retainMonths)
	}
	first := monthStart(now)
	for i := 0; i <= monthsAhead; i++ {
		month := first.AddDate(0, i, 0)
		ok, err := r.createPartition(ctx, month)
		if err != nil {
			return created, dropped, err
		}
		if ok {
			created = append(created, partitionPrefix+month.Format("200601"))
		}
	}
	var dbNow time.Time
	if err := r.db.QueryRow(ctx, `SELECT now()`).Scan(&dbNow); err != nil {
		return created, nil, fmt.Errorf("read database clock: %w", err)
	}
	ref := now
	if dbNow.Before(ref) {
		ref = dbNow
	}
	dropped, err = r.dropOld(ctx, monthStart(ref).AddDate(0, -retainMonths, 0))
	return created, dropped, err
}

// createPartition builds the partition as a standalone table, moves any rows
// the default partition already holds for that month, then attaches it. A plain
// CREATE ... PARTITION OF fails when the default partition has rows in range.
// Writers to the default partition are blocked for the transaction so no new
// in-range row can appear between the move and the attach.
func (r *EventRepository) createPartition(ctx context.Context, month time.Time) (bool, error) {
	name := partitionPrefix + month.Format("200601")
	ident := pgx.Identifier{name}.Sanitize()
	lo := month.Format("2006-01-02 15:04:05+00")
	hi := month.AddDate(0, 1, 0).Format("2006-01-02 15:04:05+00")

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(partitionLockKey)); err != nil {
		return false, err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, ident).Scan(&exists); err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	steps := []string{
		`LOCK TABLE social_events_default IN SHARE ROW EXCLUSIVE MODE`,
		`CREATE TABLE ` + ident + ` (LIKE social_events INCLUDING DEFAULTS)`,
		`WITH moved AS (
			DELETE FROM social_events_default
			WHERE created_at >= '` + lo + `'::timestamptz AND created_at < '` + hi + `'::timestamptz
			RETURNING *)
		 INSERT INTO ` + ident + ` SELECT * FROM moved`,
		`ALTER TABLE social_events ATTACH PARTITION ` + ident +
			` FOR VALUES FROM ('` + lo + `') TO ('` + hi + `')`,
	}
	for _, s := range steps {
		if _, err := tx.Exec(ctx, s); err != nil {
			return false, fmt.Errorf("create partition %s: %w", name, err)
		}
	}
	return true, tx.Commit(ctx)
}

func (r *EventRepository) dropOld(ctx context.Context, cutoff time.Time) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'social_events'::regclass ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var dropped []string
	for _, n := range names {
		m := monthlyPartitionName.FindStringSubmatch(n)
		if m == nil {
			continue // default or foreign partition
		}
		month, err := time.Parse("200601", m[1]+m[2])
		if err != nil {
			continue
		}
		if month.AddDate(0, 1, 0).After(cutoff) {
			continue
		}
		if _, err := r.db.Exec(ctx, `DROP TABLE IF EXISTS `+pgx.Identifier{n}.Sanitize()); err != nil {
			return dropped, fmt.Errorf("drop partition %s: %w", n, err)
		}
		dropped = append(dropped, n)
	}
	return dropped, nil
}
