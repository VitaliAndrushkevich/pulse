package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	"github.com/VitaliAndrushkevich/pulse/internal/crypto"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

const (
	awsCredentialMaxBody     = 4 << 10 // 4 KiB is far above any valid request
	awsCredentialNameMax     = 100
	awsCredentialTestTimeout = 10 * time.Second
	awsCredentialTestSlots   = 4
	awsCredentialTestRegion  = "us-east-1" // STS GetCallerIdentity works with any region's credentials
)

var (
	awsAccessKeyIDPattern = regexp.MustCompile(`^AKIA[A-Z0-9]{16}$`)
	awsSecretKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9/+=]{40}$`)
)

// awsCredentialStore is the subset of *db.Queries used by the handler.
type awsCredentialStore interface {
	CreateAWSCredential(ctx context.Context, arg db.CreateAWSCredentialParams) (db.AwsCredential, error)
	GetAWSCredential(ctx context.Context, id uuid.UUID) (db.AwsCredential, error)
	ListAWSCredentials(ctx context.Context, arg db.ListAWSCredentialsParams) ([]db.AwsCredential, error)
	CountAWSCredentials(ctx context.Context) (int64, error)
	UpdateAWSCredentialName(ctx context.Context, arg db.UpdateAWSCredentialNameParams) (db.AwsCredential, error)
	UpdateAWSCredentialPair(ctx context.Context, arg db.UpdateAWSCredentialPairParams) (db.AwsCredential, error)
	DeleteAWSCredential(ctx context.Context, id uuid.UUID) (db.DeleteAWSCredentialRow, error)
}

// AWSIdentity is the result of sts:GetCallerIdentity.
type AWSIdentity struct {
	AccountID string
	ARN       string
}

// AWSIdentityFunc resolves the caller identity for a config. Replaceable in tests.
type AWSIdentityFunc func(ctx context.Context, cfg aws.Config) (AWSIdentity, error)

// AWSCredentialHandler manages stored AWS access keys.
type AWSCredentialHandler struct {
	store     awsCredentialStore
	key       []byte
	identity  AWSIdentityFunc
	testSlots chan struct{}
}

// NewAWSCredentialHandler creates the handler. store is normally *db.Queries.
func NewAWSCredentialHandler(store awsCredentialStore, key []byte) *AWSCredentialHandler {
	return &AWSCredentialHandler{
		store:     store,
		key:       key,
		identity:  callerIdentity,
		testSlots: make(chan struct{}, awsCredentialTestSlots),
	}
}

// SetIdentityFunc overrides the STS call (tests).
func (h *AWSCredentialHandler) SetIdentityFunc(f AWSIdentityFunc) { h.identity = f }

// Register mounts the routes on a protected group.
func (h *AWSCredentialHandler) Register(rg *gin.RouterGroup) {
	g := rg.Group("/aws-credentials")
	g.GET("", h.List)
	g.POST("", h.Create)
	g.GET("/:id", h.Get)
	g.PUT("/:id", h.Update)
	g.DELETE("/:id", h.Delete)
	g.POST("/:id/test", h.Test)
}

type awsCredentialResponse struct {
	ID               uuid.UUID `json:"id"`
	Name             string    `json:"name"`
	AccessKeyIDHint  string    `json:"access_key_id_hint"`
	SecretConfigured bool      `json:"secret_configured"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func toAWSCredentialResponse(r db.AwsCredential) awsCredentialResponse {
	return awsCredentialResponse{ID: r.ID, Name: r.Name, AccessKeyIDHint: r.AccessKeyIDHint, SecretConfigured: true, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

type awsCredentialRequest struct {
	Name            string  `json:"name"`
	AccessKeyID     *string `json:"access_key_id"`
	SecretAccessKey *string `json:"secret_access_key"`
}

func (h *AWSCredentialHandler) decodeBody(c *gin.Context) (awsCredentialRequest, bool) {
	var req awsCredentialRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, awsCredentialMaxBody)
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			apiError(c, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body is too large")
			return req, false
		}
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "invalid request body")
		return req, false
	}
	// Reject trailing data after the JSON value (e.g. `{}{}`).
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			apiError(c, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body is too large")
			return req, false
		}
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "invalid request body")
		return req, false
	}
	return req, true
}

// validateAWSName returns the trimmed name or a fixed error message.
func validateAWSName(name string) (string, string) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n < 1 || n > awsCredentialNameMax {
		return "", "name must be between 1 and 100 characters"
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", "name contains invalid characters"
		}
	}
	if strings.Contains(strings.ToUpper(name), "[REDACTED]") {
		return "", "name contains a reserved placeholder"
	}
	return name, ""
}

// validateAWSPair returns a fixed error message for an invalid key pair.
func validateAWSPair(keyID, secret string) string {
	if strings.Contains(keyID, "[REDACTED]") || strings.Contains(secret, "[REDACTED]") {
		return "credential contains a reserved placeholder"
	}
	if strings.HasPrefix(keyID, "ASIA") {
		return "temporary (ASIA) access keys are not supported; use a long-lived IAM user access key"
	}
	if !awsAccessKeyIDPattern.MatchString(keyID) {
		return "access_key_id has an invalid format"
	}
	if !awsSecretKeyPattern.MatchString(secret) {
		return "secret_access_key has an invalid format"
	}
	return ""
}

func awsKeyHint(keyID string) string {
	return keyID[:4] + "..." + keyID[len(keyID)-4:]
}

func (h *AWSCredentialHandler) encryptPair(keyID, secret string) (idEnc, secEnc []byte, err error) {
	if idEnc, err = crypto.Encrypt(h.key, []byte(keyID)); err != nil {
		return nil, nil, err
	}
	if secEnc, err = crypto.Encrypt(h.key, []byte(secret)); err != nil {
		return nil, nil, err
	}
	return idEnc, secEnc, nil
}

func isPGCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func parseAWSCredentialID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		apiError(c, http.StatusBadRequest, "INVALID_ID", "id must be a valid UUID")
		return uuid.Nil, false
	}
	return id, true
}

// List handles GET /aws-credentials.
func (h *AWSCredentialHandler) List(c *gin.Context) {
	page, limit := parsePagination(c)
	rows, err := h.store.ListAWSCredentials(c.Request.Context(), db.ListAWSCredentialsParams{Limit: int32(limit), Offset: int32((page - 1) * limit)})
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to list AWS credentials")
		return
	}
	total, err := h.store.CountAWSCredentials(c.Request.Context())
	if err != nil {
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to list AWS credentials")
		return
	}
	items := make([]awsCredentialResponse, 0, len(rows))
	for _, r := range rows {
		items = append(items, toAWSCredentialResponse(r))
	}
	totalPages := int((total + int64(limit) - 1) / int64(limit))
	c.JSON(http.StatusOK, gin.H{"data": items, "total": total, "page": page, "limit": limit, "total_pages": totalPages})
}

// Get handles GET /aws-credentials/:id.
func (h *AWSCredentialHandler) Get(c *gin.Context) {
	id, ok := parseAWSCredentialID(c)
	if !ok {
		return
	}
	row, err := h.store.GetAWSCredential(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			apiError(c, http.StatusNotFound, "NOT_FOUND", "AWS credential not found")
			return
		}
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to get AWS credential")
		return
	}
	c.JSON(http.StatusOK, toAWSCredentialResponse(row))
}

// Create handles POST /aws-credentials.
func (h *AWSCredentialHandler) Create(c *gin.Context) {
	req, ok := h.decodeBody(c)
	if !ok {
		return
	}
	name, msg := validateAWSName(req.Name)
	if msg != "" {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", msg)
		return
	}
	if req.AccessKeyID == nil || req.SecretAccessKey == nil {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "access_key_id and secret_access_key are required")
		return
	}
	if msg := validateAWSPair(*req.AccessKeyID, *req.SecretAccessKey); msg != "" {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", msg)
		return
	}
	idEnc, secEnc, err := h.encryptPair(*req.AccessKeyID, *req.SecretAccessKey)
	if err != nil {
		apiError(c, http.StatusInternalServerError, "ENCRYPTION_ERROR", "failed to encrypt credential")
		return
	}
	row, err := h.store.CreateAWSCredential(c.Request.Context(), db.CreateAWSCredentialParams{
		Name: name, AccessKeyIDEnc: idEnc, SecretAccessKeyEnc: secEnc, AccessKeyIDHint: awsKeyHint(*req.AccessKeyID),
	})
	if err != nil {
		if isPGCode(err, "23505") {
			apiError(c, http.StatusConflict, "NAME_CONFLICT", "an AWS credential with this name already exists")
			return
		}
		apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to create AWS credential")
		return
	}
	slog.Info("aws credential created", "id", row.ID, "name", row.Name)
	c.JSON(http.StatusCreated, toAWSCredentialResponse(row))
}

// Update handles PUT /aws-credentials/:id.
func (h *AWSCredentialHandler) Update(c *gin.Context) {
	id, ok := parseAWSCredentialID(c)
	if !ok {
		return
	}
	req, ok := h.decodeBody(c)
	if !ok {
		return
	}
	name, msg := validateAWSName(req.Name)
	if msg != "" {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", msg)
		return
	}
	if (req.AccessKeyID == nil) != (req.SecretAccessKey == nil) {
		apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", "access_key_id and secret_access_key must be provided together")
		return
	}
	ctx := c.Request.Context()
	var row db.AwsCredential
	var err error
	if req.AccessKeyID == nil {
		row, err = h.store.UpdateAWSCredentialName(ctx, db.UpdateAWSCredentialNameParams{ID: id, Name: name})
	} else {
		if msg := validateAWSPair(*req.AccessKeyID, *req.SecretAccessKey); msg != "" {
			apiError(c, http.StatusBadRequest, "VALIDATION_ERROR", msg)
			return
		}
		idEnc, secEnc, encErr := h.encryptPair(*req.AccessKeyID, *req.SecretAccessKey)
		if encErr != nil {
			apiError(c, http.StatusInternalServerError, "ENCRYPTION_ERROR", "failed to encrypt credential")
			return
		}
		row, err = h.store.UpdateAWSCredentialPair(ctx, db.UpdateAWSCredentialPairParams{
			ID: id, Name: name, AccessKeyIDEnc: idEnc, SecretAccessKeyEnc: secEnc, AccessKeyIDHint: awsKeyHint(*req.AccessKeyID),
		})
	}
	if err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			apiError(c, http.StatusNotFound, "NOT_FOUND", "AWS credential not found")
		case isPGCode(err, "23505"):
			apiError(c, http.StatusConflict, "NAME_CONFLICT", "an AWS credential with this name already exists")
		default:
			apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to update AWS credential")
		}
		return
	}
	slog.Info("aws credential updated", "id", row.ID, "name", row.Name)
	c.JSON(http.StatusOK, toAWSCredentialResponse(row))
}

// Delete handles DELETE /aws-credentials/:id.
func (h *AWSCredentialHandler) Delete(c *gin.Context) {
	id, ok := parseAWSCredentialID(c)
	if !ok {
		return
	}
	deleted, err := h.store.DeleteAWSCredential(c.Request.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			apiError(c, http.StatusNotFound, "NOT_FOUND", "AWS credential not found")
		case isPGCode(err, "23503"):
			apiError(c, http.StatusConflict, "CREDENTIAL_IN_USE", "AWS credential is in use and cannot be deleted")
		default:
			apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to delete AWS credential")
		}
		return
	}
	slog.Info("aws credential deleted", "id", deleted.ID, "name", deleted.Name)
	c.Status(http.StatusNoContent)
}

// Test handles POST /aws-credentials/:id/test.
func (h *AWSCredentialHandler) Test(c *gin.Context) {
	id, ok := parseAWSCredentialID(c)
	if !ok {
		return
	}
	select {
	case h.testSlots <- struct{}{}:
		defer func() { <-h.testSlots }()
	default:
		apiError(c, http.StatusTooManyRequests, "TEST_BUSY", "too many AWS credential tests in progress")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), awsCredentialTestTimeout)
	defer cancel()

	var name string
	resolver := awscreds.New(awscreds.Options{
		Region: awsCredentialTestRegion,
		Loader: func(ctx context.Context, id uuid.UUID) (awscreds.Record, error) {
			row, err := h.store.GetAWSCredential(ctx, id)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return awscreds.Record{}, awscreds.ErrNotFound
				}
				return awscreds.Record{}, err
			}
			name = row.Name
			return awscreds.Record{AccessKeyIDEnc: row.AccessKeyIDEnc, SecretAccessKeyEnc: row.SecretAccessKeyEnc}, nil
		},
		Decrypter: func(ct []byte) ([]byte, error) { return crypto.Decrypt(h.key, ct) },
	})
	cfg, err := resolver.Config(ctx, &id)
	if err != nil {
		switch {
		case errors.Is(err, awscreds.ErrNotFound):
			apiError(c, http.StatusNotFound, "NOT_FOUND", "AWS credential not found")
		case errors.Is(err, awscreds.ErrDecrypt):
			apiError(c, http.StatusInternalServerError, "ENCRYPTION_ERROR", "failed to decrypt credential")
		default:
			apiError(c, http.StatusInternalServerError, "DB_ERROR", "failed to load AWS credential")
		}
		return
	}
	ident, err := h.identity(ctx, cfg)
	if err != nil {
		slog.Info("aws credential tested", "id", id, "name", name, "ok", false)
		if isAWSAuthError(err) {
			apiError(c, http.StatusUnprocessableEntity, "AWS_AUTH_FAILED", "AWS rejected the credential")
			return
		}
		apiError(c, http.StatusBadGateway, "AWS_UNREACHABLE", "AWS could not be reached")
		return
	}
	slog.Info("aws credential tested", "id", id, "name", name, "ok", true)
	c.JSON(http.StatusOK, gin.H{"account_id": ident.AccountID, "arn": ident.ARN})
}

// awsAuthErrorCodes are STS error codes meaning the credential itself was rejected.
var awsAuthErrorCodes = map[string]bool{
	"InvalidClientTokenId": true, "SignatureDoesNotMatch": true, "AccessDenied": true,
	"AccessDeniedException": true, "ExpiredToken": true, "ExpiredTokenException": true,
	"UnrecognizedClientException": true, "InvalidSignatureException": true, "IncompleteSignature": true,
	"MissingAuthenticationToken": true, "AuthFailure": true, "InvalidAccessKeyId": true,
}

func isAWSAuthError(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && awsAuthErrorCodes[apiErr.ErrorCode()]
}

func callerIdentity(ctx context.Context, cfg aws.Config) (AWSIdentity, error) {
	out, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return AWSIdentity{}, err
	}
	return AWSIdentity{AccountID: aws.ToString(out.Account), ARN: aws.ToString(out.Arn)}, nil
}
