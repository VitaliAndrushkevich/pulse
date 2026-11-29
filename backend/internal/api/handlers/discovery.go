package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	"github.com/VitaliAndrushkevich/pulse/internal/crypto"
	"github.com/VitaliAndrushkevich/pulse/internal/discovery"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

const (
	discoveryMaxBody      = 16 << 10
	discoveryMaxIDs       = 100
	discoveryTestTimeout  = 10 * time.Second
	discoveryTestSlots    = 4
	discoveryPreviewTime  = 30 * time.Second
	discoveryPreviewSlots = 2
	// importLeaseSeconds bounds how long an import may hold the source lease
	// if the process dies mid-import (it is released on normal completion).
	importLeaseSeconds = 120
)

var discoveryStates = map[string]bool{"new": true, "ignored": true, "monitored": true, "vanished": true}

// discoveryStore is the persistence surface of the handler (*db.Queries).
type discoveryStore interface {
	discovery.Store
	GetAWSCredential(ctx context.Context, id uuid.UUID) (db.AwsCredential, error)
	CreateDiscoverySource(ctx context.Context, arg db.CreateDiscoverySourceParams) (db.DiscoverySource, error)
	GetDiscoverySource(ctx context.Context, id uuid.UUID) (db.DiscoverySource, error)
	ClaimDiscoverySource(ctx context.Context, arg db.ClaimDiscoverySourceParams) (db.DiscoverySource, error)
	ReleaseDiscoveryScanLease(ctx context.Context, id uuid.UUID) error
	ListDiscoverySources(ctx context.Context, arg db.ListDiscoverySourcesParams) ([]db.DiscoverySource, error)
	CountDiscoverySources(ctx context.Context) (int64, error)
	UpdateDiscoverySource(ctx context.Context, arg db.UpdateDiscoverySourceParams) (db.DiscoverySource, error)
	DeleteDiscoverySource(ctx context.Context, id uuid.UUID) error
	CountDiscoveredResourcesBySource(ctx context.Context, sourceIds []uuid.UUID) ([]db.CountDiscoveredResourcesBySourceRow, error)
	ListDiscoveredResourcesFiltered(ctx context.Context, arg db.ListDiscoveredResourcesFilteredParams) ([]db.DiscoveredResource, error)
	CountDiscoveredResourcesFiltered(ctx context.Context, arg db.CountDiscoveredResourcesFilteredParams) (int64, error)
	GetDiscoveredResourcesByIDs(ctx context.Context, arg db.GetDiscoveredResourcesByIDsParams) ([]db.DiscoveredResource, error)
	SetDiscoveredResourceStates(ctx context.Context, arg db.SetDiscoveredResourceStatesParams) (int64, error)
}

// DiscoveryService is the scanning engine the handler drives.
type DiscoveryService interface {
	Trigger(ctx context.Context, id uuid.UUID) error
	Preview(ctx context.Context, src discovery.Source) (discovery.PreviewResult, error)
	CallerIdentity(ctx context.Context, src discovery.Source) (discovery.Identity, error)
}

// DiscoveryEngine combines the runner and the scan service.
type DiscoveryEngine struct {
	*discovery.Runner
	*discovery.Service
}

// DiscoveryHandler manages ALB/NLB discovery sources and their resources.
type DiscoveryHandler struct {
	store        discoveryStore
	engine       DiscoveryService
	creator      discovery.MonitorCreator
	key          []byte
	testSlots    chan struct{}
	previewSlots chan struct{}
}

// NewDiscoveryHandler creates the handler. store is normally *db.Queries.
func NewDiscoveryHandler(store discoveryStore, engine DiscoveryService, creator discovery.MonitorCreator, key []byte) *DiscoveryHandler {
	return &DiscoveryHandler{
		store: store, engine: engine, creator: creator, key: key,
		testSlots:    make(chan struct{}, discoveryTestSlots),
		previewSlots: make(chan struct{}, discoveryPreviewSlots),
	}
}

// Register mounts the routes on a protected group.
func (h *DiscoveryHandler) Register(rg *gin.RouterGroup) {
	g := rg.Group("/discovery-sources")
	g.GET("", h.List)
	g.POST("", h.Create)
	g.POST("/preview", h.Preview)
	g.GET("/:id", h.Get)
	g.PUT("/:id", h.Update)
	g.DELETE("/:id", h.Delete)
	g.POST("/:id/scan", h.Scan)
	g.POST("/:id/test", h.Test)
	g.GET("/:id/resources", h.ListResources)
	g.POST("/:id/resources/import", h.ImportResources)
	g.POST("/:id/resources/ignore", h.Ignore)
	g.POST("/:id/resources/unignore", h.Unignore)
}

// ---- request / response ----

type discoverySourceRequest struct {
	SourceID            *uuid.UUID            `json:"source_id"` // preview only
	Name                string                `json:"name"`
	Enabled             *bool                 `json:"enabled"`
	Mode                string                `json:"mode"`
	AWSCredentialID     *uuid.UUID            `json:"aws_credential_id"`
	RoleARN             *string               `json:"role_arn"`
	ExternalID          *string               `json:"external_id"`
	Regions             []string              `json:"regions"`
	LBTypes             []string              `json:"lb_types"`
	Schemes             []string              `json:"schemes"`
	IncludeTags         []discovery.TagFilter `json:"include_tags"`
	ExcludeTags         []discovery.TagFilter `json:"exclude_tags"`
	ScanIntervalSeconds *int                  `json:"scan_interval_seconds"`
	MaxMonitors         *int                  `json:"max_monitors"`
	MonitorTemplate     json.RawMessage       `json:"monitor_template"`
	AllowHostTag        *bool                 `json:"allow_host_tag"`
}

type discoverySourceResponse struct {
	ID                   uuid.UUID             `json:"id"`
	Name                 string                `json:"name"`
	Enabled              bool                  `json:"enabled"`
	Mode                 string                `json:"mode"`
	AWSCredentialID      uuid.UUID             `json:"aws_credential_id"`
	RoleARN              *string               `json:"role_arn"`
	ExternalIDConfigured bool                  `json:"external_id_configured"`
	Regions              []string              `json:"regions"`
	LBTypes              []string              `json:"lb_types"`
	Schemes              []string              `json:"schemes"`
	IncludeTags          []discovery.TagFilter `json:"include_tags"`
	ExcludeTags          []discovery.TagFilter `json:"exclude_tags"`
	ScanIntervalSeconds  int32                 `json:"scan_interval_seconds"`
	MaxMonitors          int32                 `json:"max_monitors"`
	MonitorTemplate      discovery.Template    `json:"monitor_template"`
	AllowHostTag         bool                  `json:"allow_host_tag"`
	ResourceCounts       map[string]int64      `json:"resource_counts"`
	Scanning             bool                  `json:"scanning"`
	LastScanAt           *time.Time            `json:"last_scan_at"`
	LastScanStatus       *string               `json:"last_scan_status"`
	LastScanError        *string               `json:"last_scan_error"`
	CreatedAt            time.Time             `json:"created_at"`
	UpdatedAt            time.Time             `json:"updated_at"`
}

type discoveryResourceResponse struct {
	ID                uuid.UUID         `json:"id"`
	SourceID          uuid.UUID         `json:"source_id"`
	AccountID         string            `json:"account_id"`
	Region            string            `json:"region"`
	LBARN             string            `json:"lb_arn"`
	LBName            string            `json:"lb_name"`
	LBType            string            `json:"lb_type"`
	Scheme            string            `json:"scheme"`
	DNSName           string            `json:"dns_name"`
	ListenerARN       string            `json:"listener_arn"`
	Protocol          string            `json:"protocol"`
	Port              int32             `json:"port"`
	Host              *string           `json:"host"`
	HealthPath        *string           `json:"health_path"`
	Tags              map[string]string `json:"tags"`
	State             string            `json:"state"`
	MonitorID         *uuid.UUID        `json:"monitor_id"`
	PausedByDiscovery bool              `json:"paused_by_discovery"`
	FirstSeenAt       time.Time         `json:"first_seen_at"`
	LastSeenAt        time.Time         `json:"last_seen_at"`
}

func emptyCounts() map[string]int64 {
	return map[string]int64{"new": 0, "ignored": 0, "monitored": 0, "vanished": 0}
}

func normalizeFilters(f []discovery.TagFilter) []discovery.TagFilter {
	out := make([]discovery.TagFilter, 0, len(f))
	for _, x := range f {
		if x.Values == nil {
			x.Values = []string{}
		}
		out = append(out, x)
	}
	return out
}

func decodeFiltersRow(raw json.RawMessage) []discovery.TagFilter {
	var f []discovery.TagFilter
	_ = json.Unmarshal(raw, &f)
	return normalizeFilters(f)
}

func toDiscoverySourceResponse(r db.DiscoverySource, counts map[string]int64) discoverySourceResponse {
	tpl, err := discovery.ParseTemplate(r.MonitorTemplate)
	if err != nil {
		tpl, _ = discovery.ParseTemplate(nil)
	}
	if counts == nil {
		counts = emptyCounts()
	}
	resp := discoverySourceResponse{
		ID: r.ID, Name: r.Name, Enabled: r.Enabled, Mode: r.Mode, AWSCredentialID: r.AwsCredentialID, RoleARN: r.RoleArn,
		ExternalIDConfigured: len(r.ExternalIDEnc) > 0, Regions: r.Regions, LBTypes: r.LbTypes, Schemes: r.Schemes,
		IncludeTags: decodeFiltersRow(r.IncludeTags), ExcludeTags: decodeFiltersRow(r.ExcludeTags),
		ScanIntervalSeconds: r.ScanIntervalSeconds, MaxMonitors: r.MaxMonitors, MonitorTemplate: tpl, AllowHostTag: r.AllowHostTag, ResourceCounts: counts,
		LastScanStatus: r.LastScanStatus, LastScanError: r.LastScanError, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.LastScanAt.Valid {
		t := r.LastScanAt.Time
		resp.LastScanAt = &t
	}
	resp.Scanning = r.ScanLockedUntil.Valid && r.ScanLockedUntil.Time.After(time.Now())
	return resp
}

func toDiscoveryResourceResponse(r db.DiscoveredResource) discoveryResourceResponse {
	tags := map[string]string{}
	_ = json.Unmarshal(r.Tags, &tags)
	resp := discoveryResourceResponse{
		ID: r.ID, SourceID: r.SourceID, AccountID: r.AccountID, Region: r.Region, LBARN: r.LbArn, LBName: r.LbName, LBType: r.LbType,
		Scheme: r.Scheme, DNSName: r.DnsName, ListenerARN: r.ListenerArn, Protocol: r.Protocol, Port: r.Port, Host: r.Host,
		HealthPath: r.HealthPath, Tags: tags, State: r.State, PausedByDiscovery: r.PausedByDiscovery,
		FirstSeenAt: r.FirstSeenAt, LastSeenAt: r.LastSeenAt,
	}
	if r.MonitorID.Valid {
		id := uuid.UUID(r.MonitorID.Bytes)
		resp.MonitorID = &id
	}
	return resp
}

// ---- helpers ----

// decodeLimitedJSON strictly decodes one JSON value from a size-limited body.
func decodeLimitedJSON(c *gin.Context, dst any, limit int64) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		if _, tailErr := dec.Token(); !errors.Is(tailErr, io.EOF) {
			err = tailErr
			if err == nil {
				err = errors.New("trailing data")
			}
		}
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			apiError(c, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body is too large")
			return false
		}
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "invalid request body")
		return false
	}
	return true
}

func parseDiscoveryID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		apiError(c, http.StatusBadRequest, "INVALID_ID", "id must be a valid UUID")
		return uuid.Nil, false
	}
	return id, true
}

// loadSource fetches a source row, writing the error response on failure.
func (h *DiscoveryHandler) loadSource(c *gin.Context, id uuid.UUID) (db.DiscoverySource, bool) {
	row, err := h.store.GetDiscoverySource(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			apiError(c, http.StatusNotFound, "NOT_FOUND", "discovery source not found")
		} else {
			apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to load discovery source")
		}
		return db.DiscoverySource{}, false
	}
	return row, true
}

func (h *DiscoveryHandler) decrypt(b []byte) ([]byte, error) { return crypto.Decrypt(h.key, b) }

// loadDecoded fetches and decodes a source (including its external id).
func (h *DiscoveryHandler) loadDecoded(c *gin.Context, id uuid.UUID) (db.DiscoverySource, discovery.Source, bool) {
	row, ok := h.loadSource(c, id)
	if !ok {
		return row, discovery.Source{}, false
	}
	src, err := discovery.SourceFromRow(row, h.decrypt)
	if err != nil {
		apiError(c, http.StatusInternalServerError, "ENCRYPTION_ERROR", "failed to decrypt discovery source secrets")
		return row, discovery.Source{}, false
	}
	return row, src, true
}

type validatedSource struct {
	src          discovery.Source
	includeJSON  json.RawMessage
	excludeJSON  json.RawMessage
	templateJSON json.RawMessage
	// externalID is nil when the request did not mention it.
	externalID *string
}

// validate checks a request body. requireName is false for drafts.
func (h *DiscoveryHandler) validate(c *gin.Context, req discoverySourceRequest, requireName bool) (validatedSource, bool) {
	fail := func(msg string) (validatedSource, bool) {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", msg)
		return validatedSource{}, false
	}
	var v validatedSource
	name := "draft"
	if requireName || req.Name != "" {
		n, msg := validateAWSName(req.Name)
		if msg != "" {
			return fail(msg)
		}
		name = n
	}
	if err := discovery.ValidateMode(req.Mode); err != nil {
		return fail(err.Error())
	}
	if req.AWSCredentialID == nil {
		return fail("aws_credential_id is required")
	}
	if err := discovery.ValidateRegions(req.Regions); err != nil {
		return fail(err.Error())
	}
	role := ""
	if req.RoleARN != nil && *req.RoleARN != "" {
		if err := discovery.ValidateRoleARN(*req.RoleARN); err != nil {
			return fail(err.Error())
		}
		role = *req.RoleARN
	}
	if req.ExternalID != nil && *req.ExternalID != "" {
		if role == "" {
			return fail("external_id requires role_arn")
		}
		if err := discovery.ValidateExternalID(*req.ExternalID); err != nil {
			return fail(err.Error())
		}
	}
	lbTypes := req.LBTypes
	if lbTypes == nil {
		lbTypes = []string{"application", "network"}
	}
	if err := discovery.ValidateLBTypes(lbTypes); err != nil {
		return fail(err.Error())
	}
	schemes := req.Schemes
	if schemes == nil {
		schemes = []string{"internet-facing"}
	}
	if err := discovery.ValidateSchemes(schemes); err != nil {
		return fail(err.Error())
	}
	if err := discovery.ValidateTagFilters(req.IncludeTags); err != nil {
		return fail("include_tags: " + err.Error())
	}
	if err := discovery.ValidateTagFilters(req.ExcludeTags); err != nil {
		return fail("exclude_tags: " + err.Error())
	}
	interval := 3600
	if req.ScanIntervalSeconds != nil {
		interval = *req.ScanIntervalSeconds
	}
	if err := discovery.ValidateScanInterval(interval); err != nil {
		return fail(err.Error())
	}
	maxMon := 100
	if req.MaxMonitors != nil {
		maxMon = *req.MaxMonitors
	}
	if err := discovery.ValidateMaxMonitors(maxMon); err != nil {
		return fail(err.Error())
	}
	tpl, err := discovery.ParseTemplate(req.MonitorTemplate)
	if err != nil {
		return fail(err.Error())
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	include, exclude := normalizeFilters(req.IncludeTags), normalizeFilters(req.ExcludeTags)
	v.includeJSON, _ = json.Marshal(include)
	v.excludeJSON, _ = json.Marshal(exclude)
	v.templateJSON = tpl.JSON()
	allowHost := req.AllowHostTag != nil && *req.AllowHostTag
	v.externalID = req.ExternalID
	v.src = discovery.Source{
		Name: name, Enabled: enabled, Mode: req.Mode, CredentialID: *req.AWSCredentialID, RoleARN: role,
		Regions: req.Regions, LBTypes: lbTypes, Schemes: schemes, Include: include, Exclude: exclude,
		ScanInterval: interval, MaxMonitors: maxMon, Template: tpl, AllowHostTag: allowHost,
	}
	if req.ExternalID != nil {
		v.src.ExternalID = *req.ExternalID
	}
	return v, true
}

// checkCredential verifies the referenced AWS credential exists.
func (h *DiscoveryHandler) checkCredential(c *gin.Context, id uuid.UUID) bool {
	if _, err := h.store.GetAWSCredential(c.Request.Context(), id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "aws_credential_id does not exist")
		} else {
			apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to check AWS credential")
		}
		return false
	}
	return true
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (h *DiscoveryHandler) writeStoreError(c *gin.Context, err error, what string) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		apiError(c, http.StatusNotFound, "NOT_FOUND", "discovery source not found")
	case isPGCode(err, "23505"):
		apiError(c, http.StatusConflict, "NAME_CONFLICT", "a discovery source with this name already exists")
	case isPGCode(err, "23503"):
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "aws_credential_id does not exist")
	default:
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to "+what+" discovery source")
	}
}

func (h *DiscoveryHandler) countsFor(ctx context.Context, ids []uuid.UUID) map[uuid.UUID]map[string]int64 {
	out := map[uuid.UUID]map[string]int64{}
	for _, id := range ids {
		out[id] = emptyCounts()
	}
	rows, err := h.store.CountDiscoveredResourcesBySource(ctx, ids)
	if err != nil {
		return out
	}
	for _, r := range rows {
		if m, ok := out[r.SourceID]; ok {
			m[r.State] = r.Total
		}
	}
	return out
}

// ---- CRUD ----

// List handles GET /discovery-sources.
func (h *DiscoveryHandler) List(c *gin.Context) {
	page, limit := parsePagination(c)
	ctx := c.Request.Context()
	rows, err := h.store.ListDiscoverySources(ctx, db.ListDiscoverySourcesParams{Limit: int32(limit), Offset: int32((page - 1) * limit)})
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to list discovery sources")
		return
	}
	total, err := h.store.CountDiscoverySources(ctx)
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to list discovery sources")
		return
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	counts := h.countsFor(ctx, ids)
	items := make([]discoverySourceResponse, 0, len(rows))
	for _, r := range rows {
		items = append(items, toDiscoverySourceResponse(r, counts[r.ID]))
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": total, "page": page, "limit": limit, "total_pages": int((total + int64(limit) - 1) / int64(limit))})
}

// Get handles GET /discovery-sources/:id.
func (h *DiscoveryHandler) Get(c *gin.Context) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	row, ok := h.loadSource(c, id)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, toDiscoverySourceResponse(row, h.countsFor(c.Request.Context(), []uuid.UUID{id})[id]))
}

// Create handles POST /discovery-sources.
func (h *DiscoveryHandler) Create(c *gin.Context) {
	var req discoverySourceRequest
	if !decodeLimitedJSON(c, &req, discoveryMaxBody) {
		return
	}
	if req.SourceID != nil {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "source_id is only valid for preview")
		return
	}
	v, ok := h.validate(c, req, true)
	if !ok || !h.checkCredential(c, v.src.CredentialID) {
		return
	}
	var extEnc []byte
	if v.externalID != nil && *v.externalID != "" {
		enc, err := crypto.Encrypt(h.key, []byte(*v.externalID))
		if err != nil {
			apiError(c, http.StatusInternalServerError, "ENCRYPTION_ERROR", "failed to encrypt external id")
			return
		}
		extEnc = enc
	}
	row, err := h.store.CreateDiscoverySource(c.Request.Context(), db.CreateDiscoverySourceParams{
		Name: v.src.Name, Enabled: v.src.Enabled, Mode: v.src.Mode, AwsCredentialID: v.src.CredentialID,
		RoleArn: nonEmptyPtr(v.src.RoleARN), ExternalIDEnc: extEnc, Regions: v.src.Regions, LbTypes: v.src.LBTypes, Schemes: v.src.Schemes,
		IncludeTags: v.includeJSON, ExcludeTags: v.excludeJSON, ScanIntervalSeconds: int32(v.src.ScanInterval),
		MaxMonitors: int32(v.src.MaxMonitors), MonitorTemplate: v.templateJSON, AllowHostTag: v.src.AllowHostTag,
	})
	if err != nil {
		h.writeStoreError(c, err, "create")
		return
	}
	slog.Info("discovery source created", "id", row.ID, "name", row.Name)
	c.JSON(http.StatusCreated, toDiscoverySourceResponse(row, nil))
}

// Update handles PUT /discovery-sources/:id (full replace; external_id
// omitted keeps the stored value, "" clears it).
func (h *DiscoveryHandler) Update(c *gin.Context) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	var req discoverySourceRequest
	if !decodeLimitedJSON(c, &req, discoveryMaxBody) {
		return
	}
	if req.SourceID != nil {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "source_id is only valid for preview")
		return
	}
	existing, ok := h.loadSource(c, id)
	if !ok {
		return
	}
	v, ok := h.validate(c, req, true)
	if !ok || !h.checkCredential(c, v.src.CredentialID) {
		return
	}
	extEnc := existing.ExternalIDEnc
	switch {
	case v.src.RoleARN == "":
		extEnc = nil
	case v.externalID == nil:
		// Keep the stored external id only for the role it was set for; it is
		// never sent to a different role's trust policy.
		if existing.RoleArn == nil || *existing.RoleArn != v.src.RoleARN {
			extEnc = nil
		}
	case *v.externalID == "":
		extEnc = nil
	default:
		enc, err := crypto.Encrypt(h.key, []byte(*v.externalID))
		if err != nil {
			apiError(c, http.StatusInternalServerError, "ENCRYPTION_ERROR", "failed to encrypt external id")
			return
		}
		extEnc = enc
	}
	row, err := h.store.UpdateDiscoverySource(c.Request.Context(), db.UpdateDiscoverySourceParams{
		ID: id, Name: v.src.Name, Enabled: v.src.Enabled, Mode: v.src.Mode, AwsCredentialID: v.src.CredentialID,
		RoleArn: nonEmptyPtr(v.src.RoleARN), ExternalIDEnc: extEnc, Regions: v.src.Regions, LbTypes: v.src.LBTypes, Schemes: v.src.Schemes,
		IncludeTags: v.includeJSON, ExcludeTags: v.excludeJSON, ScanIntervalSeconds: int32(v.src.ScanInterval),
		MaxMonitors: int32(v.src.MaxMonitors), MonitorTemplate: v.templateJSON, AllowHostTag: v.src.AllowHostTag,
	})
	if err != nil {
		h.writeStoreError(c, err, "update")
		return
	}
	slog.Info("discovery source updated", "id", row.ID, "name", row.Name)
	c.JSON(http.StatusOK, toDiscoverySourceResponse(row, h.countsFor(c.Request.Context(), []uuid.UUID{id})[id]))
}

// Delete handles DELETE /discovery-sources/:id. Monitors created by the
// source are kept; only the links are removed.
func (h *DiscoveryHandler) Delete(c *gin.Context) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	row, ok := h.loadSource(c, id)
	if !ok {
		return
	}
	if err := h.store.DeleteDiscoverySource(c.Request.Context(), id); err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to delete discovery source")
		return
	}
	slog.Info("discovery source deleted", "id", row.ID, "name", row.Name)
	c.Status(http.StatusNoContent)
}

// ---- scan / test / preview ----

// Scan handles POST /discovery-sources/:id/scan.
func (h *DiscoveryHandler) Scan(c *gin.Context) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	err := h.engine.Trigger(c.Request.Context(), id)
	switch {
	case err == nil:
		c.JSON(http.StatusAccepted, gin.H{"status": "started"})
	case errors.Is(err, discovery.ErrNotFound):
		apiError(c, http.StatusNotFound, "NOT_FOUND", "discovery source not found")
	case errors.Is(err, discovery.ErrInProgress):
		apiError(c, http.StatusConflict, "SCAN_IN_PROGRESS", "a scan of this source is already running")
	case errors.Is(err, discovery.ErrBusy):
		apiError(c, http.StatusTooManyRequests, "SCAN_BUSY", "all discovery scan workers are busy, try again shortly")
	case errors.Is(err, discovery.ErrNotRunning):
		apiError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "the discovery scanner is not running")
	default:
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to start scan")
	}
}

// writeAWSCheckError maps a credential/identity failure to the API error.
func writeAWSCheckError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, awscreds.ErrNotFound):
		apiError(c, http.StatusNotFound, "NOT_FOUND", "AWS credential not found")
	case errors.Is(err, awscreds.ErrDecrypt):
		apiError(c, http.StatusInternalServerError, "ENCRYPTION_ERROR", "failed to decrypt credential")
	case errors.Is(err, awscreds.ErrLoad):
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to load AWS credential")
	case isAWSAuthError(err):
		apiError(c, http.StatusUnprocessableEntity, "AWS_AUTH_FAILED", "AWS rejected the credential or role")
	default:
		apiError(c, http.StatusBadGateway, "AWS_UNREACHABLE", "AWS could not be reached")
	}
}

// Test handles POST /discovery-sources/:id/test.
func (h *DiscoveryHandler) Test(c *gin.Context) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	select {
	case h.testSlots <- struct{}{}:
		defer func() { <-h.testSlots }()
	default:
		apiError(c, http.StatusTooManyRequests, "TEST_BUSY", "too many discovery tests in progress")
		return
	}
	_, src, ok := h.loadDecoded(c, id)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), discoveryTestTimeout)
	defer cancel()
	ident, err := h.engine.CallerIdentity(ctx, src)
	if err != nil {
		slog.Info("discovery source tested", "id", id, "ok", false)
		writeAWSCheckError(c, err)
		return
	}
	slog.Info("discovery source tested", "id", id, "ok", true)
	c.JSON(http.StatusOK, gin.H{"account_id": ident.AccountID, "arn": ident.ARN})
}

// Preview handles POST /discovery-sources/preview (draft, nothing stored).
func (h *DiscoveryHandler) Preview(c *gin.Context) {
	var req discoverySourceRequest
	if !decodeLimitedJSON(c, &req, discoveryMaxBody) {
		return
	}
	v, ok := h.validate(c, req, false)
	if !ok || !h.checkCredential(c, v.src.CredentialID) {
		return
	}
	src := v.src
	if req.SourceID != nil {
		_, stored, ok := h.loadDecoded(c, *req.SourceID)
		if !ok {
			return
		}
		src.ID = stored.ID
		if req.ExternalID == nil && src.RoleARN != "" && src.RoleARN == stored.RoleARN {
			src.ExternalID = stored.ExternalID
		}
	}
	select {
	case h.previewSlots <- struct{}{}:
		defer func() { <-h.previewSlots }()
	default:
		apiError(c, http.StatusTooManyRequests, "TEST_BUSY", "too many discovery previews in progress")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), discoveryPreviewTime)
	defer cancel()
	res, err := h.engine.Preview(ctx, src)
	if err != nil {
		apiError(c, http.StatusBadGateway, "AWS_UNREACHABLE", "AWS could not be reached")
		return
	}
	c.JSON(http.StatusOK, res)
}

// ---- resources ----

// ListResources handles GET /discovery-sources/:id/resources.
func (h *DiscoveryHandler) ListResources(c *gin.Context) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	state := c.Query("state")
	if state != "" && !discoveryStates[state] {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "state must be one of: new, ignored, monitored, vanished")
		return
	}
	if _, ok := h.loadSource(c, id); !ok {
		return
	}
	page, limit := parsePagination(c)
	ctx := c.Request.Context()
	rows, err := h.store.ListDiscoveredResourcesFiltered(ctx, db.ListDiscoveredResourcesFilteredParams{
		SourceID: id, State: state, PageLimit: int32(limit), PageOffset: int32((page - 1) * limit),
	})
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to list discovered resources")
		return
	}
	total, err := h.store.CountDiscoveredResourcesFiltered(ctx, db.CountDiscoveredResourcesFilteredParams{SourceID: id, State: state})
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to list discovered resources")
		return
	}
	items := make([]discoveryResourceResponse, 0, len(rows))
	for _, r := range rows {
		items = append(items, toDiscoveryResourceResponse(r))
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": total, "page": page, "limit": limit, "total_pages": int((total + int64(limit) - 1) / int64(limit))})
}

type resourceIDsRequest struct {
	ResourceIDs []uuid.UUID `json:"resource_ids"`
}

// parseResourceIDs decodes 1..100 unique resource ids.
func parseResourceIDs(c *gin.Context) ([]uuid.UUID, bool) {
	var req resourceIDsRequest
	if !decodeLimitedJSON(c, &req, discoveryMaxBody) {
		return nil, false
	}
	if len(req.ResourceIDs) < 1 || len(req.ResourceIDs) > discoveryMaxIDs {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "resource_ids must contain between 1 and 100 ids")
		return nil, false
	}
	seen := map[uuid.UUID]bool{}
	ids := make([]uuid.UUID, 0, len(req.ResourceIDs))
	for _, id := range req.ResourceIDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, true
}

// ImportResources handles POST /discovery-sources/:id/resources/import.
func (h *DiscoveryHandler) ImportResources(c *gin.Context) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	ids, ok := parseResourceIDs(c)
	if !ok {
		return
	}
	_, src, ok := h.loadDecoded(c, id)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	// Hold the source lease so an import cannot run beside a scan (or another
	// import) and create the same monitor twice.
	if _, err := h.store.ClaimDiscoverySource(ctx, db.ClaimDiscoverySourceParams{ID: id, LeaseSeconds: importLeaseSeconds}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			apiError(c, http.StatusConflict, "SCAN_IN_PROGRESS", "a scan or import of this source is already running")
		} else {
			apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to lock discovery source")
		}
		return
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discoveryTestTimeout)
		defer cancel()
		if err := h.store.ReleaseDiscoveryScanLease(rctx, id); err != nil {
			slog.Error("discovery: cannot release import lease", "source", id)
		}
	}()
	rows, err := h.store.GetDiscoveredResourcesByIDs(ctx, db.GetDiscoveredResourcesByIDsParams{SourceID: id, Ids: ids})
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to load discovered resources")
		return
	}
	found := map[uuid.UUID]bool{}
	for _, r := range rows {
		found[r.ID] = true
	}
	res, err := discovery.ImportResources(ctx, h.store, h.creator, src, rows)
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to import discovered resources")
		return
	}
	for _, rid := range ids {
		if !found[rid] {
			res.Skipped = append(res.Skipped, discovery.ImportSkipped{ResourceID: rid, Reason: "resource not found"})
		}
	}
	slog.Info("discovery resources imported", "source", id, "created", len(res.Created), "skipped", len(res.Skipped))
	c.JSON(http.StatusOK, res)
}

func (h *DiscoveryHandler) setState(c *gin.Context, newState string, from []string) {
	id, ok := parseDiscoveryID(c)
	if !ok {
		return
	}
	ids, ok := parseResourceIDs(c)
	if !ok {
		return
	}
	if _, ok := h.loadSource(c, id); !ok {
		return
	}
	n, err := h.store.SetDiscoveredResourceStates(c.Request.Context(), db.SetDiscoveredResourceStatesParams{
		SourceID: id, Ids: ids, NewState: newState, FromStates: from,
	})
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to update discovered resources")
		return
	}
	c.JSON(http.StatusOK, gin.H{"updated": n})
}

// Ignore handles POST /discovery-sources/:id/resources/ignore.
func (h *DiscoveryHandler) Ignore(c *gin.Context) { h.setState(c, "ignored", []string{"new"}) }

// Unignore handles POST /discovery-sources/:id/resources/unignore.
func (h *DiscoveryHandler) Unignore(c *gin.Context) { h.setState(c, "new", []string{"ignored"}) }
