package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/VitaliAndrushkevich/pulse/internal/monitor"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/VitaliAndrushkevich/pulse/internal/target"
)

// M1: a monitor the user deleted must never be recreated, also when its
// listener vanished and returned afterwards.
func TestDeletedMonitorOfVanishedListenerIsNeverRecreated(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	r := only(t, st)
	delete(st.monitors, r.MonitorID.Bytes)
	r.MonitorID = pgtype.UUID{} // FK ON DELETE SET NULL
	st.res[r.ID] = r

	run(t, st, cr, src, okRegion("eu-west-1")) // listener vanishes
	if got := only(t, st); got.State != "ignored" {
		t.Fatalf("vanish of a deleted monitor must end ignored, got %+v", got)
	}
	run(t, st, cr, src, okRegion("eu-west-1", f)) // and returns
	if got := only(t, st); got.State != "ignored" || len(cr.created) != 1 {
		t.Fatalf("%+v created=%d", got, len(cr.created))
	}

	// A row that is already vanished with the monitor gone behaves the same.
	r = only(t, st)
	h := "deadbeef"
	r.State, r.ManagedHash = "vanished", &h
	st.res[r.ID] = r
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if got := only(t, st); got.State != "ignored" || len(cr.created) != 1 {
		t.Fatalf("%+v created=%d", got, len(cr.created))
	}
}

// M3: hitting a page cap with a marker still set must fail the region.
type endlessELB struct{ fakeELB }

func (e *endlessELB) DescribeLoadBalancers(_ context.Context, in *elbv2.DescribeLoadBalancersInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeLoadBalancersOutput, error) {
	return &elbv2.DescribeLoadBalancersOutput{
		LoadBalancers: []types.LoadBalancer{{LoadBalancerArn: aws.String("arn:aws:elasticloadbalancing:eu-west-1:123456789012:loadbalancer/app/x/1"), Type: types.LoadBalancerTypeEnumApplication, Scheme: types.LoadBalancerSchemeEnumInternetFacing}},
		NextMarker:    aws.String("more"),
	}, nil
}

type endlessListenersELB struct{ fakeELB }

func (e *endlessListenersELB) DescribeListeners(_ context.Context, in *elbv2.DescribeListenersInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeListenersOutput, error) {
	return &elbv2.DescribeListenersOutput{NextMarker: aws.String("more")}, nil
}

func TestScanFailsWhenLoadBalancerPageCapIsHit(t *testing.T) {
	api := &endlessELB{fakeELB{lbs: []fakeLB{newLB("app", "a", "internet-facing", nil)}}}
	got, err := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
	if err == nil || got != nil {
		t.Fatalf("truncated scan must fail: %v %v", got, err)
	}
	if err.Error() != "too many load balancers" {
		t.Fatalf("error text: %q", err)
	}
}

func TestScanFailsWhenListenerPageCapIsHit(t *testing.T) {
	api := &endlessListenersELB{fakeELB{lbs: []fakeLB{newLB("app", "a", "internet-facing", nil)}}}
	got, err := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
	if err == nil || got != nil {
		t.Fatalf("truncated scan must fail: %v %v", got, err)
	}
	if err.Error() != "too many listeners" {
		t.Fatalf("error text: %q", err)
	}
}

func TestScanExactlyAtPageCapStillSucceeds(t *testing.T) {
	lbs := make([]fakeLB, 0, maxLBPages)
	for i := 0; i < maxLBPages; i++ {
		lbs = append(lbs, newLB("app", fmt.Sprintf("lb%d", i), "internet-facing", nil))
	}
	api := &fakeELB{lbs: lbs, pageSize: 1}
	if _, err := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`)); err != nil {
		t.Fatalf("a scan that ends exactly at the cap is complete: %v", err)
	}
}

// Regions removed from the source: their resources vanish on the next
// successful scan, but never while another region failed.
func TestResourcesOfRemovedRegionsVanishOnSuccessfulScan(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")))
	id := only(t, st).MonitorID.Bytes
	src.Regions = []string{"us-east-1"}

	run(t, st, cr, src, RegionResult{Region: "us-east-1", Err: "AWS request failed"})
	if r := only(t, st); r.State != "monitored" {
		t.Fatalf("a failed scan must not vanish anything: %+v", r)
	}
	run(t, st, cr, src, okRegion("us-east-1"))
	r := only(t, st)
	if r.State != "vanished" || !r.PausedByDiscovery || st.monitors[id].Status != "paused" {
		t.Fatalf("%+v mon=%s", r, st.monitors[id].Status)
	}
}

// Monitors paused by vanishing still count toward max_monitors.
func TestPausedByDiscoveryCountsTowardMaxMonitors(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 1)
	run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")))
	run(t, st, cr, src, okRegion("eu-west-1")) // a vanishes, monitor paused
	sum := run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("b", "L2", "eu-west-1")))
	if len(cr.created) != 1 || !sum.CapReached {
		t.Fatalf("created=%d %+v", len(cr.created), sum)
	}
}

// Everything discovery maps must be accepted by the same normalization and
// settings parsing the monitor API and checkers use.
func TestMappedMonitorsPassNormalizationAndSettingsValidation(t *testing.T) {
	tpl := mustTpl(t, `{"expected_statuses":[200,204],"skip_tls_verify":true,"follow_redirects":true,"use_target_group_health_path":true,"http_path":"/status"}`)
	var cases []Found
	for _, proto := range []string{"HTTP", "HTTPS"} {
		for _, port := range []int32{80, 443, 8080} {
			f := alb(proto, port)
			f.HealthPath = aws.String("/healthz?x=1")
			cases = append(cases, f)
			g := alb(proto, port)
			g.Host = aws.String("app.example.com")
			cases = append(cases, g)
		}
	}
	for _, proto := range []string{"TCP", "TLS", "UDP", "TCP_UDP"} {
		f := alb(proto, 5432)
		f.LBType = "network"
		cases = append(cases, f)
	}
	for _, f := range cases {
		m, err := MapMonitor(f, tpl, "11111111-1111-1111-1111-111111111111")
		if err != nil {
			t.Fatalf("%s:%d: %v", f.Protocol, f.Port, err)
		}
		norm, err := target.Normalize(m.Type, m.Target)
		if err != nil || norm != m.Target {
			t.Fatalf("%s %q normalizes to %q (%v)", m.Type, m.Target, norm, err)
		}
		dec := json.NewDecoder(strings.NewReader(string(m.Settings)))
		dec.DisallowUnknownFields()
		var s monitor.HTTPSettings
		if err := dec.Decode(&s); err != nil {
			t.Fatalf("settings %s: %v", m.Settings, err)
		}
		if m.IntervalSeconds < 1 || m.TimeoutSeconds < 1 || m.TimeoutSeconds > m.IntervalSeconds {
			t.Fatalf("interval/timeout %d/%d", m.IntervalSeconds, m.TimeoutSeconds)
		}
		if err := validateMappedTags(m.Tags); err != nil {
			t.Fatal(err)
		}
	}
}

// M2: pulse:host is honoured only when the source opts in.
func TestHostTagIgnoredUnlessSourceAllowsIt(t *testing.T) {
	mk := func() *fakeELB {
		return &fakeELB{lbs: []fakeLB{newLB("app", "a", "internet-facing", map[string]string{"pulse:host": "app.example.com"},
			lst("ok", types.ProtocolEnumHttp, 80, fwd("tg-ok")))}}
	}
	cfg := cfgFor(t, `{}`)
	got, err := ScanRegion(context.Background(), mk(), "eu-west-1", cfg)
	if err != nil || len(got) != 1 || got[0].Host != nil {
		t.Fatalf("host tag must be ignored by default: %v %+v", err, got)
	}
	cfg.AllowHostTag = true
	got, err = ScanRegion(context.Background(), mk(), "eu-west-1", cfg)
	if err != nil || len(got) != 1 || got[0].Host == nil || *got[0].Host != "app.example.com" {
		t.Fatalf("host tag must be used when allowed: %v %+v", err, got)
	}
	bad := mk()
	bad.lbs[0].tags = []types.Tag{{Key: aws.String("pulse:host"), Value: aws.String("localhost")}}
	got, _ = ScanRegion(context.Background(), bad, "eu-west-1", cfg)
	if len(got) != 1 || got[0].Host != nil {
		t.Fatalf("unsafe host must be rejected even when allowed: %+v", got)
	}
}

func TestStoredHostIsNotUsedWhenSourceDisallowsHostTag(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	f.Host = aws.String("app.example.com")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	if len(cr.created) != 1 || strings.Contains(cr.created[0].Target, "app.example.com") {
		t.Fatalf("host used although not allowed: %+v", cr.created)
	}
	src.AllowHostTag = true
	st2 := newMemStore()
	cr2 := &memCreator{store: st2}
	run(t, st2, cr2, src, okRegion("eu-west-1", f))
	if len(cr2.created) != 1 || !strings.Contains(cr2.created[0].Target, "app.example.com") {
		t.Fatalf("host not used although allowed: %+v", cr2.created)
	}
}

// M4a: a failed link after Create must not lead to a second monitor.
func TestFailedLinkIsRelinkedNotDuplicated(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	st.failLink = true
	sum := run(t, st, cr, src, okRegion("eu-west-1", f))
	if len(cr.created) != 1 || sum.CreateErrors != 1 {
		t.Fatalf("created=%d %+v", len(cr.created), sum)
	}
	if r := only(t, st); r.MonitorID.Valid {
		t.Fatalf("link unexpectedly stored: %+v", r)
	}
	sum = run(t, st, cr, src, okRegion("eu-west-1", f))
	r := only(t, st)
	if len(cr.created) != 1 || len(st.monitors) != 1 {
		t.Fatalf("duplicate monitor: created=%d monitors=%d", len(cr.created), len(st.monitors))
	}
	if r.State != "monitored" || !r.MonitorID.Valid || r.ManagedHash == nil || sum.Relinked != 1 {
		t.Fatalf("%+v %+v", r, sum)
	}
}

func TestMonitorsCarryStableListenerIdentityTag(t *testing.T) {
	a := ListenerTag("arn:aws:elasticloadbalancing:eu-west-1:123456789012:listener/app/web/abc/def")
	b := ListenerTag("arn:aws:elasticloadbalancing:eu-west-1:123456789012:listener/app/web/abc/xyz")
	if a == "" || a == b || len(a) > 32 || a != ListenerTag("arn:aws:elasticloadbalancing:eu-west-1:123456789012:listener/app/web/abc/def") {
		t.Fatalf("%q %q", a, b)
	}
	m, err := MapMonitor(alb("HTTP", 80), mustTpl(t, `{}`), "s")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tg := range m.Tags {
		if tg.Key == "aws_discovery_listener" && tg.Value == ListenerTag("arn:l/1") {
			found = true
		}
	}
	if !found {
		t.Fatalf("tags: %+v", m.Tags)
	}
}

func TestImportRelinksExistingMonitorInsteadOfDuplicating(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "manual", 10)
	run(t, st, cr, src, okRegion("eu-west-1", foundHTTP("a", "L1", "eu-west-1")))
	r := only(t, st)
	st.failLink = true
	res, err := ImportResources(context.Background(), st, cr, src, []db.DiscoveredResource{r})
	if err != nil || len(res.Created) != 0 || len(cr.created) != 1 {
		t.Fatalf("%+v %v created=%d", res, err, len(cr.created))
	}
	res, err = ImportResources(context.Background(), st, cr, src, []db.DiscoveredResource{only(t, st)})
	if err != nil || len(res.Created) != 1 || len(cr.created) != 1 || len(st.monitors) != 1 {
		t.Fatalf("%+v %v created=%d monitors=%d", res, err, len(cr.created), len(st.monitors))
	}
}

// LOW: the managed update must not overwrite a concurrent user edit.
func TestManagedUpdateDoesNotOverwriteConcurrentEdit(t *testing.T) {
	st := newMemStore()
	cr := &memCreator{store: st}
	src := testSource(t, "auto", 10)
	f := foundHTTP("a", "L1", "eu-west-1")
	run(t, st, cr, src, okRegion("eu-west-1", f))
	before := *only(t, st).ManagedHash
	hp := "/new"
	f.HealthPath = &hp
	st.racyEdit = true
	sum := run(t, st, cr, src, okRegion("eu-west-1", f))
	r := only(t, st)
	if len(st.updates) != 0 || sum.Updated != 0 || *r.ManagedHash != before {
		t.Fatalf("overwrote a concurrent edit: %+v %+v", st.updates, sum)
	}
}

// LOW: a manual scan must not claim a lease while every worker is busy.
func TestTriggerWithoutFreeWorkerDoesNotClaimLease(t *testing.T) {
	st := newSvcStore()
	a := addSource(st, "manual", "eu-west-1")
	b := addSource(st, "manual", "eu-west-1")
	markScanned(st, a.ID, b.ID) // not due: only manual triggers run
	var cur, max int32
	release := make(chan struct{})
	svc := newService(st, &memCreator{store: st.memStore}, nil)
	svc.NewELB = func(aws.Config) ELBAPI { return &gateELB{cur: &cur, max: &max, release: release} }
	r := NewRunner(svc, st, 1, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitRunning(t, r)

	if err := r.Trigger(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Trigger(ctx, b.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("second trigger while the only worker is busy: %v", err)
	}
	st.mu.Lock()
	lockedB := st.locked[b.ID]
	st.mu.Unlock()
	if lockedB {
		t.Fatal("lease claimed although no worker is free")
	}
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for len(st.finishedFor(a.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// the slot is free again
	deadline = time.Now().Add(2 * time.Second)
	for {
		err := r.Trigger(ctx, b.ID)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			t.Fatalf("trigger after the worker freed up: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type panicELB struct{ fakeELB }

func (*panicELB) DescribeLoadBalancers(context.Context, *elbv2.DescribeLoadBalancersInput, ...func(*elbv2.Options)) (*elbv2.DescribeLoadBalancersOutput, error) {
	panic("boom: arn:aws:secret")
}

// LOW: a panic inside a scan must not crash the process and must free the lease.
func TestScanPanicIsRecoveredAndLeaseReleased(t *testing.T) {
	st := newSvcStore()
	row := addSource(st, "manual", "eu-west-1")
	markScanned(st, row.ID)
	svc := newService(st, &memCreator{store: st.memStore}, nil)
	svc.NewELB = func(aws.Config) ELBAPI { return &panicELB{} }
	r := NewRunner(svc, st, 1, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitRunning(t, r)

	if err := r.Trigger(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(st.finishedFor(row.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	fin := st.finishedFor(row.ID)
	if len(fin) == 0 {
		t.Fatal("panicking scan never recorded a result")
	}
	last := fin[len(fin)-1]
	if last.LastScanStatus == nil || *last.LastScanStatus != "error" || last.LastScanError == nil || strings.Contains(*last.LastScanError, "boom") || strings.Contains(*last.LastScanError, "secret") {
		t.Fatalf("recorded result: %+v", last)
	}
	st.mu.Lock()
	locked := st.locked[row.ID]
	st.mu.Unlock()
	if locked {
		t.Fatal("lease still held after a panic")
	}
	// the worker slot is usable again
	deadline = time.Now().Add(2 * time.Second)
	for {
		err := r.Trigger(ctx, row.ID)
		if err == nil {
			return
		}
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			t.Fatalf("worker slot leaked after a panic: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func markScanned(st *svcStore, ids ...uuid.UUID) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, id := range ids {
		row := st.sources[id]
		row.LastScanAt.Valid = true
		st.sources[id] = row
	}
}
