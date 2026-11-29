package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/VitaliAndrushkevich/pulse/internal/monitorsvc"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

// Store is the persistence surface reconciliation needs. *db.Queries
// implements it.
type Store interface {
	ListDiscoveredResourcesBySource(ctx context.Context, sourceID uuid.UUID) ([]db.DiscoveredResource, error)
	InsertDiscoveredResource(ctx context.Context, arg db.InsertDiscoveredResourceParams) (db.DiscoveredResource, error)
	UpdateDiscoveredResource(ctx context.Context, arg db.UpdateDiscoveredResourceParams) error
	GetMonitor(ctx context.Context, id uuid.UUID) (db.Monitor, error)
	UpdateMonitorManaged(ctx context.Context, arg db.UpdateMonitorManagedParams) (int64, error)
	FindDiscoveryMonitor(ctx context.Context, arg db.FindDiscoveryMonitorParams) (db.Monitor, error)
	SetMonitorStatus(ctx context.Context, arg db.SetMonitorStatusParams) error
	PruneVanishedDiscoveredResources(ctx context.Context, arg db.PruneVanishedDiscoveredResourcesParams) (int64, error)
}

// MonitorCreator creates an ordinary monitor (monitorsvc.Creator).
type MonitorCreator interface {
	Create(ctx context.Context, in monitorsvc.Input) (monitorsvc.Result, error)
}

// RegionResult is the outcome of scanning one region. A non-empty Err marks
// the region as failed; a failed region never causes resources to vanish.
type RegionResult struct {
	Region string
	Found  []Found
	Err    string
}

// Summary counts what a reconciliation did.
type Summary struct {
	Created      int
	Relinked     int
	Updated      int
	Vanished     int
	Resumed      int
	NewPending   int
	Skipped      int
	CreateErrors int
	CapReached   bool
	// Pruned counts stale vanished rows deleted after a fully successful scan.
	Pruned int
}

// VanishedRetention is how long a vanished row that never had a monitor is
// kept (counted from last_seen_at) before a successful scan deletes it.
const VanishedRetention = 30 * 24 * time.Hour

const (
	stateNew       = "new"
	stateIgnored   = "ignored"
	stateMonitored = "monitored"
	stateVanished  = "vanished"
)

// countsTowardCap reports whether r holds a monitor slot: monitored rows and
// monitors paused because their listener vanished (they come back on return).
func countsTowardCap(r db.DiscoveredResource) bool {
	return r.State == stateMonitored || (r.State == stateVanished && r.PausedByDiscovery && r.MonitorID.Valid)
}

func uuidOf(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

// FoundFromRow rebuilds the scanned listener from a stored resource.
func FoundFromRow(r db.DiscoveredResource) Found {
	tags := map[string]string{}
	_ = json.Unmarshal(r.Tags, &tags)
	return Found{
		AccountID: r.AccountID, Region: r.Region, LBARN: r.LbArn, LBName: r.LbName, LBType: r.LbType, Scheme: r.Scheme,
		DNSName: r.DnsName, ListenerARN: r.ListenerArn, Protocol: r.Protocol, Port: r.Port, Host: r.Host,
		HealthPath: r.HealthPath, Tags: tags,
	}
}

func tagsJSON(f Found) json.RawMessage {
	b, err := json.Marshal(f.Tags)
	if err != nil || f.Tags == nil {
		return json.RawMessage(`{}`)
	}
	return b
}

func inputFor(m Mapped) monitorsvc.Input {
	return monitorsvc.Input{
		Name: m.Name, Type: m.Type, Target: m.Target, IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds,
		Status: "active", Settings: m.Settings, Tags: m.Tags, RetentionDays: 30,
	}
}

func updateParams(r db.DiscoveredResource) db.UpdateDiscoveredResourceParams {
	return db.UpdateDiscoveredResourceParams{
		ID: r.ID, LbName: r.LbName, LbType: r.LbType, Scheme: r.Scheme, DnsName: r.DnsName, Protocol: r.Protocol, Port: r.Port,
		Host: r.Host, HealthPath: r.HealthPath, Tags: r.Tags, State: r.State, MonitorID: r.MonitorID,
		ManagedHash: r.ManagedHash, PausedByDiscovery: r.PausedByDiscovery, LastSeenAt: r.LastSeenAt,
	}
}

func applyFound(r db.DiscoveredResource, f Found, now time.Time) db.DiscoveredResource {
	r.LbName, r.LbType, r.Scheme, r.DnsName, r.Protocol, r.Port = f.LBName, f.LBType, f.Scheme, f.DNSName, f.Protocol, f.Port
	r.Host, r.HealthPath, r.Tags, r.LastSeenAt = f.Host, f.HealthPath, tagsJSON(f), now
	return r
}

// createFor links r to a monitor, creating one only when discovery has not
// already created it for this listener. The monitor carries stable identity
// tags, so when an earlier scan created it but failed to store the link, the
// monitor is found and relinked instead of duplicated. relinked reports that.
func createFor(ctx context.Context, st Store, mc MonitorCreator, sourceID uuid.UUID, r db.DiscoveredResource, m Mapped) (out db.DiscoveredResource, relinked bool, err error) {
	existing, findErr := st.FindDiscoveryMonitor(ctx, db.FindDiscoveryMonitorParams{SourceID: sourceID.String(), ListenerID: ListenerTag(r.ListenerArn)})
	var h string
	switch {
	case findErr == nil:
		relinked = true
		h = ManagedHash(existing.Name, existing.Type, existing.Target, existing.IntervalSeconds, existing.TimeoutSeconds, existing.Settings)
		r.MonitorID = uuidOf(existing.ID)
	case errors.Is(findErr, pgx.ErrNoRows):
		res, err := mc.Create(ctx, inputFor(m))
		if err != nil {
			return r, false, err
		}
		h = m.Hash()
		r.MonitorID = uuidOf(res.Monitor.ID)
	default:
		return r, false, findErr
	}
	r.State, r.ManagedHash, r.PausedByDiscovery = stateMonitored, &h, false
	if err := st.UpdateDiscoveredResource(ctx, updateParams(r)); err != nil {
		return r, false, err
	}
	return r, relinked, nil
}

// Reconcile applies scan results to stored resources and monitors. Monitors
// are never deleted.
func Reconcile(ctx context.Context, st Store, mc MonitorCreator, src Source, results []RegionResult, now time.Time) (Summary, error) {
	var sum Summary
	existing, err := st.ListDiscoveredResourcesBySource(ctx, src.ID)
	if err != nil {
		return sum, err
	}
	byListener := make(map[string]db.DiscoveredResource, len(existing))
	monitored := 0
	for _, r := range existing {
		byListener[r.ListenerArn] = r
		if countsTowardCap(r) {
			monitored++
		}
	}
	okRegions := map[string]bool{}
	allOK := len(results) > 0
	for _, rr := range results {
		if rr.Err == "" {
			okRegions[rr.Region] = true
		} else {
			allOK = false
		}
	}
	configured := map[string]bool{}
	for _, r := range src.Regions {
		configured[r] = true
	}

	seen := map[string]bool{}
	for _, rr := range results {
		if rr.Err != "" {
			continue
		}
		for _, f := range rr.Found {
			if err := ctx.Err(); err != nil {
				return sum, err
			}
			f.Region = rr.Region
			if !src.AllowHostTag {
				f.Host = nil
			}
			seen[f.ListenerARN] = true
			mapped, mapErr := MapMonitor(f, src.Template, src.ID.String())
			if mapErr != nil {
				sum.Skipped++
				continue
			}
			r, ok := byListener[f.ListenerARN]
			if !ok {
				row, err := st.InsertDiscoveredResource(ctx, db.InsertDiscoveredResourceParams{
					SourceID: src.ID, AccountID: f.AccountID, Region: f.Region, LbArn: f.LBARN, LbName: f.LBName, LbType: f.LBType,
					Scheme: f.Scheme, DnsName: f.DNSName, ListenerArn: f.ListenerARN, Protocol: f.Protocol, Port: f.Port,
					Host: f.Host, HealthPath: f.HealthPath, Tags: tagsJSON(f), State: stateNew,
				})
				if err != nil {
					return sum, err
				}
				r = row
				r.LastSeenAt = now
			} else {
				r = applyFound(r, f, now)
			}
			if err := reconcileOne(ctx, st, mc, src, &r, mapped, now, &monitored, &sum); err != nil {
				return sum, err
			}
		}
	}

	for _, r := range existing {
		// A configured region must have been scanned successfully. A region that
		// was removed from the source is retired once every scanned region
		// succeeded, so a failing scan never retires anything.
		if configured[r.Region] {
			if !okRegions[r.Region] {
				continue
			}
		} else if !allOK {
			continue
		}
		if seen[r.ListenerArn] {
			continue
		}
		if r.State != stateNew && r.State != stateMonitored {
			continue
		}
		if !r.MonitorID.Valid && r.ManagedHash != nil {
			// The user deleted the managed monitor: never bring it back.
			r.State, r.ManagedHash, r.PausedByDiscovery = stateIgnored, nil, false
			if err := st.UpdateDiscoveredResource(ctx, updateParams(r)); err != nil {
				return sum, err
			}
			continue
		}
		r.State = stateVanished
		if r.MonitorID.Valid {
			mon, err := st.GetMonitor(ctx, r.MonitorID.Bytes)
			switch {
			case err != nil && errors.Is(err, pgx.ErrNoRows):
				r.State, r.MonitorID, r.ManagedHash, r.PausedByDiscovery = stateIgnored, pgtype.UUID{}, nil, false
			case err == nil && mon.Status == "active":
				if err := st.SetMonitorStatus(ctx, db.SetMonitorStatusParams{ID: mon.ID, Status: "paused"}); err != nil {
					return sum, err
				}
				r.PausedByDiscovery = true
			case err != nil && !errors.Is(err, pgx.ErrNoRows):
				return sum, err
			}
		}
		if err := st.UpdateDiscoveredResource(ctx, updateParams(r)); err != nil {
			return sum, err
		}
		sum.Vanished++
	}

	// Prune only after a fully successful scan: every configured region
	// succeeded, so a stale row is not the product of a partial listing.
	fullScan := allOK
	for _, region := range src.Regions {
		fullScan = fullScan && okRegions[region]
	}
	if fullScan {
		n, err := st.PruneVanishedDiscoveredResources(ctx, db.PruneVanishedDiscoveredResourcesParams{SourceID: src.ID, Cutoff: now.Add(-VanishedRetention)})
		if err != nil {
			return sum, err
		}
		sum.Pruned = int(n)
	}
	return sum, nil
}

// reconcileOne handles one seen listener whose row r already has fresh facts.
func reconcileOne(ctx context.Context, st Store, mc MonitorCreator, src Source, r *db.DiscoveredResource, m Mapped, now time.Time, monitored *int, sum *Summary) error {
	switch r.State {
	case stateVanished:
		switch {
		case r.MonitorID.Valid:
			r.State = stateMonitored
		case r.ManagedHash != nil:
			// The monitor was deleted by the user: never recreate it.
			r.State, r.ManagedHash, r.PausedByDiscovery = stateIgnored, nil, false
		default:
			r.State = stateNew
		}
	}
	switch r.State {
	case stateMonitored:
		if err := syncMonitor(ctx, st, r, m, sum); err != nil {
			return err
		}
	case stateNew:
		if src.Mode == "auto" {
			if *monitored >= src.MaxMonitors {
				sum.CapReached = true
				sum.NewPending++
				break
			}
			created, relinked, err := createFor(ctx, st, mc, src.ID, *r, m)
			if err != nil {
				sum.CreateErrors++
				sum.NewPending++
				break
			}
			*r = created
			*monitored++
			if relinked {
				sum.Relinked++
			} else {
				sum.Created++
			}
			return nil
		}
		sum.NewPending++
	}
	return st.UpdateDiscoveredResource(ctx, updateParams(*r))
}

// syncMonitor keeps a monitored resource's monitor in line with AWS: resume
// when it returns, follow target changes only while the user has not edited
// the managed fields.
func syncMonitor(ctx context.Context, st Store, r *db.DiscoveredResource, m Mapped, sum *Summary) error {
	if !r.MonitorID.Valid {
		r.State, r.ManagedHash, r.PausedByDiscovery = stateIgnored, nil, false
		return nil
	}
	mon, err := st.GetMonitor(ctx, r.MonitorID.Bytes)
	if errors.Is(err, pgx.ErrNoRows) {
		// The user deleted the monitor: never recreate it silently.
		r.State, r.MonitorID, r.ManagedHash, r.PausedByDiscovery = stateIgnored, pgtype.UUID{}, nil, false
		return nil
	}
	if err != nil {
		return err
	}
	if r.PausedByDiscovery {
		if mon.Status == "paused" {
			if err := st.SetMonitorStatus(ctx, db.SetMonitorStatusParams{ID: mon.ID, Status: "active"}); err != nil {
				return err
			}
			sum.Resumed++
		}
		r.PausedByDiscovery = false
	}
	current := ManagedHash(mon.Name, mon.Type, mon.Target, mon.IntervalSeconds, mon.TimeoutSeconds, mon.Settings)
	if r.ManagedHash != nil && *r.ManagedHash == current && mon.Type == m.Type && current != m.Hash() {
		n, err := st.UpdateMonitorManaged(ctx, db.UpdateMonitorManagedParams{
			ID: mon.ID, Name: m.Name, Target: m.Target, IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds, Settings: m.Settings,
			ExpectedUpdatedAt: mon.UpdatedAt,
		})
		if err != nil {
			return err
		}
		if n > 0 {
			h := m.Hash()
			r.ManagedHash = &h
			sum.Updated++
		}
		// n == 0: the monitor was edited after it was read; the edit wins and
		// the next scan re-evaluates it.
	}
	return nil
}

const maxScanErrorLen = 500

// ScanStatus derives last_scan_status and last_scan_error. The error text is
// built only from fixed, already sanitized parts.
func ScanStatus(results []RegionResult, sum Summary) (status, errText string) {
	var parts []string
	failed := 0
	for _, rr := range results {
		if rr.Err != "" {
			failed++
			parts = append(parts, rr.Region+": "+rr.Err)
		}
	}
	if sum.CapReached {
		parts = append(parts, fmt.Sprintf("max_monitors reached: %d listener(s) not monitored", sum.NewPending))
	}
	if sum.CreateErrors > 0 {
		parts = append(parts, fmt.Sprintf("%d monitor(s) could not be created", sum.CreateErrors))
	}
	switch {
	case len(results) == 0 || failed == len(results):
		status = "error"
	case len(parts) > 0:
		status = "partial"
	default:
		status = "ok"
	}
	errText = strings.Join(parts, "; ")
	if len(errText) > maxScanErrorLen {
		errText = errText[:maxScanErrorLen]
	}
	return status, errText
}

// ImportCreated links a resource to its new monitor.
type ImportCreated struct {
	ResourceID uuid.UUID `json:"resource_id"`
	MonitorID  uuid.UUID `json:"monitor_id"`
}

// ImportSkipped explains why a resource was not imported.
type ImportSkipped struct {
	ResourceID uuid.UUID `json:"resource_id"`
	Reason     string    `json:"reason"`
}

// ImportResult is the outcome of ImportResources.
type ImportResult struct {
	Created []ImportCreated `json:"created"`
	Skipped []ImportSkipped `json:"skipped"`
}

// ImportResources creates monitors for chosen resources (manual mode, or to
// adopt an ignored resource). The per-source max_monitors cap applies.
func ImportResources(ctx context.Context, st Store, mc MonitorCreator, src Source, rows []db.DiscoveredResource) (ImportResult, error) {
	res := ImportResult{Created: []ImportCreated{}, Skipped: []ImportSkipped{}}
	all, err := st.ListDiscoveredResourcesBySource(ctx, src.ID)
	if err != nil {
		return res, err
	}
	monitored := 0
	for _, r := range all {
		if countsTowardCap(r) {
			monitored++
		}
	}
	skip := func(r db.DiscoveredResource, reason string) {
		res.Skipped = append(res.Skipped, ImportSkipped{ResourceID: r.ID, Reason: reason})
	}
	for _, r := range rows {
		switch r.State {
		case stateNew, stateIgnored:
		case stateMonitored:
			skip(r, "already monitored")
			continue
		default:
			skip(r, "load balancer listener no longer exists")
			continue
		}
		if monitored >= src.MaxMonitors {
			skip(r, "max_monitors reached")
			continue
		}
		f := FoundFromRow(r)
		if !src.AllowHostTag {
			f.Host = nil
		}
		m, err := MapMonitor(f, src.Template, src.ID.String())
		if err != nil {
			skip(r, "listener cannot be mapped to a monitor")
			continue
		}
		created, _, err := createFor(ctx, st, mc, src.ID, r, m)
		if err != nil {
			skip(r, "monitor could not be created")
			continue
		}
		monitored++
		res.Created = append(res.Created, ImportCreated{ResourceID: r.ID, MonitorID: created.MonitorID.Bytes})
	}
	return res, nil
}
