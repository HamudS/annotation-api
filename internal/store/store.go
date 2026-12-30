// Package store keeps projects and their labels in Postgres.
package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/HamudS/annotation-api/internal/agreement"
)

// Errors that callers are expected to handle.
var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("already exists")
)

// Store is safe for concurrent use.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the database.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

// Close waits for running queries and disconnects.
func (s *Store) Close() { s.pool.Close() }

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Project is one labeling job, with its own key and level of measurement.
type Project struct {
	ID        int64
	Slug      string
	Level     agreement.Level
	Threshold float64
	KeyHash   []byte
	CreatedAt time.Time
}

const projectColumns = `id, slug, level, threshold, key_hash, created_at`

// CreateProject adds a project, or returns ErrExists when the slug is taken.
func (s *Store) CreateProject(ctx context.Context, p Project) (Project, error) {
	rows, _ := s.pool.Query(ctx, `
		INSERT INTO projects (slug, level, threshold, key_hash) VALUES ($1, $2, $3, $4)
		RETURNING `+projectColumns, p.Slug, p.Level, p.Threshold, p.KeyHash)
	created, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Project])
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return Project{}, ErrExists
	}
	return created, err
}

// Project finds a project by its slug.
func (s *Store) Project(ctx context.Context, slug string) (Project, error) {
	rows, _ := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects WHERE slug = $1`, slug)
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Project])
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	return p, err
}

// Projects lists every project by name.
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, _ := s.pool.Query(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY slug`)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Project])
}

// SetKey replaces a project's key.
func (s *Store) SetKey(ctx context.Context, projectID int64, keyHash []byte) error {
	return s.execOne(ctx, `UPDATE projects SET key_hash = $2 WHERE id = $1`, projectID, keyHash)
}

// DeleteProject removes a project with all of its labels.
func (s *Store) DeleteProject(ctx context.Context, projectID int64) error {
	return s.execOne(ctx, `DELETE FROM projects WHERE id = $1`, projectID)
}

func (s *Store) execOne(ctx context.Context, sql string, args ...any) error {
	tag, err := s.pool.Exec(ctx, sql, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// NewLabel is a label as it arrives. A zero LabeledAt means "just now".
type NewLabel struct {
	Item      string
	Annotator string
	Value     string
	LabeledAt time.Time
}

// AddLabels stores a batch, all of it or none, and returns how many labels
// were new. Labels that were already there are skipped, so a client can safely
// send a batch again when it did not see the answer.
func (s *Store) AddLabels(ctx context.Context, projectID int64, labels []NewLabel, now time.Time) (int, error) {
	// A fixed order keeps two overlapping batches from blocking each other.
	sorted := slices.Clone(labels)
	slices.SortStableFunc(sorted, func(a, b NewLabel) int {
		return cmp.Or(cmp.Compare(a.Item, b.Item), cmp.Compare(a.Annotator, b.Annotator),
			a.LabeledAt.Compare(b.LabeledAt))
	})
	n := len(sorted)
	items, people, values := make([]string, n), make([]string, n), make([]string, n)
	times, undated := make([]time.Time, n), make([]bool, n)
	for i, l := range sorted {
		items[i], people[i], values[i], times[i] = l.Item, l.Annotator, l.Value, l.LabeledAt
		if l.LabeledAt.IsZero() {
			times[i], undated[i] = now, true
		}
	}
	// A label without a time becomes the newest one, even when the clocks disagree
	// about what came last, unless it repeats what the annotator already says.
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO label_events (project_id, item, annotator, value, labeled_at)
		SELECT $1, i.item, i.annotator, i.value,
			CASE WHEN i.undated THEN GREATEST(i.labeled_at, last.labeled_at + interval '1 microsecond') ELSE i.labeled_at END
		FROM unnest($2::text[], $3::text[], $4::text[], $5::timestamptz[], $6::bool[])
			WITH ORDINALITY AS i (item, annotator, value, labeled_at, undated, position)
		LEFT JOIN LATERAL (
			SELECT e.value, e.labeled_at FROM label_events e
			WHERE e.project_id = $1 AND e.item = i.item AND e.annotator = i.annotator
			ORDER BY e.labeled_at DESC, e.id DESC LIMIT 1
		) last ON true
		WHERE NOT (i.undated AND last.value IS NOT DISTINCT FROM i.value)
		ORDER BY i.position
		ON CONFLICT DO NOTHING`, projectID, items, people, values, times, undated)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// WithdrawLabel takes back an annotator's label. The label stays in the item's
// history. It returns ErrNotFound when there is no label to take back.
func (s *Store) WithdrawLabel(ctx context.Context, projectID int64, item, annotator string, now time.Time) error {
	return s.execOne(ctx, `
		INSERT INTO label_events (project_id, item, annotator, value, labeled_at)
		SELECT $1, $2, $3, NULL, GREATEST($4, last.labeled_at + interval '1 microsecond')
		FROM (
			SELECT value, labeled_at FROM label_events
			WHERE project_id = $1 AND item = $2 AND annotator = $3
			ORDER BY labeled_at DESC, id DESC LIMIT 1
		) last
		WHERE last.value IS NOT NULL
		ON CONFLICT DO NOTHING`, projectID, item, annotator, now)
}

// Labels returns what every annotator said about every item at a moment. The
// zero time means now, and includes labels from clocks that run a little ahead.
func (s *Store) Labels(ctx context.Context, projectID int64, asOf time.Time) ([]agreement.Label, error) {
	var until *time.Time
	if !asOf.IsZero() {
		until = &asOf
	}
	rows, _ := s.pool.Query(ctx, `
		SELECT item, annotator, value, first_at
		FROM (
			SELECT DISTINCT ON (item, annotator) item, annotator, value,
				min(labeled_at) OVER (PARTITION BY item, annotator) AS first_at
			FROM label_events
			WHERE project_id = $1 AND ($2::timestamptz IS NULL OR labeled_at <= $2)
			ORDER BY item, annotator, labeled_at DESC, id DESC
		) latest
		WHERE value IS NOT NULL`, projectID, until)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[agreement.Label])
}

// Event is one entry in an item's history. Value is nil for a withdrawal.
type Event struct {
	Annotator  string    `json:"annotator"`
	Value      *string   `json:"label"`
	LabeledAt  time.Time `json:"labeled_at"`
	ReceivedAt time.Time `json:"received_at"`
}

// ItemHistory returns everything that was ever said about an item, oldest first.
func (s *Store) ItemHistory(ctx context.Context, projectID int64, item string) ([]Event, error) {
	rows, _ := s.pool.Query(ctx, `
		SELECT annotator, value, labeled_at, received_at FROM label_events
		WHERE project_id = $1 AND item = $2 ORDER BY labeled_at, id`, projectID, item)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
	if err == nil && len(events) == 0 {
		return nil, ErrNotFound
	}
	return events, err
}
