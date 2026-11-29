package discovery

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

const (
	// DefaultWorkers is the default PULSE_DISCOVERY_WORKERS value.
	DefaultWorkers = 4
	// MaxWorkers is the upper bound of PULSE_DISCOVERY_WORKERS.
	MaxWorkers = 32
	// DefaultTick is how often due sources are picked up.
	DefaultTick = time.Minute
)

// Runner picks due sources every tick and scans them on a bounded pool.
type Runner struct {
	svc   *Service
	store ScanStore
	tick  time.Duration
	sem   chan struct{}

	// inflight counts scans that hold a worker reservation (queued or running).
	inflight atomic.Int32

	wg      sync.WaitGroup
	started atomic.Bool
	ctx     atomic.Pointer[context.Context]
}

// NewRunner creates a runner with workers concurrent scans (clamped to
// 1..MaxWorkers).
func NewRunner(svc *Service, store ScanStore, workers int, tick time.Duration) *Runner {
	if workers < 1 {
		workers = DefaultWorkers
	}
	if workers > MaxWorkers {
		workers = MaxWorkers
	}
	if tick <= 0 {
		tick = DefaultTick
	}
	return &Runner{svc: svc, store: store, tick: tick, sem: make(chan struct{}, workers)}
}

func (r *Runner) running() bool { return r.started.Load() }

func (r *Runner) leaseSeconds() int32 { return int32((r.svc.timeout() + leaseSlack) / time.Second) }

// Run blocks until ctx is canceled, then waits for in-flight scans.
func (r *Runner) Run(ctx context.Context) {
	r.ctx.Store(&ctx)
	r.started.Store(true)
	defer func() {
		r.started.Store(false)
		r.wg.Wait()
	}()
	t := time.NewTicker(r.tick)
	defer t.Stop()
	for {
		r.pickDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// reserve takes up to n worker reservations and returns how many it got. A
// lease is only claimed for a reserved slot, so a claimed source never waits
// (with its lease timer running) for a worker.
func (r *Runner) reserve(n int32) int32 {
	for {
		cur := r.inflight.Load()
		free := int32(cap(r.sem)) - cur
		if free <= 0 || n <= 0 {
			return 0
		}
		take := n
		if take > free {
			take = free
		}
		if r.inflight.CompareAndSwap(cur, cur+take) {
			return take
		}
	}
}

func (r *Runner) unreserve(n int32) {
	if n > 0 {
		r.inflight.Add(-n)
	}
}

func (r *Runner) pickDue(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	free := r.reserve(int32(cap(r.sem)))
	if free <= 0 {
		return
	}
	rows, err := r.store.ClaimDueDiscoverySources(ctx, db.ClaimDueDiscoverySourcesParams{MaxSources: free, LeaseSeconds: r.leaseSeconds()})
	if err != nil {
		r.unreserve(free)
		if ctx.Err() == nil {
			slog.Error("discovery: cannot claim due sources")
		}
		return
	}
	r.unreserve(free - int32(len(rows)))
	for _, row := range rows {
		r.spawn(ctx, row)
	}
}

// recordPanic stores a fixed error for a scan that panicked and frees its
// lease. The panic value is never logged: it may carry request details.
func (r *Runner) recordPanic(id uuid.UUID) {
	slog.Error("discovery: scan panicked", "source", id)
	ctx, cancel := context.WithTimeout(context.Background(), finishTimeout)
	defer cancel()
	status, text := "error", "scan failed unexpectedly"
	if err := r.store.FinishDiscoveryScan(ctx, db.FinishDiscoveryScanParams{ID: id, LastScanStatus: &status, LastScanError: &text}); err != nil {
		_ = r.store.ReleaseDiscoveryScanLease(ctx, id)
	}
}

// spawn runs a claimed source on the pool. The caller holds a reservation,
// which spawn releases when the scan ends.
func (r *Runner) spawn(ctx context.Context, row db.DiscoverySource) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.unreserve(1)
		defer func() {
			if rec := recover(); rec != nil {
				r.recordPanic(row.ID)
			}
		}()
		select {
		case r.sem <- struct{}{}:
		case <-ctx.Done():
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
			defer cancel()
			_ = r.store.ReleaseDiscoveryScanLease(rctx, row.ID)
			return
		}
		defer func() { <-r.sem }()
		r.svc.ScanSource(ctx, row)
	}()
}

// Trigger starts a manual scan. It returns ErrNotFound, ErrInProgress,
// ErrBusy or ErrNotRunning without scanning; ErrBusy is returned before any
// lease is claimed.
func (r *Runner) Trigger(ctx context.Context, id uuid.UUID) error {
	if r.reserve(1) == 0 {
		return ErrBusy
	}
	row, err := r.store.ClaimDiscoverySource(ctx, db.ClaimDiscoverySourceParams{ID: id, LeaseSeconds: r.leaseSeconds()})
	if err != nil {
		r.unreserve(1)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, getErr := r.store.GetDiscoverySource(ctx, id); errors.Is(getErr, pgx.ErrNoRows) {
			return ErrNotFound
		} else if getErr != nil {
			return getErr
		}
		return ErrInProgress
	}
	rctx := r.ctx.Load()
	if !r.started.Load() || rctx == nil {
		r.unreserve(1)
		_ = r.store.ReleaseDiscoveryScanLease(ctx, id)
		return ErrNotRunning
	}
	r.spawn(*rctx, row)
	return nil
}
