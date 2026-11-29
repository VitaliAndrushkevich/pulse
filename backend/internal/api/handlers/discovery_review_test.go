package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/VitaliAndrushkevich/pulse/internal/discovery"
	"github.com/VitaliAndrushkevich/pulse/internal/monitorsvc"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

// M2: allow_host_tag is a source field, false unless requested.
func TestDiscoveryAllowHostTagDefaultsToFalseAndRoundTrips(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, nil)
	if out["allow_host_tag"] != false {
		t.Fatalf("default: %v", out["allow_host_tag"])
	}
	on := d.create(t, func(b map[string]any) { b["name"] = "other"; b["allow_host_tag"] = true })
	if on["allow_host_tag"] != true {
		t.Fatalf("create: %v", on["allow_host_tag"])
	}
	path := "/api/v1/discovery-sources/" + on["id"].(string)
	if w := d.do("GET", path, nil); !bytes.Contains(w.Body.Bytes(), []byte(`"allow_host_tag":true`)) {
		t.Fatalf("get: %s", w.Body)
	}
	body := d.validBody()
	body["name"] = "other"
	w := d.do("PUT", path, body) // full replace: omitted means false
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"allow_host_tag":false`)) {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	body["allow_host_tag"] = true
	if w := d.do("PUT", path, body); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"allow_host_tag":true`)) {
		t.Fatalf("update on: %d %s", w.Code, w.Body)
	}
	pb := d.validBody()
	pb["allow_host_tag"] = true
	if w := d.do("POST", "/api/v1/discovery-sources/preview", pb); w.Code != 200 || !d.engine.previewSrc.AllowHostTag {
		t.Fatalf("preview: %d allow=%v", w.Code, d.engine.previewSrc.AllowHostTag)
	}
}

// M4b: import must hold the source lease.
func TestDiscoveryImportRequiresScanLease(t *testing.T) {
	d := newDiscEnv()
	sid := uuid.MustParse(d.create(t, func(b map[string]any) { b["mode"] = "manual" })["id"].(string))
	a := d.addResource(sid, "new")
	path := "/api/v1/discovery-sources/" + sid.String() + "/resources/import"
	body := map[string]any{"resource_ids": []string{a.ID.String()}}

	d.store.locked[sid] = true // a scan holds the lease
	w := d.do("POST", path, body)
	if w.Code != http.StatusConflict || errCode(t, w) != "SCAN_IN_PROGRESS" || d.creator.n != 0 {
		t.Fatalf("%d %s created=%d", w.Code, w.Body, d.creator.n)
	}
	if len(d.store.released) != 0 {
		t.Fatal("must not release a lease it does not own")
	}
	d.store.locked[sid] = false
	if w := d.do("POST", path, body); w.Code != 200 || d.creator.n != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if d.store.locked[sid] || len(d.store.released) != 1 {
		t.Fatal("import must release its lease")
	}
}

func TestDiscoveryScanBusyIs429(t *testing.T) {
	d := newDiscEnv()
	id := d.create(t, nil)["id"].(string)
	d.engine.triggerErr = discovery.ErrBusy
	w := d.do("POST", "/api/v1/discovery-sources/"+id+"/scan", nil)
	if w.Code != http.StatusTooManyRequests || errCode(t, w) != "SCAN_BUSY" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// LOW: the stored external id belongs to the role it was set for.
func TestDiscoveryExternalIDIsNeverCarriedToANewRole(t *testing.T) {
	d := newDiscEnv()
	out := d.create(t, func(b map[string]any) { b["role_arn"] = testRoleARN; b["external_id"] = testExternalID })
	id := uuid.MustParse(out["id"].(string))
	path := "/api/v1/discovery-sources/" + id.String()
	body := d.validBody()
	body["role_arn"] = "arn:aws:iam::123456789012:role/Other"
	w := d.do("PUT", path, body) // external_id omitted, role changed
	if w.Code != 200 || len(d.store.sources[id].ExternalIDEnc) != 0 {
		t.Fatalf("old external id kept for a new role: %d %s", w.Code, w.Body)
	}

	// An explicit external id for the new role is still stored.
	body["external_id"] = "fresh-external-id"
	if w := d.do("PUT", path, body); w.Code != 200 || len(d.store.sources[id].ExternalIDEnc) == 0 {
		t.Fatalf("%d", w.Code)
	}

	// Preview with source_id and a different role must not reuse it either.
	pb := d.validBody()
	pb["role_arn"] = testRoleARN
	pb["source_id"] = id.String()
	if w := d.do("POST", "/api/v1/discovery-sources/preview", pb); w.Code != 200 || d.engine.previewSrc.ExternalID != "" {
		t.Fatalf("preview carried the stored external id to another role: %d %q", w.Code, d.engine.previewSrc.ExternalID)
	}
	pb["role_arn"] = "arn:aws:iam::123456789012:role/Other"
	if w := d.do("POST", "/api/v1/discovery-sources/preview", pb); w.Code != 200 || d.engine.previewSrc.ExternalID != "fresh-external-id" {
		t.Fatalf("same role keeps reuse: %d %q", w.Code, d.engine.previewSrc.ExternalID)
	}
}

// ---- LOW: 23514 only maps to 400 at the create stage ----

type stageTx struct {
	createErr, tagErr, commitErr error
}

func (s *stageTx) CreateMonitor(_ context.Context, p db.CreateMonitorParams) (db.Monitor, error) {
	if s.createErr != nil {
		return db.Monitor{}, s.createErr
	}
	return db.Monitor{ID: uuid.New(), Name: p.Name, Type: p.Type, Target: p.Target}, nil
}
func (s *stageTx) DeleteMonitorTags(context.Context, uuid.UUID) error { return s.tagErr }
func (s *stageTx) InsertMonitorTag(context.Context, db.InsertMonitorTagParams) error {
	return s.tagErr
}
func (s *stageTx) Commit(context.Context) error   { return s.commitErr }
func (s *stageTx) Rollback(context.Context) error { return nil }

type stageStore struct{ tx *stageTx }

func (s stageStore) Begin(context.Context) (monitorsvc.Tx, error) { return s.tx, nil }
func (stageStore) ListTagsByMonitor(context.Context, uuid.UUID) ([]db.MonitorTag, error) {
	return nil, nil
}

func TestMonitorCreateMapsCheckViolationOnlyAtCreateStage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	check := &pgconn.PgError{Code: "23514"}
	cases := []struct {
		name string
		tx   *stageTx
		code int
		msg  string
	}{
		{"create", &stageTx{createErr: check}, 400, "VALIDATION_ERROR"},
		{"create other", &stageTx{createErr: errors.New("db down")}, 500, "DB_ERROR"},
		{"tags", &stageTx{tagErr: check}, 500, "DB_ERROR"},
		{"commit", &stageTx{commitErr: check}, 500, "DB_ERROR"},
	}
	for _, tc := range cases {
		h := &MonitorHandler{creator: &monitorsvc.Creator{Store: stageStore{tx: tc.tx}}}
		r := gin.New()
		r.POST("/monitors", h.Create)
		raw, _ := json.Marshal(map[string]any{"name": "m", "type": "http", "target": "https://example.com", "tags": []map[string]string{{"key": "env", "value": "prod"}}})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/monitors", bytes.NewReader(raw)))
		if w.Code != tc.code || errCode(t, w) != tc.msg {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
}
