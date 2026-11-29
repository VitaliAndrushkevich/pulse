package discovery

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	"github.com/VitaliAndrushkevich/pulse/internal/awscreds/awsfake"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

// svcStore wraps memStore with source bookkeeping.
type svcStore struct {
	*memStore
	mu       sync.Mutex
	sources  map[uuid.UUID]db.DiscoverySource
	locked   map[uuid.UUID]bool
	finished []db.FinishDiscoveryScanParams
	released []uuid.UUID
}

func newSvcStore() *svcStore {
	return &svcStore{memStore: newMemStore(), sources: map[uuid.UUID]db.DiscoverySource{}, locked: map[uuid.UUID]bool{}}
}

func (s *svcStore) ClaimDueDiscoverySources(_ context.Context, p db.ClaimDueDiscoverySourcesParams) ([]db.DiscoverySource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []db.DiscoverySource
	for id, row := range s.sources {
		if int32(len(out)) >= p.MaxSources {
			break
		}
		if row.Enabled && !s.locked[id] && !row.LastScanAt.Valid {
			s.locked[id] = true
			out = append(out, row)
		}
	}
	return out, nil
}

func (s *svcStore) ClaimDiscoverySource(_ context.Context, p db.ClaimDiscoverySourceParams) (db.DiscoverySource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.sources[p.ID]
	if !ok || s.locked[p.ID] {
		return db.DiscoverySource{}, pgx.ErrNoRows
	}
	s.locked[p.ID] = true
	return row, nil
}

func (s *svcStore) GetDiscoverySource(_ context.Context, id uuid.UUID) (db.DiscoverySource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.sources[id]
	if !ok {
		return db.DiscoverySource{}, pgx.ErrNoRows
	}
	return row, nil
}

func (s *svcStore) FinishDiscoveryScan(_ context.Context, p db.FinishDiscoveryScanParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = append(s.finished, p)
	s.locked[p.ID] = false
	row := s.sources[p.ID]
	row.LastScanAt.Valid = true
	s.sources[p.ID] = row
	return nil
}

func (s *svcStore) ReleaseDiscoveryScanLease(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.released = append(s.released, id)
	s.locked[id] = false
	return nil
}

func (s *svcStore) CountDiscoveredResourcesByState(context.Context) ([]db.CountDiscoveredResourcesByStateRow, error) {
	return nil, nil
}

func (s *svcStore) finishedFor(id uuid.UUID) []db.FinishDiscoveryScanParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []db.FinishDiscoveryScanParams
	for _, f := range s.finished {
		if f.ID == id {
			out = append(out, f)
		}
	}
	return out
}

func addSource(st *svcStore, mode string, regions ...string) db.DiscoverySource {
	row := db.DiscoverySource{
		ID: uuid.New(), Name: "src", Enabled: true, Mode: mode, AwsCredentialID: uuid.New(), Regions: regions,
		LbTypes: []string{"application", "network"}, Schemes: []string{"internet-facing"},
		IncludeTags: []byte(`[]`), ExcludeTags: []byte(`[]`), ScanIntervalSeconds: 3600, MaxMonitors: 10, MonitorTemplate: []byte(`{}`),
	}
	st.sources[row.ID] = row
	return row
}

func newService(st *svcStore, cr *memCreator, perRegion map[string]*fakeELB) *Service {
	return &Service{
		Store:   st,
		Creator: cr,
		Builder: ConfigBuilder{Resolver: testResolver(awsfake.KeyID("AKIA", "WXYZ"), awsfake.Secret("a"))},
		Decrypt: func(b []byte) ([]byte, error) { return b, nil },
		NewELB: func(cfg aws.Config) ELBAPI {
			if f, ok := perRegion[cfg.Region]; ok {
				return f
			}
			return &fakeELB{}
		},
		ScanTimeout: 2 * time.Second,
	}
}

func TestScanSourceEndToEndAutoMode(t *testing.T) {
	st := newSvcStore()
	cr := &memCreator{store: st.memStore}
	row := addSource(st, "auto", "eu-west-1")
	svc := newService(st, cr, map[string]*fakeELB{"eu-west-1": {lbs: []fakeLB{
		newLB("app", "web", "internet-facing", nil, lst("l1", "HTTPS", 443, fwd("tg"))),
	}}})
	svc.ScanSource(context.Background(), row)
	fin := st.finishedFor(row.ID)
	if len(fin) != 1 || *fin[0].LastScanStatus != "ok" || fin[0].LastScanError != nil {
		t.Fatalf("%+v", fin)
	}
	if len(cr.created) != 1 {
		t.Fatalf("created %d", len(cr.created))
	}
}

func TestScanSourcePartialOnRegionFailureWithSanitizedError(t *testing.T) {
	st := newSvcStore()
	cr := &memCreator{store: st.memStore}
	row := addSource(st, "manual", "eu-west-1", "us-east-1")
	leak := "leaky-raw-aws-message"
	svc := newService(st, cr, map[string]*fakeELB{
		"eu-west-1": {lbs: []fakeLB{newLB("app", "web", "internet-facing", nil, lst("l1", "HTTP", 80, fwd("tg")))}},
		"us-east-1": {failDescribe: &fakeAPIError{code: "AccessDenied", msg: leak}},
	})
	svc.ScanSource(context.Background(), row)
	fin := st.finishedFor(row.ID)
	if len(fin) != 1 || *fin[0].LastScanStatus != "partial" {
		t.Fatalf("%+v", fin)
	}
	msg := *fin[0].LastScanError
	if !strings.Contains(msg, "us-east-1") || !strings.Contains(msg, "AccessDenied") || strings.Contains(msg, leak) {
		t.Fatalf("error text: %q", msg)
	}
}

func TestScanSourceCredentialFailureIsFixedText(t *testing.T) {
	st := newSvcStore()
	cr := &memCreator{store: st.memStore}
	row := addSource(st, "manual", "eu-west-1")
	svc := newService(st, cr, nil)
	svc.Builder = ConfigBuilder{Resolver: awscreds.New(awscreds.Options{
		Region: "us-east-1",
		Loader: func(context.Context, uuid.UUID) (awscreds.Record, error) {
			return awscreds.Record{}, awscreds.ErrNotFound
		},
		Decrypter: func(b []byte) ([]byte, error) { return b, nil },
	})}
	svc.ScanSource(context.Background(), row)
	fin := st.finishedFor(row.ID)
	if len(fin) != 1 || *fin[0].LastScanStatus != "error" || !strings.Contains(*fin[0].LastScanError, "credential not found") {
		t.Fatalf("%+v", fin)
	}
}

func TestScanSourceBadExternalIDDecryptFails(t *testing.T) {
	st := newSvcStore()
	cr := &memCreator{store: st.memStore}
	row := addSource(st, "manual", "eu-west-1")
	row.ExternalIDEnc = []byte("cipher")
	role := "arn:aws:iam::123456789012:role/r"
	row.RoleArn = &role
	st.sources[row.ID] = row
	svc := newService(st, cr, nil)
	svc.Decrypt = func([]byte) ([]byte, error) { return nil, errors.New("key material: secret") }
	svc.ScanSource(context.Background(), row)
	fin := st.finishedFor(row.ID)
	if len(fin) != 1 || *fin[0].LastScanStatus != "error" || strings.Contains(*fin[0].LastScanError, "secret") {
		t.Fatalf("%+v", fin)
	}
}

type blockingELB struct{ fakeELB }

func (*blockingELB) DescribeLoadBalancers(ctx context.Context, _ *elbv2.DescribeLoadBalancersInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeLoadBalancersOutput, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestScanSourceTimeoutStillReleasesLease(t *testing.T) {
	st := newSvcStore()
	cr := &memCreator{store: st.memStore}
	row := addSource(st, "manual", "eu-west-1")
	svc := newService(st, cr, nil)
	svc.ScanTimeout = 20 * time.Millisecond
	svc.NewELB = func(aws.Config) ELBAPI { return &blockingELB{} }
	st.locked[row.ID] = true
	svc.ScanSource(context.Background(), row)
	if len(st.finishedFor(row.ID)) != 1 || st.locked[row.ID] {
		t.Fatal("lease not released")
	}
}

func TestPreviewDoesNotPersist(t *testing.T) {
	st := newSvcStore()
	cr := &memCreator{store: st.memStore}
	svc := newService(st, cr, nil)
	svc.NewELB = func(cfg aws.Config) ELBAPI {
		if cfg.Region == "eu-west-1" {
			return &fakeELB{lbs: []fakeLB{
				newLB("app", "web", "internet-facing", map[string]string{"Env": "prod"}, lst("l1", "HTTPS", 443, fwd("tg")),
					lst("r", "HTTP", 80, []types.Action{{Type: types.ActionTypeEnumRedirect}})),
				newLB("net", "db", "internet-facing", nil, lst("l2", "TCP", 5432, fwd("tg"))),
			}}
		}
		return &fakeELB{failDescribe: &fakeAPIError{code: "UnauthorizedOperation", msg: "x"}}
	}
	src := testSource(t, "auto", 10)
	src.Regions = []string{"eu-west-1", "us-east-1"}
	src.LBTypes = []string{"application", "network"}
	src.Schemes = []string{"internet-facing"}
	res, err := svc.Preview(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Resources) != 2 || len(res.RegionErrors) != 1 || res.RegionErrors[0].Region != "us-east-1" {
		t.Fatalf("%+v", res)
	}
	for _, r := range res.Resources {
		if r.Monitor == nil || r.Monitor.Target == "" {
			t.Fatalf("missing mapped monitor: %+v", r)
		}
	}
	if len(cr.created) != 0 || len(st.res) != 0 || len(st.finished) != 0 {
		t.Fatal("preview persisted data")
	}
}

func TestPreviewTruncatesLargeResults(t *testing.T) {
	st := newSvcStore()
	var lbs []fakeLB
	for i := 0; i < PreviewMaxResources+5; i++ {
		lbs = append(lbs, newLB("app", "lb-"+uuid.NewString(), "internet-facing", nil, lst(uuid.NewString(), "HTTP", 80, fwd("tg"))))
	}
	svc := newService(st, &memCreator{store: st.memStore}, map[string]*fakeELB{"eu-west-1": {lbs: lbs}})
	src := testSource(t, "auto", 10)
	src.Regions = []string{"eu-west-1"}
	src.LBTypes, src.Schemes = []string{"application"}, []string{"internet-facing"}
	res, err := svc.Preview(context.Background(), src)
	if err != nil || len(res.Resources) != PreviewMaxResources || !res.Truncated {
		t.Fatalf("%d %v %v", len(res.Resources), res.Truncated, err)
	}
}

// ---- runner ----

type gateELB struct {
	fakeELB
	cur, max *int32
	release  chan struct{}
}

func (g *gateELB) DescribeLoadBalancers(ctx context.Context, in *elbv2.DescribeLoadBalancersInput, o ...func(*elbv2.Options)) (*elbv2.DescribeLoadBalancersOutput, error) {
	n := atomic.AddInt32(g.cur, 1)
	for {
		m := atomic.LoadInt32(g.max)
		if n <= m || atomic.CompareAndSwapInt32(g.max, m, n) {
			break
		}
	}
	defer atomic.AddInt32(g.cur, -1)
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	return g.fakeELB.DescribeLoadBalancers(ctx, in, o...)
}

func TestRunnerBoundsConcurrencyAndShutsDownGracefully(t *testing.T) {
	st := newSvcStore()
	for i := 0; i < 6; i++ {
		addSource(st, "manual", "eu-west-1")
	}
	var cur, max int32
	release := make(chan struct{})
	svc := newService(st, &memCreator{store: st.memStore}, nil)
	svc.NewELB = func(aws.Config) ELBAPI { return &gateELB{cur: &cur, max: &max, release: release} }
	r := NewRunner(svc, st, 2, 10*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()

	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(&cur) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond) // several ticks while saturated
	if m := atomic.LoadInt32(&max); m != 2 {
		t.Fatalf("max concurrency = %d, want 2", m)
	}
	st.mu.Lock()
	claimed := 0
	for _, l := range st.locked {
		if l {
			claimed++
		}
	}
	st.mu.Unlock()
	if claimed > 2 {
		t.Fatalf("claimed %d sources while only 2 workers are busy", claimed)
	}
	close(release)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st.mu.Lock()
		n := len(st.finished)
		st.mu.Unlock()
		if n == 6 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runner did not stop")
	}
	if atomic.LoadInt32(&max) > 2 {
		t.Fatalf("max concurrency = %d", max)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.finished) != 6 {
		t.Fatalf("finished %d of 6", len(st.finished))
	}
}

func TestRunnerCancelWaitsForInflightAndFinishesBookkeeping(t *testing.T) {
	st := newSvcStore()
	row := addSource(st, "manual", "eu-west-1")
	svc := newService(st, &memCreator{store: st.memStore}, nil)
	svc.NewELB = func(aws.Config) ELBAPI { return &blockingELB{} }
	svc.ScanTimeout = time.Minute
	r := NewRunner(svc, st, 1, 10*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	time.Sleep(80 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runner did not stop")
	}
	if len(st.finishedFor(row.ID)) != 1 {
		t.Fatal("in-flight scan did not finish its bookkeeping")
	}
}

func TestTriggerStates(t *testing.T) {
	st := newSvcStore()
	row := addSource(st, "manual", "eu-west-1")
	svc := newService(st, &memCreator{store: st.memStore}, nil)
	r := NewRunner(svc, st, 1, time.Hour)

	if err := r.Trigger(context.Background(), uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	if err := r.Trigger(context.Background(), row.ID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("runner not started: %v", err)
	}
	if st.locked[row.ID] || len(st.released) != 1 {
		t.Fatal("lease must be released when the scan cannot be queued")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	waitRunning(t, r)
	st.mu.Lock()
	st.locked[row.ID] = true
	st.mu.Unlock()
	if err := r.Trigger(ctx, row.ID); !errors.Is(err, ErrInProgress) {
		t.Fatalf("locked: %v", err)
	}
	st.mu.Lock()
	st.locked[row.ID] = false
	st.mu.Unlock()
	if err := r.Trigger(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(st.finishedFor(row.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(st.finishedFor(row.ID)) != 1 {
		t.Fatal("manual scan did not run")
	}
}

func waitRunning(t *testing.T, r *Runner) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !r.running() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !r.running() {
		t.Fatal("runner did not start")
	}
}

func TestCallerIdentityUsesFirstRegion(t *testing.T) {
	st := newSvcStore()
	svc := newService(st, &memCreator{store: st.memStore}, nil)
	var gotRegion string
	svc.Identity = func(_ context.Context, cfg aws.Config) (Identity, error) {
		gotRegion = cfg.Region
		return Identity{AccountID: "123456789012"}, nil
	}
	src := testSource(t, "auto", 1)
	src.Regions = []string{"ap-south-1", "eu-west-1"}
	id, err := svc.CallerIdentity(context.Background(), src)
	if err != nil || id.AccountID != "123456789012" || gotRegion != "ap-south-1" {
		t.Fatalf("%+v %v %s", id, err, gotRegion)
	}
}

func TestSafeCredentialError(t *testing.T) {
	cases := map[error]string{
		awscreds.ErrNotFound: "credential not found",
		awscreds.ErrDecrypt:  "credential cannot be decrypted",
		awscreds.ErrLoad:     "credential cannot be loaded",
	}
	for in, want := range cases {
		if got := safeCredentialError(in); got != want {
			t.Errorf("%v: %q", in, got)
		}
	}
	if got := safeCredentialError(&fakeAPIError{code: "AccessDenied", msg: "leak"}); got != "AWS error: AccessDenied" {
		t.Fatal(got)
	}
	if got := safeCredentialError(errString("leaky text")); strings.Contains(got, "leaky") {
		t.Fatal(got)
	}
}
