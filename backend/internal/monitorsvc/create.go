// Package monitorsvc holds the single code path that persists a new monitor.
// Both the monitor API handler and ALB/NLB discovery use it, so LISTEN/NOTIFY
// scheduler wakeups, tags and WebSocket broadcasts behave identically.
package monitorsvc

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/VitaliAndrushkevich/pulse/internal/hub"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/VitaliAndrushkevich/pulse/internal/tags"
)

// Stage identifies the step of Create that failed.
type Stage string

const (
	StageBegin  Stage = "begin"
	StageCreate Stage = "create"
	StageTags   Stage = "tags"
	StageCommit Stage = "commit"
)

// StageError wraps a persistence failure with the step that produced it.
type StageError struct {
	Stage Stage
	Err   error
}

func (e *StageError) Error() string { return "monitorsvc: " + string(e.Stage) }
func (e *StageError) Unwrap() error { return e.Err }

// Input is an already validated and normalized monitor.
type Input struct {
	Name            string
	Type            string
	Target          string
	IntervalSeconds int32
	TimeoutSeconds  int32
	Status          string
	Settings        json.RawMessage
	Tags            []tags.TagRequest
	RetentionDays   int32
}

// Result is the persisted monitor and its tags.
type Result struct {
	Monitor db.Monitor
	Tags    []db.MonitorTag
}

// Tx is the transactional subset used by Create.
type Tx interface {
	CreateMonitor(ctx context.Context, arg db.CreateMonitorParams) (db.Monitor, error)
	DeleteMonitorTags(ctx context.Context, monitorID uuid.UUID) error
	InsertMonitorTag(ctx context.Context, arg db.InsertMonitorTagParams) error
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// Store begins transactions and reads committed tags.
type Store interface {
	Begin(ctx context.Context) (Tx, error)
	ListTagsByMonitor(ctx context.Context, monitorID uuid.UUID) ([]db.MonitorTag, error)
}

// Creator creates monitors.
type Creator struct {
	Store Store
	// Broadcast, when set, receives the monitor_tags_changed message.
	Broadcast func(hub.Message)
}

// NewCreator wires a Creator to Postgres and an optional WebSocket hub.
func NewCreator(pool *pgxpool.Pool, queries *db.Queries, wsHub *hub.Hub) *Creator {
	c := &Creator{Store: &pgStore{pool: pool, queries: queries}}
	if wsHub != nil {
		c.Broadcast = wsHub.Broadcast
	}
	return c
}

// Create persists the monitor and its tags in one transaction.
func (c *Creator) Create(ctx context.Context, in Input) (Result, error) {
	tx, err := c.Store.Begin(ctx)
	if err != nil {
		return Result{}, &StageError{Stage: StageBegin, Err: err}
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	m, err := tx.CreateMonitor(ctx, db.CreateMonitorParams{
		Name:                 in.Name,
		Type:                 in.Type,
		Target:               in.Target,
		IntervalSeconds:      in.IntervalSeconds,
		TimeoutSeconds:       in.TimeoutSeconds,
		Status:               in.Status,
		State:                "unknown",
		Settings:             in.Settings,
		HistoryRetentionDays: in.RetentionDays,
	})
	if err != nil {
		return Result{}, &StageError{Stage: StageCreate, Err: err}
	}
	if len(in.Tags) > 0 {
		if err := tx.DeleteMonitorTags(ctx, m.ID); err != nil {
			return Result{}, &StageError{Stage: StageTags, Err: err}
		}
		for _, tag := range in.Tags {
			if err := tx.InsertMonitorTag(ctx, db.InsertMonitorTagParams{MonitorID: m.ID, Key: tag.Key, Value: tag.Value}); err != nil {
				return Result{}, &StageError{Stage: StageTags, Err: err}
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, &StageError{Stage: StageCommit, Err: err}
	}

	monitorTags, err := c.Store.ListTagsByMonitor(ctx, m.ID)
	if err != nil {
		// The monitor exists; return it without tags rather than failing.
		monitorTags = []db.MonitorTag{}
	}
	if c.Broadcast != nil && len(in.Tags) > 0 {
		info := make([]hub.TagInfo, 0, len(monitorTags))
		for _, t := range monitorTags {
			info = append(info, hub.TagInfo{Key: t.Key, Value: t.Value})
		}
		c.Broadcast(hub.NewMonitorTagsChangedMessage(m.ID.String(), info))
	}
	return Result{Monitor: m, Tags: monitorTags}, nil
}

type pgStore struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

type pgTx struct {
	*db.Queries
	tx pgx.Tx
}

func (t pgTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t pgTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }

func (s *pgStore) Begin(ctx context.Context) (Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return pgTx{Queries: s.queries.WithTx(tx), tx: tx}, nil
}

func (s *pgStore) ListTagsByMonitor(ctx context.Context, id uuid.UUID) ([]db.MonitorTag, error) {
	return s.queries.ListTagsByMonitor(ctx, id)
}
