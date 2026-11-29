package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/VitaliAndrushkevich/pulse/internal/monitorsvc"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/VitaliAndrushkevich/pulse/internal/tags"
)

type memStore struct {
	res      map[uuid.UUID]db.DiscoveredResource
	monitors map[uuid.UUID]db.Monitor
	tags     map[uuid.UUID][]tags.TagRequest
	updates  []db.UpdateMonitorManagedParams
	statuses []db.SetMonitorStatusParams
	// failLink makes the next "link resource to monitor" update fail.
	failLink bool
	// racyEdit simulates a user edit landing right after GetMonitor.
	racyEdit bool
}

func newMemStore() *memStore {
	return &memStore{res: map[uuid.UUID]db.DiscoveredResource{}, monitors: map[uuid.UUID]db.Monitor{}, tags: map[uuid.UUID][]tags.TagRequest{}}
}

func (m *memStore) ListDiscoveredResourcesBySource(_ context.Context, id uuid.UUID) ([]db.DiscoveredResource, error) {
	var out []db.DiscoveredResource
	for _, r := range m.res {
		if r.SourceID == id {
			out = append(out, r)
		}
	}
	return out, nil
}
func (m *memStore) InsertDiscoveredResource(_ context.Context, p db.InsertDiscoveredResourceParams) (db.DiscoveredResource, error) {
	r := db.DiscoveredResource{
		ID: uuid.New(), SourceID: p.SourceID, AccountID: p.AccountID, Region: p.Region, LbArn: p.LbArn, LbName: p.LbName,
		LbType: p.LbType, Scheme: p.Scheme, DnsName: p.DnsName, ListenerArn: p.ListenerArn, Protocol: p.Protocol, Port: p.Port,
		Host: p.Host, HealthPath: p.HealthPath, Tags: p.Tags, State: p.State, MonitorID: p.MonitorID, ManagedHash: p.ManagedHash,
		PausedByDiscovery: p.PausedByDiscovery,
	}
	m.res[r.ID] = r
	return r, nil
}
func (m *memStore) UpdateDiscoveredResource(_ context.Context, p db.UpdateDiscoveredResourceParams) error {
	if m.failLink && p.State == "monitored" && p.MonitorID.Valid {
		m.failLink = false
		return errors.New("db down")
	}
	r := m.res[p.ID]
	r.LbName, r.LbType, r.Scheme, r.DnsName, r.Protocol, r.Port = p.LbName, p.LbType, p.Scheme, p.DnsName, p.Protocol, p.Port
	r.Host, r.HealthPath, r.Tags, r.State, r.MonitorID, r.ManagedHash, r.PausedByDiscovery = p.Host, p.HealthPath, p.Tags, p.State, p.MonitorID, p.ManagedHash, p.PausedByDiscovery
	r.LastSeenAt = p.LastSeenAt
	m.res[p.ID] = r
	return nil
}
func (m *memStore) GetMonitor(_ context.Context, id uuid.UUID) (db.Monitor, error) {
	mon, ok := m.monitors[id]
	if !ok {
		return db.Monitor{}, pgx.ErrNoRows
	}
	if m.racyEdit {
		edited := mon
		edited.UpdatedAt = mon.UpdatedAt.Add(time.Second)
		m.monitors[id] = edited
	}
	return mon, nil
}
func (m *memStore) FindDiscoveryMonitor(_ context.Context, p db.FindDiscoveryMonitorParams) (db.Monitor, error) {
	for id, mon := range m.monitors {
		var src, lis bool
		for _, tg := range m.tags[id] {
			src = src || (tg.Key == "aws_discovery_source" && tg.Value == p.SourceID)
			lis = lis || (tg.Key == "aws_discovery_listener" && tg.Value == p.ListenerID)
		}
		if src && lis {
			return mon, nil
		}
	}
	return db.Monitor{}, pgx.ErrNoRows
}
func (m *memStore) UpdateMonitorManaged(_ context.Context, p db.UpdateMonitorManagedParams) (int64, error) {
	if !m.monitors[p.ID].UpdatedAt.Equal(p.ExpectedUpdatedAt) {
		return 0, nil
	}
	m.updates = append(m.updates, p)
	mon := m.monitors[p.ID]
	mon.Name, mon.Target, mon.IntervalSeconds, mon.TimeoutSeconds, mon.Settings = p.Name, p.Target, p.IntervalSeconds, p.TimeoutSeconds, p.Settings
	m.monitors[p.ID] = mon
	return 1, nil
}

// PruneVanishedDiscoveredResources mirrors the SQL predicate of the real query.
func (m *memStore) PruneVanishedDiscoveredResources(_ context.Context, p db.PruneVanishedDiscoveredResourcesParams) (int64, error) {
	var n int64
	for id, r := range m.res {
		if r.SourceID == p.SourceID && r.State == "vanished" && !r.MonitorID.Valid && r.ManagedHash == nil && r.LastSeenAt.Before(p.Cutoff) {
			delete(m.res, id)
			n++
		}
	}
	return n, nil
}
func (m *memStore) SetMonitorStatus(_ context.Context, p db.SetMonitorStatusParams) error {
	m.statuses = append(m.statuses, p)
	mon := m.monitors[p.ID]
	mon.Status = p.Status
	m.monitors[p.ID] = mon
	return nil
}

type memCreator struct {
	store   *memStore
	created []monitorsvc.Input
	fail    bool
}

func (c *memCreator) Create(_ context.Context, in monitorsvc.Input) (monitorsvc.Result, error) {
	if c.fail {
		return monitorsvc.Result{}, errors.New("db down")
	}
	c.created = append(c.created, in)
	mon := db.Monitor{ID: uuid.New(), Name: in.Name, Type: in.Type, Target: in.Target, IntervalSeconds: in.IntervalSeconds,
		TimeoutSeconds: in.TimeoutSeconds, Status: in.Status, Settings: in.Settings}
	c.store.monitors[mon.ID] = mon
	c.store.tags[mon.ID] = in.Tags
	return monitorsvc.Result{Monitor: mon}, nil
}

func testSource(t *testing.T, mode string, max int) Source {
	tpl, _ := ParseTemplate(nil)
	return Source{
		ID: uuid.New(), Name: "prod", Mode: mode, Regions: []string{"eu-west-1", "us-east-1"}, MaxMonitors: max, Template: tpl,
	}
}

func foundHTTP(name, listener, region string) Found {
	f := alb("HTTP", 80)
	f.LBName, f.ListenerARN, f.Region = name, listener, region
	f.DNSName = name + ".elb.example.amazonaws.com"
	return f
}

func okRegion(region string, f ...Found) RegionResult { return RegionResult{Region: region, Found: f} }

func run(t *testing.T, st *memStore, cr *memCreator, src Source, rr ...RegionResult) Summary {
	t.Helper()
	sum, err := Reconcile(context.Background(), st, cr, src, rr, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func only(t *testing.T, st *memStore) db.DiscoveredResource {
	t.Helper()
	if len(st.res) != 1 {
		t.Fatalf("resources = %d", len(st.res))
	}
	for _, r := range st.res {
		return r
	}
	return db.DiscoveredResource{}
}

func TestAutoModeCreatesOrdinaryMonitors(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	sum := run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")))
	r := only(t, st)
	if r.State != "monitored" || !r.MonitorID.Valid || r.ManagedHash == nil || sum.Created != 1 {
		t.Fatalf("%+v %+v", r, sum)
	}
	in := cr.created[0]
	if in.Status != "active" || in.Type != "http" || in.RetentionDays != 30 || len(in.Tags) < 4 {
		t.Fatalf("%+v", in)
	}
	foundSource := false
	for _, tg := range in.Tags {
		if tg.Key == "aws_discovery_source" && tg.Value == src.ID.String() {
			foundSource = true
		}
	}
	if !foundSource {
		t.Fatal("missing source tag")
	}
}

func TestManualModeLeavesResourcesNew(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	sum := run(t, st, cr, testSource(t, "manual", 10), okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")))
	if r := only(t, st); r.State != "new" || r.MonitorID.Valid {
		t.Fatalf("%+v", r)
	}
	if len(cr.created) != 0 || sum.Created != 0 || sum.NewPending != 1 {
		t.Fatalf("%+v", sum)
	}
}

func TestAutoModeHonoursMaxMonitors(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	sum := run(t, st, cr, testSource(t, "auto", 2), okRegion("eu-west-1",
		foundHTTP("a", "L1", "eu-west-1"), foundHTTP("b", "L2", "eu-west-1"), foundHTTP("c", "L3", "eu-west-1")))
	if len(cr.created) != 2 || !sum.CapReached {
		t.Fatalf("created=%d %+v", len(cr.created), sum)
	}
	states := map[string]int{}
	for _, r := range st.res {
		states[r.State]++
	}
	if states["monitored"] != 2 || states["new"] != 1 {
		t.Fatalf("%v", states)
	}
}

func TestCapCountsExistingMonitoredResources(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 1)
	run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")))
	sum := run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1"), foundHTTP("b", "L2", "eu-west-1")))
	if len(cr.created) != 1 || !sum.CapReached {
		t.Fatalf("created=%d %+v", len(cr.created), sum)
	}
}

func TestSeenAgainUpdatesManagedMonitorWhenUntouched(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	// unchanged: no update
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if len(st.updates) != 0 {
		t.Fatalf("spurious updates: %+v", st.updates)
	}
	// health path changes in AWS: managed monitor follows
	hp := "/new"
	f.HealthPath = &hp
	sum := run(t, st, cr, src, okRegion("eu-west-1", f))
	if len(st.updates) != 1 || !strings.HasSuffix(st.updates[0].Target, "/new") || sum.Updated != 1 {
		t.Fatalf("%+v %+v", st.updates, sum)
	}
	r := only(t, st)
	want := ManagedHash(st.updates[0].Name, "http", st.updates[0].Target, st.updates[0].IntervalSeconds, st.updates[0].TimeoutSeconds, st.updates[0].Settings)
	if *r.ManagedHash != want {
		t.Fatal("managed hash not refreshed")
	}
}

func TestUserEditsWin(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	r := only(t, st)
	mon := st.monitors[r.MonitorID.Bytes]
	mon.Target = "https://user-edited.example.com/"
	st.monitors[r.MonitorID.Bytes] = mon
	hp := "/changed"
	f.HealthPath = &hp
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if len(st.updates) != 0 {
		t.Fatalf("user-edited monitor was overwritten: %+v", st.updates)
	}
	if st.monitors[r.MonitorID.Bytes].Target != "https://user-edited.example.com/" {
		t.Fatal("target changed")
	}
}

func TestVanishedPausesMonitorAndReturnResumes(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	id := only(t, st).MonitorID.Bytes

	sum := run(t, st, cr, src, okRegion("eu-west-1"))
	r := only(t, st)
	if r.State != "vanished" || !r.PausedByDiscovery || st.monitors[id].Status != "paused" || sum.Vanished != 1 {
		t.Fatalf("%+v %+v", r, sum)
	}
	if _, ok := st.monitors[id]; !ok {
		t.Fatal("monitor deleted")
	}

	sum = run(t, st, cr, src, okRegion("eu-west-1", f))
	r = only(t, st)
	if r.State != "monitored" || r.PausedByDiscovery || st.monitors[id].Status != "active" || sum.Resumed != 1 {
		t.Fatalf("%+v %+v mon=%s", r, sum, st.monitors[id].Status)
	}
	if len(cr.created) != 1 {
		t.Fatal("must not create a second monitor")
	}
}

func TestReturnDoesNotResumeUserPausedMonitor(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	id := only(t, st).MonitorID.Bytes
	mon := st.monitors[id]
	mon.Status = "paused" // user paused it
	st.monitors[id] = mon

	run(t, st, cr, src, okRegion("eu-west-1")) // vanishes
	if r := only(t, st); r.PausedByDiscovery {
		t.Fatal("discovery must not claim a monitor the user paused")
	}
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if st.monitors[id].Status != "paused" {
		t.Fatal("user-paused monitor was resumed")
	}
}

func TestFailedRegionNeverMarksVanished(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")), okRegion("us-east-1", foundHTTP("b", "L2", "us-east-1")))
	if len(st.res) != 2 {
		t.Fatal("setup")
	}
	// us-east-1 fails, eu-west-1 empty: only eu-west-1 resource vanishes.
	run(t, st, cr, src, okRegion("eu-west-1"), RegionResult{Region: "us-east-1", Err: "AWS error: AccessDenied"})
	for _, r := range st.res {
		switch r.Region {
		case "us-east-1":
			if r.State != "monitored" || r.PausedByDiscovery {
				t.Fatalf("us-east-1 resource touched: %+v", r)
			}
		case "eu-west-1":
			if r.State != "vanished" {
				t.Fatalf("eu-west-1 resource: %+v", r)
			}
		}
	}
}

func TestDeletedMonitorIsNotRecreated(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	r := only(t, st)
	delete(st.monitors, r.MonitorID.Bytes)
	r.MonitorID = pgtype.UUID{} // FK ON DELETE SET NULL
	st.res[r.ID] = r
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if got := only(t, st); got.State != "ignored" || len(cr.created) != 1 {
		t.Fatalf("%+v created=%d", got, len(cr.created))
	}
	// and a dangling monitor_id (race) behaves the same
	r = only(t, st)
	r.State, r.MonitorID = "monitored", pgtype.UUID{Bytes: uuid.New(), Valid: true}
	st.res[r.ID] = r
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if got := only(t, st); got.State != "ignored" || got.MonitorID.Valid {
		t.Fatalf("%+v", got)
	}
}

func TestIgnoredResourcesStayIgnored(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1"))
	r, _ := st.InsertDiscoveredResource(context.Background(), db.InsertDiscoveredResourceParams{
		SourceID: src.ID, Region: "eu-west-1", ListenerArn: "L1", State: "ignored", Tags: json.RawMessage(`{}`),
	})
	_ = r
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if got := only(t, st); got.State != "ignored" || len(cr.created) != 0 {
		t.Fatalf("%+v", got)
	}
	run(t, st, cr, src, okRegion("eu-west-1")) // vanishing must not change ignored
	if got := only(t, st); got.State != "ignored" {
		t.Fatalf("%+v", got)
	}
}

func TestVanishedWithoutMonitorReturnsAsNewAndAutoCreates(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	f := foundHTTP("a", "L1", "eu-west-1")
	manual := testSource(t, "manual", 10)
	run(t, st, cr, manual, okRegion("eu-west-1", f))
	run(t, st, cr, manual, okRegion("eu-west-1"))
	if got := only(t, st); got.State != "vanished" {
		t.Fatalf("%+v", got)
	}
	run(t, st, cr, manual, okRegion("eu-west-1", f))
	if got := only(t, st); got.State != "new" {
		t.Fatalf("%+v", got)
	}
	auto := manual
	auto.Mode = "auto"
	run(t, st, cr, auto, okRegion("eu-west-1", f))
	if got := only(t, st); got.State != "monitored" || !got.MonitorID.Valid {
		t.Fatalf("%+v", got)
	}
}

func TestMonitorCreateFailureLeavesResourceNewAndIsReported(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st, fail: true}
	sum := run(t, st, cr, testSource(t, "auto", 10), okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")))
	if got := only(t, st); got.State != "new" || got.MonitorID.Valid {
		t.Fatalf("%+v", got)
	}
	if sum.CreateErrors != 1 {
		t.Fatalf("%+v", sum)
	}
}

func TestUnmappableListenersAreSkipped(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	f := foundHTTP("a", "L1", "eu-west-1")
	f.Port = 0
	sum := run(t, st, cr, testSource(t, "auto", 10), okRegion("eu-west-1", f))
	if len(st.res) != 0 || sum.Skipped != 1 {
		t.Fatalf("%+v", sum)
	}
}

func TestScanStatus(t *testing.T) {
	ok := []RegionResult{{Region: "a"}, {Region: "b"}}
	if s, e := ScanStatus(ok, Summary{}); s != "ok" || e != "" {
		t.Fatal(s, e)
	}
	mixed := []RegionResult{{Region: "a"}, {Region: "b", Err: "AWS error: AccessDenied"}}
	s, e := ScanStatus(mixed, Summary{})
	if s != "partial" || !strings.Contains(e, "b") || !strings.Contains(e, "AccessDenied") {
		t.Fatal(s, e)
	}
	all := []RegionResult{{Region: "a", Err: "AWS request failed"}}
	if s, _ := ScanStatus(all, Summary{}); s != "error" {
		t.Fatal(s)
	}
	if s, e := ScanStatus(ok, Summary{CapReached: true, NewPending: 3}); s != "partial" || !strings.Contains(e, "max_monitors") {
		t.Fatal(s, e)
	}
	if s, e := ScanStatus(ok, Summary{CreateErrors: 1}); s != "partial" || e == "" {
		t.Fatal(s, e)
	}
	long := make([]RegionResult, 0)
	for i := 0; i < 20; i++ {
		long = append(long, RegionResult{Region: "us-east-1", Err: strings.Repeat("x", 100)})
	}
	if _, e := ScanStatus(long, Summary{}); len(e) > 500 {
		t.Fatal(len(e))
	}
}

func TestImportCreatesMonitorsWithinCap(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "manual", 1)
	run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1"), foundHTTP("b", "L2", "eu-west-1")))
	var rows []db.DiscoveredResource
	for _, r := range st.res {
		rows = append(rows, r)
	}
	res, err := ImportResources(context.Background(), st, cr, src, rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 1 || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0].Reason, "max_monitors") {
		t.Fatalf("%+v", res)
	}
	monitored := 0
	for _, r := range st.res {
		if r.State == "monitored" && r.MonitorID.Valid && r.ManagedHash != nil {
			monitored++
		}
	}
	if monitored != 1 {
		t.Fatal("state not persisted")
	}
}

func TestImportSkipsMonitoredAndAcceptsIgnoredAndVanishedWithoutMonitor(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "manual", 10)
	mk := func(state string) db.DiscoveredResource {
		r, _ := st.InsertDiscoveredResource(context.Background(), db.InsertDiscoveredResourceParams{
			SourceID: src.ID, AccountID: "1", Region: "eu-west-1", LbArn: "arn", LbName: "n-" + state, LbType: "application", Scheme: "internet-facing",
			DnsName: "x.example.com", ListenerArn: "L-" + state, Protocol: "HTTP", Port: 80, State: state, Tags: json.RawMessage(`{}`),
		})
		return r
	}
	mon := mk("monitored")
	ign := mk("ignored")
	res, err := ImportResources(context.Background(), st, cr, src, []db.DiscoveredResource{mon, ign})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 1 || res.Created[0].ResourceID != ign.ID || len(res.Skipped) != 1 {
		t.Fatalf("%+v", res)
	}
}
