package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/smithy-go"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	"github.com/VitaliAndrushkevich/pulse/internal/crypto"
	"github.com/VitaliAndrushkevich/pulse/internal/discovery"
	"github.com/VitaliAndrushkevich/pulse/internal/monitorsvc"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

const (
	testRoleARN    = "arn:aws:iam::123456789012:role/PulseDiscovery"
	testExternalID = "ext-id-plaintext-4242"
)

type fakeDiscStore struct {
	mu        sync.Mutex
	sources   map[uuid.UUID]db.DiscoverySource
	resources map[uuid.UUID]db.DiscoveredResource
	creds     map[uuid.UUID]bool
	createN   int
	createE   error
	locked    map[uuid.UUID]bool
	released  []uuid.UUID
	states    []db.SetDiscoveredResourceStatesParams
}

func newFakeDiscStore() *fakeDiscStore {
	return &fakeDiscStore{sources: map[uuid.UUID]db.DiscoverySource{}, resources: map[uuid.UUID]db.DiscoveredResource{}, creds: map[uuid.UUID]bool{}, locked: map[uuid.UUID]bool{}}
}

func (f *fakeDiscStore) addCred() uuid.UUID {
	id := uuid.New()
	f.creds[id] = true
	return id
}

func (f *fakeDiscStore) GetAWSCredential(_ context.Context, id uuid.UUID) (db.AwsCredential, error) {
	if !f.creds[id] {
		return db.AwsCredential{}, pgx.ErrNoRows
	}
	return db.AwsCredential{ID: id}, nil
}

func (f *fakeDiscStore) CreateDiscoverySource(_ context.Context, p db.CreateDiscoverySourceParams) (db.DiscoverySource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createE != nil {
		return db.DiscoverySource{}, f.createE
	}
	f.createN++
	r := db.DiscoverySource{
		ID: uuid.New(), Name: p.Name, Enabled: p.Enabled, Mode: p.Mode, AwsCredentialID: p.AwsCredentialID, RoleArn: p.RoleArn,
		ExternalIDEnc: p.ExternalIDEnc, Regions: p.Regions, LbTypes: p.LbTypes, Schemes: p.Schemes, IncludeTags: p.IncludeTags,
		ExcludeTags: p.ExcludeTags, ScanIntervalSeconds: p.ScanIntervalSeconds, MaxMonitors: p.MaxMonitors, MonitorTemplate: p.MonitorTemplate, AllowHostTag: p.AllowHostTag,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	f.sources[r.ID] = r
	return r, nil
}

func (f *fakeDiscStore) GetDiscoverySource(_ context.Context, id uuid.UUID) (db.DiscoverySource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.sources[id]
	if !ok {
		return db.DiscoverySource{}, pgx.ErrNoRows
	}
	return r, nil
}

func (f *fakeDiscStore) ListDiscoverySources(context.Context, db.ListDiscoverySourcesParams) ([]db.DiscoverySource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []db.DiscoverySource
	for _, r := range f.sources {
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeDiscStore) CountDiscoverySources(context.Context) (int64, error) {
	return int64(len(f.sources)), nil
}

func (f *fakeDiscStore) UpdateDiscoverySource(_ context.Context, p db.UpdateDiscoverySourceParams) (db.DiscoverySource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.sources[p.ID]
	if !ok {
		return db.DiscoverySource{}, pgx.ErrNoRows
	}
	r.Name, r.Enabled, r.Mode, r.AwsCredentialID, r.RoleArn, r.ExternalIDEnc = p.Name, p.Enabled, p.Mode, p.AwsCredentialID, p.RoleArn, p.ExternalIDEnc
	r.Regions, r.LbTypes, r.Schemes, r.IncludeTags, r.ExcludeTags = p.Regions, p.LbTypes, p.Schemes, p.IncludeTags, p.ExcludeTags
	r.ScanIntervalSeconds, r.MaxMonitors, r.MonitorTemplate, r.AllowHostTag = p.ScanIntervalSeconds, p.MaxMonitors, p.MonitorTemplate, p.AllowHostTag
	f.sources[p.ID] = r
	return r, nil
}

func (f *fakeDiscStore) DeleteDiscoverySource(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sources, id)
	return nil
}

func (f *fakeDiscStore) CountDiscoveredResourcesBySource(_ context.Context, ids []uuid.UUID) ([]db.CountDiscoveredResourcesBySourceRow, error) {
	counts := map[string]int64{}
	for _, r := range f.resources {
		counts[r.SourceID.String()+"|"+r.State]++
	}
	var out []db.CountDiscoveredResourcesBySourceRow
	for k, n := range counts {
		parts := strings.SplitN(k, "|", 2)
		out = append(out, db.CountDiscoveredResourcesBySourceRow{SourceID: uuid.MustParse(parts[0]), State: parts[1], Total: n})
	}
	return out, nil
}

func (f *fakeDiscStore) ListDiscoveredResourcesFiltered(_ context.Context, p db.ListDiscoveredResourcesFilteredParams) ([]db.DiscoveredResource, error) {
	var out []db.DiscoveredResource
	for _, r := range f.resources {
		if r.SourceID == p.SourceID && (p.State == "" || r.State == p.State) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDiscStore) CountDiscoveredResourcesFiltered(_ context.Context, p db.CountDiscoveredResourcesFilteredParams) (int64, error) {
	var n int64
	for _, r := range f.resources {
		if r.SourceID == p.SourceID && (p.State == "" || r.State == p.State) {
			n++
		}
	}
	return n, nil
}

func (f *fakeDiscStore) GetDiscoveredResourcesByIDs(_ context.Context, p db.GetDiscoveredResourcesByIDsParams) ([]db.DiscoveredResource, error) {
	var out []db.DiscoveredResource
	for _, id := range p.Ids {
		if r, ok := f.resources[id]; ok && r.SourceID == p.SourceID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDiscStore) SetDiscoveredResourceStates(_ context.Context, p db.SetDiscoveredResourceStatesParams) (int64, error) {
	f.states = append(f.states, p)
	var n int64
	for _, id := range p.Ids {
		r, ok := f.resources[id]
		if !ok || r.SourceID != p.SourceID {
			continue
		}
		for _, from := range p.FromStates {
			if r.State == from {
				r.State = p.NewState
				f.resources[id] = r
				n++
			}
		}
	}
	return n, nil
}

// discovery.Store (used by import).
func (f *fakeDiscStore) ListDiscoveredResourcesBySource(_ context.Context, id uuid.UUID) ([]db.DiscoveredResource, error) {
	var out []db.DiscoveredResource
	for _, r := range f.resources {
		if r.SourceID == id {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeDiscStore) InsertDiscoveredResource(context.Context, db.InsertDiscoveredResourceParams) (db.DiscoveredResource, error) {
	return db.DiscoveredResource{}, errors.New("unused")
}
func (f *fakeDiscStore) UpdateDiscoveredResource(_ context.Context, p db.UpdateDiscoveredResourceParams) error {
	r := f.resources[p.ID]
	r.State, r.MonitorID, r.ManagedHash = p.State, p.MonitorID, p.ManagedHash
	f.resources[p.ID] = r
	return nil
}
func (f *fakeDiscStore) GetMonitor(context.Context, uuid.UUID) (db.Monitor, error) {
	return db.Monitor{}, pgx.ErrNoRows
}
func (f *fakeDiscStore) UpdateMonitorManaged(context.Context, db.UpdateMonitorManagedParams) (int64, error) {
	return 1, nil
}
func (f *fakeDiscStore) FindDiscoveryMonitor(context.Context, db.FindDiscoveryMonitorParams) (db.Monitor, error) {
	return db.Monitor{}, pgx.ErrNoRows
}
func (f *fakeDiscStore) ClaimDiscoverySource(_ context.Context, p db.ClaimDiscoverySourceParams) (db.DiscoverySource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.sources[p.ID]
	if !ok || f.locked[p.ID] {
		return db.DiscoverySource{}, pgx.ErrNoRows
	}
	f.locked[p.ID] = true
	return r, nil
}
func (f *fakeDiscStore) ReleaseDiscoveryScanLease(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.locked[id] = false
	f.released = append(f.released, id)
	return nil
}
func (f *fakeDiscStore) PruneVanishedDiscoveredResources(context.Context, db.PruneVanishedDiscoveredResourcesParams) (int64, error) {
	return 0, nil
}
func (f *fakeDiscStore) SetMonitorStatus(context.Context, db.SetMonitorStatusParams) error {
	return nil
}

type fakeEngine struct {
	mu         sync.Mutex
	triggerErr error
	triggered  []uuid.UUID
	previewSrc discovery.Source
	previewN   int
	previewGo  chan struct{}
	identity   discovery.Identity
	identErr   error
	identHold  chan struct{}
	identSrc   discovery.Source
}

func (e *fakeEngine) Trigger(_ context.Context, id uuid.UUID) error {
	e.triggered = append(e.triggered, id)
	return e.triggerErr
}

func (e *fakeEngine) Preview(_ context.Context, src discovery.Source) (discovery.PreviewResult, error) {
	e.mu.Lock()
	e.previewSrc = src
	e.previewN++
	e.mu.Unlock()
	if e.previewGo != nil {
		<-e.previewGo
	}
	return discovery.PreviewResult{Resources: []discovery.PreviewResource{}, RegionErrors: []discovery.RegionError{}}, nil
}

func (e *fakeEngine) CallerIdentity(_ context.Context, src discovery.Source) (discovery.Identity, error) {
	e.mu.Lock()
	e.identSrc = src
	e.mu.Unlock()
	if e.identHold != nil {
		<-e.identHold
	}
	return e.identity, e.identErr
}

type fakeMonCreator struct{ n int }

func (m *fakeMonCreator) Create(_ context.Context, in monitorsvc.Input) (monitorsvc.Result, error) {
	m.n++
	return monitorsvc.Result{Monitor: db.Monitor{ID: uuid.New(), Name: in.Name}}, nil
}

var discTestKey = bytes.Repeat([]byte{7}, 32)

type discEnv struct {
	r       *gin.Engine
	store   *fakeDiscStore
	engine  *fakeEngine
	creator *fakeMonCreator
	cred    uuid.UUID
	h       *DiscoveryHandler
}

func newDiscEnv() *discEnv {
	gin.SetMode(gin.TestMode)
	st := newFakeDiscStore()
	e := &fakeEngine{}
	mc := &fakeMonCreator{}
	r := gin.New()
	h := NewDiscoveryHandler(st, e, mc, discTestKey)
	h.Register(r.Group("/api/v1"))
	return &discEnv{r: r, store: st, engine: e, creator: mc, cred: st.addCred(), h: h}
}

func (d *discEnv) do(method, path string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case string:
		rd = bytes.NewReader([]byte(b))
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.r.ServeHTTP(w, req)
	return w
}

func (d *discEnv) validBody() map[string]any {
	return map[string]any{
		"name": "prod", "mode": "auto", "aws_credential_id": d.cred.String(), "regions": []string{"eu-west-1"},
	}
}

func (d *discEnv) create(t *testing.T, mutate func(map[string]any)) map[string]any {
	t.Helper()
	b := d.validBody()
	if mutate != nil {
		mutate(b)
	}
	w := d.do("POST", "/api/v1/discovery-sources", b)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	json.Unmarshal(w.Body.Bytes(), &e)
	return e.Error.Code
}

func TestDiscoveryCreateDefaultsAndShape(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, nil)
	if out["enabled"] != true || out["scan_interval_seconds"] != float64(3600) || out["max_monitors"] != float64(100) {
		t.Fatalf("%v", out)
	}
	if fmt.Sprint(out["lb_types"]) != "[application network]" || fmt.Sprint(out["schemes"]) != "[internet-facing]" {
		t.Fatalf("%v", out)
	}
	tpl := out["monitor_template"].(map[string]any)
	if tpl["skip_tls_verify"] != false || tpl["use_target_group_health_path"] != true || tpl["http_path"] != "/" {
		t.Fatalf("template defaults: %v", tpl)
	}
	if out["external_id_configured"] != false || out["role_arn"] != nil {
		t.Fatalf("%v", out)
	}
	counts := out["resource_counts"].(map[string]any)
	for _, k := range []string{"new", "ignored", "monitored", "vanished"} {
		if counts[k] != float64(0) {
			t.Fatalf("counts %v", counts)
		}
	}
}

func TestDiscoveryExternalIDIsEncryptedAndNeverReturned(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, func(b map[string]any) { b["role_arn"] = testRoleARN; b["external_id"] = testExternalID })
	if out["external_id_configured"] != true {
		t.Fatalf("%v", out)
	}
	id := out["id"].(string)
	for _, path := range []string{"/api/v1/discovery-sources", "/api/v1/discovery-sources/" + id} {
		w := d.do("GET", path, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), testExternalID) || strings.Contains(w.Body.String(), "external_id_enc") {
			t.Fatalf("%s leaked: %s", path, w.Body)
		}
	}
	row := d.store.sources[uuid.MustParse(id)]
	if bytes.Contains(row.ExternalIDEnc, []byte(testExternalID)) {
		t.Fatal("stored in plaintext")
	}
	plain, err := crypto.Decrypt(discTestKey, row.ExternalIDEnc)
	if err != nil || string(plain) != testExternalID {
		t.Fatalf("not decryptable with the app key: %v", err)
	}
}

func TestDiscoveryCreateValidation(t *testing.T) {
	d := newDiscEnv()
	cases := map[string]func(map[string]any){
		"missing name":          func(b map[string]any) { delete(b, "name") },
		"bad mode":              func(b map[string]any) { b["mode"] = "hybrid" },
		"missing credential":    func(b map[string]any) { delete(b, "aws_credential_id") },
		"bad credential id":     func(b map[string]any) { b["aws_credential_id"] = "nope" },
		"unknown credential":    func(b map[string]any) { b["aws_credential_id"] = uuid.NewString() },
		"no regions":            func(b map[string]any) { b["regions"] = []string{} },
		"bad region":            func(b map[string]any) { b["regions"] = []string{"mars-1"} },
		"bad role":              func(b map[string]any) { b["role_arn"] = "arn:aws:s3:::x" },
		"external without role": func(b map[string]any) { b["external_id"] = testExternalID },
		"bad external id":       func(b map[string]any) { b["role_arn"] = testRoleARN; b["external_id"] = "x" },
		"bad lb type":           func(b map[string]any) { b["lb_types"] = []string{"gateway"} },
		"bad scheme":            func(b map[string]any) { b["schemes"] = []string{"public"} },
		"interval low":          func(b map[string]any) { b["scan_interval_seconds"] = 60 },
		"interval high":         func(b map[string]any) { b["scan_interval_seconds"] = 90000 },
		"max low":               func(b map[string]any) { b["max_monitors"] = 0 },
		"max high":              func(b map[string]any) { b["max_monitors"] = 1001 },
		"bad include":           func(b map[string]any) { b["include_tags"] = []map[string]any{{"key": ""}} },
		"bad exclude":           func(b map[string]any) { b["exclude_tags"] = []map[string]any{{"key": "k\n"}} },
		"bad template":          func(b map[string]any) { b["monitor_template"] = map[string]any{"interval_seconds": 0} },
		"unknown field":         func(b map[string]any) { b["bogus"] = 1 },
		"name too long":         func(b map[string]any) { b["name"] = strings.Repeat("a", 101) },
	}
	for name, mut := range cases {
		b := d.validBody()
		mut(b)
		w := d.do("POST", "/api/v1/discovery-sources", b)
		if w.Code != http.StatusBadRequest || errCode(t, w) != "VALIDATION_ERROR" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if d.store.createN != 0 {
		t.Fatal("invalid requests persisted")
	}
}

func TestDiscoveryErrorsNeverEchoSecrets(t *testing.T) {
	d := newDiscEnv()
	b := d.validBody()
	b["role_arn"] = testRoleARN
	b["external_id"] = "bad id with spaces"
	w := d.do("POST", "/api/v1/discovery-sources", b)
	if w.Code != 400 || strings.Contains(w.Body.String(), "bad id with spaces") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestDiscoveryBodyLimitsAndStrictJSON(t *testing.T) {
	d := newDiscEnv()
	big := d.validBody()
	big["name"] = strings.Repeat("a", 17<<10)
	if w := d.do("POST", "/api/v1/discovery-sources", big); w.Code != http.StatusRequestEntityTooLarge || errCode(t, w) != "PAYLOAD_TOO_LARGE" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := d.do("POST", "/api/v1/discovery-sources", `{"name":"x"}{"name":"y"}`); w.Code != 400 {
		t.Fatalf("trailing data accepted: %d", w.Code)
	}
	if w := d.do("POST", "/api/v1/discovery-sources", `not json`); w.Code != 400 {
		t.Fatal(w.Code)
	}
}

func TestDiscoveryNameConflictAndStoreErrors(t *testing.T) {
	d := newDiscEnv()
	d.store.createE = &pgconn.PgError{Code: "23505"}
	w := d.do("POST", "/api/v1/discovery-sources", d.validBody())
	if w.Code != 409 || errCode(t, w) != "NAME_CONFLICT" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d.store.createE = errors.New("pg: secret connection string")
	w = d.do("POST", "/api/v1/discovery-sources", d.validBody())
	if w.Code != 500 || strings.Contains(w.Body.String(), "secret connection") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d.store.createE = &pgconn.PgError{Code: "23503"}
	if w := d.do("POST", "/api/v1/discovery-sources", d.validBody()); w.Code != 400 {
		t.Fatalf("fk violation: %d", w.Code)
	}
}

func TestDiscoveryUpdateExternalIDSemantics(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, func(b map[string]any) { b["role_arn"] = testRoleARN; b["external_id"] = testExternalID })
	id := uuid.MustParse(out["id"].(string))
	path := "/api/v1/discovery-sources/" + id.String()
	original := d.store.sources[id].ExternalIDEnc

	body := d.validBody()
	body["role_arn"] = testRoleARN
	body["name"] = "renamed"
	w := d.do("PUT", path, body) // external_id omitted = keep
	if w.Code != 200 || !bytes.Equal(d.store.sources[id].ExternalIDEnc, original) {
		t.Fatalf("omitted external_id must keep: %d %s", w.Code, w.Body)
	}
	body["external_id"] = "another-external-id"
	if w := d.do("PUT", path, body); w.Code != 200 || bytes.Equal(d.store.sources[id].ExternalIDEnc, original) {
		t.Fatalf("replace failed %d", w.Code)
	}
	body["external_id"] = ""
	w = d.do("PUT", path, body)
	if w.Code != 200 || len(d.store.sources[id].ExternalIDEnc) != 0 {
		t.Fatalf("empty must clear: %d", w.Code)
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["external_id_configured"] != false || resp["name"] != "renamed" {
		t.Fatalf("%v", resp)
	}
	// Removing the role also drops a stored external id.
	body["external_id"] = testExternalID
	d.do("PUT", path, body)
	delete(body, "external_id")
	delete(body, "role_arn")
	if w := d.do("PUT", path, body); w.Code != 200 || len(d.store.sources[id].ExternalIDEnc) != 0 || d.store.sources[id].RoleArn != nil {
		t.Fatalf("role removal: %d", w.Code)
	}
}

func TestDiscoveryUpdateIsIdempotentAndNotFound(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, nil)
	path := "/api/v1/discovery-sources/" + out["id"].(string)
	b := d.validBody()
	b["max_monitors"] = 5
	w1 := d.do("PUT", path, b)
	w2 := d.do("PUT", path, b)
	if w1.Code != 200 || w2.Code != 200 {
		t.Fatal(w1.Code, w2.Code)
	}
	var a, c map[string]any
	json.Unmarshal(w1.Body.Bytes(), &a)
	json.Unmarshal(w2.Body.Bytes(), &c)
	if a["max_monitors"] != c["max_monitors"] || a["max_monitors"] != float64(5) {
		t.Fatalf("%v %v", a, c)
	}
	if w := d.do("PUT", "/api/v1/discovery-sources/"+uuid.NewString(), b); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w := d.do("PUT", "/api/v1/discovery-sources/not-a-uuid", b); w.Code != 400 || errCode(t, w) != "INVALID_ID" {
		t.Fatal(w.Code)
	}
}

func TestDiscoveryGetListDelete(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, nil)
	id := out["id"].(string)
	if w := d.do("GET", "/api/v1/discovery-sources/"+uuid.NewString(), nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	w := d.do("GET", "/api/v1/discovery-sources?page=1&limit=10", nil)
	var list struct {
		Data       []map[string]any `json:"data"`
		Total      int              `json:"total"`
		Page       int              `json:"page"`
		Limit      int              `json:"limit"`
		TotalPages int              `json:"total_pages"`
	}
	json.Unmarshal(w.Body.Bytes(), &list)
	if w.Code != 200 || list.Total != 1 || len(list.Data) != 1 || list.Page != 1 || list.Limit != 10 || list.TotalPages != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := d.do("DELETE", "/api/v1/discovery-sources/"+id, nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w := d.do("DELETE", "/api/v1/discovery-sources/"+id, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestDiscoveryScanTrigger(t *testing.T) {
	d := newDiscEnv()
	id := d.create(t, nil)["id"].(string)
	path := "/api/v1/discovery-sources/" + id + "/scan"
	if w := d.do("POST", path, nil); w.Code != http.StatusAccepted || len(d.engine.triggered) != 1 {
		t.Fatalf("%d", w.Code)
	}
	cases := map[error][2]any{
		discovery.ErrInProgress: {409, "SCAN_IN_PROGRESS"},
		discovery.ErrNotFound:   {404, "NOT_FOUND"},
		discovery.ErrNotRunning: {503, "SERVICE_UNAVAILABLE"},
		errors.New("boom"):      {500, "DB_ERROR"},
	}
	for e, want := range cases {
		d.engine.triggerErr = e
		w := d.do("POST", path, nil)
		if w.Code != want[0].(int) || errCode(t, w) != want[1].(string) {
			t.Errorf("%v: %d %s", e, w.Code, w.Body)
		}
	}
}

func TestDiscoveryTestEndpoint(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, func(b map[string]any) { b["role_arn"] = testRoleARN; b["external_id"] = testExternalID })
	path := "/api/v1/discovery-sources/" + out["id"].(string) + "/test"

	d.engine.identity = discovery.Identity{AccountID: "123456789012", ARN: "arn:aws:sts::123456789012:assumed-role/x/y"}
	w := d.do("POST", path, nil)
	var res map[string]any
	json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || res["account_id"] != "123456789012" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if d.engine.identSrc.ExternalID != testExternalID || d.engine.identSrc.RoleARN != testRoleARN {
		t.Fatal("test must use the stored role and decrypted external id")
	}
	if strings.Contains(w.Body.String(), testExternalID) {
		t.Fatal("leak")
	}

	d.engine.identErr = &apiErr{code: "AccessDenied"}
	if w := d.do("POST", path, nil); w.Code != 422 || errCode(t, w) != "AWS_AUTH_FAILED" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d.engine.identErr = errors.New("dial tcp: secret host")
	if w := d.do("POST", path, nil); w.Code != 502 || errCode(t, w) != "AWS_UNREACHABLE" || strings.Contains(w.Body.String(), "secret host") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d.engine.identErr = awscreds.ErrNotFound
	if w := d.do("POST", path, nil); w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
	if w := d.do("POST", "/api/v1/discovery-sources/"+uuid.NewString()+"/test", nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestDiscoveryTestSlotsLimit(t *testing.T) {
	d := newDiscEnv()
	id := d.create(t, nil)["id"].(string)
	d.engine.identHold = make(chan struct{})
	path := "/api/v1/discovery-sources/" + id + "/test"
	var wg sync.WaitGroup
	for i := 0; i < discoveryTestSlots; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); d.do("POST", path, nil) }()
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(d.h.testSlots) < discoveryTestSlots && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	w := d.do("POST", path, nil)
	if w.Code != 429 || errCode(t, w) != "TEST_BUSY" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	close(d.engine.identHold)
	wg.Wait()
}

type apiErr struct{ code string }

func (e *apiErr) Error() string                 { return e.code }
func (e *apiErr) ErrorCode() string             { return e.code }
func (e *apiErr) ErrorMessage() string          { return "m" }
func (e *apiErr) ErrorFault() smithy.ErrorFault { return smithy.FaultUnknown }

func TestDiscoveryPreviewIsDraftOnly(t *testing.T) {
	d := newDiscEnv()
	b := d.validBody()
	b["role_arn"] = testRoleARN
	b["external_id"] = testExternalID
	delete(b, "name") // a draft needs no name
	w := d.do("POST", "/api/v1/discovery-sources/preview", b)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if d.store.createN != 0 || len(d.store.sources) != 0 {
		t.Fatal("preview persisted")
	}
	if d.engine.previewSrc.ExternalID != testExternalID || d.engine.previewSrc.CredentialID != d.cred {
		t.Fatalf("%+v", d.engine.previewSrc)
	}
	if w := d.do("POST", "/api/v1/discovery-sources/preview", map[string]any{"mode": "auto"}); w.Code != 400 {
		t.Fatalf("invalid draft: %d", w.Code)
	}
}

func TestDiscoveryPreviewReusesStoredExternalIDFromSourceID(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, func(b map[string]any) { b["role_arn"] = testRoleARN; b["external_id"] = testExternalID })
	b := d.validBody()
	b["role_arn"] = testRoleARN
	b["source_id"] = out["id"]
	if w := d.do("POST", "/api/v1/discovery-sources/preview", b); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if d.engine.previewSrc.ExternalID != testExternalID {
		t.Fatal("stored external id not reused")
	}
}

func TestDiscoveryPreviewSlotsLimit(t *testing.T) {
	d := newDiscEnv()
	d.engine.previewGo = make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < discoveryPreviewSlots; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); d.do("POST", "/api/v1/discovery-sources/preview", d.validBody()) }()
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(d.h.previewSlots) < discoveryPreviewSlots && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if w := d.do("POST", "/api/v1/discovery-sources/preview", d.validBody()); w.Code != 429 || errCode(t, w) != "TEST_BUSY" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	close(d.engine.previewGo)
	wg.Wait()
}

func (d *discEnv) addResource(sourceID uuid.UUID, state string) db.DiscoveredResource {
	r := db.DiscoveredResource{
		ID: uuid.New(), SourceID: sourceID, AccountID: "123456789012", Region: "eu-west-1", LbArn: "arn", LbName: "web", LbType: "application",
		Scheme: "internet-facing", DnsName: "web.example.com", ListenerArn: "L-" + uuid.NewString(), Protocol: "HTTP", Port: 80,
		Tags: json.RawMessage(`{}`), State: state,
	}
	d.store.resources[r.ID] = r
	return r
}

func TestDiscoveryResourcesListAndFilter(t *testing.T) {
	d := newDiscEnv()
	sid := uuid.MustParse(d.create(t, nil)["id"].(string))
	d.addResource(sid, "new")
	d.addResource(sid, "ignored")
	path := "/api/v1/discovery-sources/" + sid.String() + "/resources"
	var list struct {
		Data  []map[string]any `json:"data"`
		Total int              `json:"total"`
	}
	w := d.do("GET", path+"?state=new", nil)
	json.Unmarshal(w.Body.Bytes(), &list)
	if w.Code != 200 || list.Total != 1 || list.Data[0]["state"] != "new" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := d.do("GET", path+"?state=bogus", nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := d.do("GET", "/api/v1/discovery-sources/"+uuid.NewString()+"/resources", nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	w = d.do("GET", "/api/v1/discovery-sources/"+sid.String(), nil)
	var src map[string]any
	json.Unmarshal(w.Body.Bytes(), &src)
	counts := src["resource_counts"].(map[string]any)
	if counts["new"] != float64(1) || counts["ignored"] != float64(1) {
		t.Fatalf("%v", counts)
	}
}

func TestDiscoveryIgnoreUnignore(t *testing.T) {
	d := newDiscEnv()
	sid := uuid.MustParse(d.create(t, nil)["id"].(string))
	a := d.addResource(sid, "new")
	m := d.addResource(sid, "monitored")
	base := "/api/v1/discovery-sources/" + sid.String() + "/resources"
	w := d.do("POST", base+"/ignore", map[string]any{"resource_ids": []string{a.ID.String(), m.ID.String()}})
	var res map[string]any
	json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || res["updated"] != float64(1) || d.store.resources[a.ID].State != "ignored" || d.store.resources[m.ID].State != "monitored" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := d.do("POST", base+"/unignore", map[string]any{"resource_ids": []string{a.ID.String()}}); w.Code != 200 || d.store.resources[a.ID].State != "new" {
		t.Fatalf("%d", w.Code)
	}
	for _, body := range []any{
		map[string]any{"resource_ids": []string{}},
		map[string]any{"resource_ids": []string{"nope"}},
		map[string]any{},
		map[string]any{"resource_ids": manyIDs(101)},
	} {
		if w := d.do("POST", base+"/ignore", body); w.Code != 400 {
			t.Errorf("%v: %d", body, w.Code)
		}
	}
}

func manyIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = uuid.NewString()
	}
	return out
}

func TestDiscoveryImport(t *testing.T) {
	d := newDiscEnv()
	sid := uuid.MustParse(d.create(t, func(b map[string]any) { b["mode"] = "manual" })["id"].(string))
	a := d.addResource(sid, "new")
	m := d.addResource(sid, "monitored")
	base := "/api/v1/discovery-sources/" + sid.String() + "/resources/import"
	missing := uuid.New()
	w := d.do("POST", base, map[string]any{"resource_ids": []string{a.ID.String(), m.ID.String(), missing.String()}})
	var res struct {
		Created []struct {
			ResourceID string `json:"resource_id"`
			MonitorID  string `json:"monitor_id"`
		} `json:"created"`
		Skipped []struct {
			ResourceID string `json:"resource_id"`
			Reason     string `json:"reason"`
		} `json:"skipped"`
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || len(res.Created) != 1 || res.Created[0].ResourceID != a.ID.String() || len(res.Skipped) != 2 || d.creator.n != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if d.store.resources[a.ID].State != "monitored" || !d.store.resources[a.ID].MonitorID.Valid {
		t.Fatal("resource not linked")
	}
	if w := d.do("POST", base, map[string]any{"resource_ids": manyIDs(101)}); w.Code != 400 {
		t.Fatalf("cap: %d", w.Code)
	}
	if w := d.do("POST", "/api/v1/discovery-sources/"+uuid.NewString()+"/resources/import", map[string]any{"resource_ids": []string{a.ID.String()}}); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

var _ = pgtype.UUID{}
