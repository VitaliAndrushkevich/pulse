package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/crypto/bcrypt"

	"github.com/VitaliAndrushkevich/pulse/internal/api/handlers"
	"github.com/VitaliAndrushkevich/pulse/internal/api/middleware"
	"github.com/VitaliAndrushkevich/pulse/internal/discovery"
	"github.com/VitaliAndrushkevich/pulse/internal/frontend"
	"github.com/VitaliAndrushkevich/pulse/internal/heartbeat"
	"github.com/VitaliAndrushkevich/pulse/internal/hub"
	"github.com/VitaliAndrushkevich/pulse/internal/notification/native"
	smtpclient "github.com/VitaliAndrushkevich/pulse/internal/notification/smtp"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/VitaliAndrushkevich/pulse/internal/store/timescale"
	"github.com/VitaliAndrushkevich/pulse/internal/token"
)

// Deps holds shared dependencies injected into the router.
type Deps struct {
	Queries         *db.Queries
	Pool            *pgxpool.Pool
	SecretKey       []byte
	JWTSecret       []byte
	JWTExpiry       time.Duration
	TimescaleStore  *timescale.Store
	Metrics         *handlers.Metrics
	PromRegistry    *prometheus.Registry
	Hub             *hub.Hub
	SMTPClient      *smtpclient.Client // nil if SMTP not configured
	NativeDeliver   native.DeliverFn   // native providers incl. SNS; nil keeps the default (SNS fails closed)
	DevMode         bool
	OpenAPIDir      string // directory containing openapi.yaml, used for swagger in dev mode
	BaseURL         string // public base URL for notification links
	MetricsUser     string // Basic Auth username for /metrics (empty = no auth)
	MetricsPassword string // Basic Auth password for /metrics (empty = no auth)
	ResetAdmin      bool   // PULSE_RESET_ADMIN — re-enables setup flow for credential reset

	// Heartbeat subsystem (heartbeat-monitoring). All may be nil, in which case
	// heartbeat routes are still registered but metrics/dispatch are skipped.
	HeartbeatMetrics     *heartbeat.Metrics             // shared Prometheus gauges
	HeartbeatStateClear  handlers.HeartbeatStateClearer // notification dedup state clearer (StateTracker)
	PingDispatcher       handlers.PingDispatcher        // heartbeat ping notification seam (Phase 4)
	HeartbeatEventWriter timescale.HeartbeatEventWriter // heartbeat timeline event writer (may be nil)

	// ALB/NLB discovery. When DiscoveryEngine is nil the discovery routes are
	// not registered at all (fail closed).
	DiscoveryEngine  handlers.DiscoveryService
	DiscoveryCreator discovery.MonitorCreator
}

func NewRouter(deps Deps) *gin.Engine {
	r := gin.New()
	r.Use(middleware.Recovery())
	r.Use(middleware.SanitizedLogger())
	r.Use(requestIDMiddleware())

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status": "ok",
		})
	})

	// Swagger UI available only in dev mode (PULSE_DEV=true).
	if deps.DevMode {
		handlers.RegisterSwaggerRoutes(r, deps.OpenAPIDir)
	}

	// Prometheus metrics endpoint (TASK-026).
	// Protected by Basic Auth when PULSE_METRICS_USER and PULSE_METRICS_PASSWORD are set.
	if deps.PromRegistry != nil {
		handlers.RegisterMetricsRoute(r, deps.PromRegistry, deps.MetricsUser, deps.MetricsPassword)
	}

	// Authenticated WebSocket endpoint (TASK-030).
	// Auth is validated via ?token= query parameter before HTTP upgrade.
	if deps.Hub != nil {
		wsHandler := handlers.NewWSHandler(deps.Hub, deps.Queries, deps.JWTSecret, deps.BaseURL, deps.DevMode)
		r.GET("/ws", wsHandler.Handle)
	}

	v1 := r.Group("/api/v1")
	v1.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":    "ok",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		})
	})

	// Public auth endpoints (TASK-022).
	authHandler := handlers.NewAuthHandler(deps.Queries, deps.JWTSecret, deps.JWTExpiry)
	authHandler.Register(v1)

	// Initial setup endpoint — create first admin user (no auth required).
	// When ResetAdmin is true, the setup flow is re-enabled for credential reset.
	setupHandler := handlers.NewSetupHandler(deps.Queries, deps.JWTSecret, deps.JWTExpiry, deps.ResetAdmin, deps.Pool)
	setupHandler.Register(v1)

	// Protected group — requires valid JWT or Bearer API token.
	protected := v1.Group("")
	protected.Use(combinedAuth(deps.Queries, deps.JWTSecret), authorizeRequest())
	protected.GET("/auth/me", authHandler.Me)
	handlers.NewUserHandler(deps.Queries, deps.Pool).Register(protected)

	// Authenticated password change (password-reset spec, Req 4.1).
	protected.PUT("/auth/password", authHandler.ChangePassword)

	// Token management endpoints (TASK-011).
	tokenHandler := handlers.NewTokenHandler(deps.Queries)
	tokenHandler.Register(protected)

	// NOTE: Legacy /api/v1/secrets endpoints removed (secrets-and-auth-rework).
	// The secrets table is deprecated and will be dropped in migration 007.
	// Use /api/v1/monitors/{id}/credentials for monitor auth credentials instead.

	// Monitor CRUD (TASK-023).
	monitorHandler := handlers.NewMonitorHandler(deps.Queries, deps.Pool, deps.Hub)
	monitorHandler.Register(protected)

	// Monitor history (TASK-024).
	if deps.TimescaleStore != nil {
		historyHandler := handlers.NewHistoryHandler(deps.Queries, deps.TimescaleStore)
		historyHandler.Register(protected)
	}

	// Incidents (TASK-025).
	incidentHandler := handlers.NewIncidentHandler(deps.Queries)
	incidentHandler.Register(protected)

	// Monitor credentials (secrets-and-auth-rework).
	credentialHandler := handlers.NewCredentialHandler(deps.Queries, deps.SecretKey)
	credentialHandler.Register(protected)

	// AWS credentials (admin-only, including GET; see authorizeRequest).
	handlers.NewAWSCredentialHandler(deps.Queries, deps.SecretKey).Register(protected)

	// ALB/NLB discovery sources (admin session only; see authorizeRequest).
	if deps.DiscoveryEngine != nil {
		handlers.NewDiscoveryHandler(deps.Queries, deps.DiscoveryEngine, deps.DiscoveryCreator, deps.SecretKey).Register(protected)
	}

	// Monitor stats — uptime percentages + SSL info (Kuma-style details).
	monitorStatsHandler := handlers.NewMonitorStatsHandler(deps.Queries)
	monitorStatsHandler.Register(protected)

	// Tag autocomplete endpoints (monitor-tagging).
	tagHandler := handlers.NewTagHandler(deps.Queries)
	tagHandler.Register(protected)

	// Dashboard aggregate summary (dashboard-refactor).
	dashboardHandler := handlers.NewDashboardHandler(deps.Queries, deps.Pool)
	dashboardHandler.Register(protected)

	// Notification channels and bindings (notification-channels).
	notifChannelHandler := handlers.NewNotificationChannelHandler(deps.Queries, deps.SecretKey, deps.BaseURL)
	notifChannelHandler.SetPool(deps.Pool)
	notifChannelHandler.SetNativeDeliverFn(deps.NativeDeliver)
	if deps.SMTPClient != nil {
		notifChannelHandler.SetSMTPClient(deps.SMTPClient)
	}
	notifChannelHandler.Register(protected)

	notifBindingHandler := handlers.NewNotificationBindingHandler(deps.Queries)
	notifBindingHandler.Register(protected)

	// Heartbeat admin CRUD + notification bindings (heartbeat-monitoring).
	heartbeatHandler := handlers.NewHeartbeatHandler(deps.Queries, deps.Pool, deps.BaseURL, deps.HeartbeatStateClear)
	heartbeatHandler.Register(protected)

	// Heartbeat historical event timeline (heartbeat-timeline).
	if deps.TimescaleStore != nil {
		heartbeatHistoryHandler := handlers.NewHeartbeatHistoryHandler(deps.Queries, deps.TimescaleStore)
		heartbeatHistoryHandler.Register(protected)
	}

	heartbeatBindingHandler := handlers.NewHeartbeatBindingHandler(deps.Queries)
	heartbeatBindingHandler.Register(protected)

	// Root-level heartbeat ping ingestion (heartbeat-monitoring). These sit
	// OUTSIDE /api/v1 (like /ws): authorization is possession of the unguessable
	// token in the URL, not a Bearer/JWT header. Registered directly on the engine.
	pingHandler := handlers.NewPingHandler(deps.Queries, deps.Hub, deps.HeartbeatMetrics, deps.PingDispatcher, deps.HeartbeatEventWriter)
	pingHandler.RegisterPingRoutes(r)

	// Proto source management (grpc-proto-payload).
	protoSourceHandler := handlers.NewProtoSourceHandler(deps.Queries, deps.Pool)
	protoSourceHandler.Register(protected)

	// Ad-hoc gRPC reflection (no monitor required — used during monitor creation).
	protected.POST("/grpc/reflect", protoSourceHandler.AdHocReflect)
	protected.POST("/grpc/parse-proto", protoSourceHandler.AdHocParseProto)

	// SPA catch-all: serve embedded frontend assets when available (TASK-036).
	if frontend.HasAssets() {
		distFS, _ := fs.Sub(frontend.FS, "dist")
		r.NoRoute(spaHandler(distFS))
	}

	return r
}

func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := c.GetHeader("X-Request-ID")
		if requestID == "" {
			requestID = uuid.NewString()
		}

		c.Writer.Header().Set("X-Request-ID", requestID)
		c.Next()
	}
}

// dummyHash is pre-computed for uniform timing on API token auth failures.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-comparison-target"), bcrypt.DefaultCost)

// combinedAuth tries JWT auth first (if the token looks like a JWT), then
// falls back to Bearer API token auth. This allows both session-based (JWT)
// and programmatic (API token) access on the same protected routes.
func combinedAuth(queries *db.Queries, jwtSecret []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
			unauthorized(c)
			return
		}

		rawToken := strings.TrimPrefix(authHeader, "Bearer ")

		// Heuristic: JWT tokens contain two dots (header.payload.signature).
		// API tokens are 43-char base64url without dots.
		if strings.Count(rawToken, ".") == 2 {
			// Try JWT validation.
			claims := &middleware.JWTClaims{}
			tok, err := jwt.ParseWithClaims(rawToken, claims, func(t *jwt.Token) (interface{}, error) {
				if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, jwt.ErrSignatureInvalid
				}
				return jwtSecret, nil
			})
			if err == nil && tok.Valid {
				uid, parseErr := uuid.Parse(claims.UserID)
				if parseErr != nil {
					unauthorized(c)
					return
				}
				user, userErr := queries.GetUser(c.Request.Context(), uid)
				if userErr != nil || !user.Enabled || user.SessionVersion != claims.SessionVersion {
					unauthorized(c)
					return
				}
				setIdentity(c, user, "jwt")
				c.Next()
				return
			}
		}

		// Fall back to API token auth (prefix-based lookup + bcrypt).
		if len(rawToken) < token.PrefixLen {
			dummyCompare()
			unauthorized(c)
			return
		}

		prefix := rawToken[:token.PrefixLen]
		candidates, err := queries.ListAPITokensByPrefix(c.Request.Context(), prefix)
		if err != nil || len(candidates) == 0 {
			dummyCompare()
			unauthorized(c)
			return
		}

		var matched *db.ApiToken
		for i := range candidates {
			if bcrypt.CompareHashAndPassword([]byte(candidates[i].TokenHash), []byte(rawToken)) == nil {
				matched = &candidates[i]
				break
			}
		}

		if matched == nil {
			unauthorized(c)
			return
		}

		if matched.RevokedAt.Valid {
			dummyCompare()
			unauthorized(c)
			return
		}

		if matched.ExpiresAt.Valid && matched.ExpiresAt.Time.Before(time.Now()) {
			dummyCompare()
			unauthorized(c)
			return
		}

		user, err := queries.GetUser(c.Request.Context(), matched.UserID)
		if err != nil || !user.Enabled || user.MustChangePassword {
			unauthorized(c)
			return
		}
		_ = queries.TouchAPIToken(c.Request.Context(), matched.ID)
		setIdentity(c, user, "api_token")
		c.Next()
	}
}

func setIdentity(c *gin.Context, user db.User, kind string) {
	c.Set("user_id", user.ID.String())
	c.Set("session_version", user.SessionVersion)
	c.Set("email", user.Email)
	c.Set("role", user.Role)
	c.Set("must_change_password", user.MustChangePassword)
	c.Set("auth_type", kind)
}

func authorizeRequest() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		accountRoute := path == "/api/v1/auth/me" || path == "/api/v1/auth/password"
		if accountRoute {
			if c.GetString("auth_type") != "jwt" {
				forbidden(c, "FORBIDDEN", "a user session is required")
				return
			}
			c.Next()
			return
		}
		if c.GetBool("must_change_password") {
			forbidden(c, "PASSWORD_CHANGE_REQUIRED", "change your temporary password before continuing")
			return
		}
		// AWS keys are managed only from an admin browser session, never with API tokens.
		if isAWSCredentialsPath(path) && c.GetString("auth_type") != "jwt" {
			forbidden(c, "FORBIDDEN", "AWS credentials can only be managed from an admin session")
			return
		}
		// Discovery sources hold role/external-id configuration and trigger AWS
		// calls: admin browser session only, never API tokens.
		if isDiscoveryPath(path) && c.GetString("auth_type") != "jwt" {
			forbidden(c, "FORBIDDEN", "discovery sources can only be managed from an admin session")
			return
		}
		if !allowed(c.GetString("role"), c.Request.Method, path, c.GetString("auth_type")) {
			forbidden(c, "FORBIDDEN", "insufficient permissions for this action")
			return
		}
		c.Next()
	}
}

// Roles stored in users.role.
const (
	roleAdmin     = "admin"
	roleReadWrite = "read_write"
	roleReadOnly  = "read_only"
)

// allowed is the single authorization policy for protected routes.
//   - Own API tokens (/tokens): every known role; creating one needs a session
//     (JWT) so a leaked API token cannot mint more tokens.
//   - Admin resources (users, notification channels/SMTP, credentials, AWS keys, discovery sources): admin only.
//   - Everything else: reads for every known role, writes for admin and read_write.
func allowed(role, method, path, authType string) bool {
	switch role {
	case roleAdmin, roleReadWrite, roleReadOnly:
	default:
		return false
	}
	isRead := method == http.MethodGet || method == http.MethodHead

	if path == "/api/v1/tokens" || strings.HasPrefix(path, "/api/v1/tokens/") {
		if method == http.MethodPost {
			return authType == "jwt"
		}
		return true
	}
	if strings.HasPrefix(path, "/api/v1/users") ||
		strings.HasPrefix(path, "/api/v1/notifications") ||
		isAWSCredentialsPath(path) ||
		isDiscoveryPath(path) ||
		strings.Contains(path, "/credentials") {
		return role == roleAdmin
	}
	if isRead {
		return true
	}
	return role == roleAdmin || role == roleReadWrite
}

// isAWSCredentialsPath reports whether path is the AWS key store or one of its
// sub-resources. It matches whole path segments so "/api/v1/aws-credentialsX"
// is not treated as part of it.
func isAWSCredentialsPath(path string) bool {
	const prefix = "/api/v1/aws-credentials"
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// isDiscoveryPath reports whether path is the discovery source API or one of
// its sub-resources (whole path segments only).
func isDiscoveryPath(path string) bool {
	const prefix = "/api/v1/discovery-sources"
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func forbidden(c *gin.Context, code, message string) {
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"code": code, "message": message}})
}

func unauthorized(c *gin.Context) {
	c.JSON(http.StatusUnauthorized, gin.H{
		"error": gin.H{
			"code":    "UNAUTHORIZED",
			"message": "invalid or expired token",
		},
	})
	c.Abort()
}

func dummyCompare() {
	_ = bcrypt.CompareHashAndPassword(dummyHash, []byte("not-a-real-token"))
}

// apiPrefixes are URL path prefixes reserved for API/system routes.
// Requests matching these should return a JSON 404, not the SPA fallback.
var apiPrefixes = []string{"/api/", "/ws", "/metrics", "/healthz", "/swagger", "/ping"}

// spaHandler returns a gin.HandlerFunc that serves the embedded frontend.
// For API/system paths it returns a JSON 404; for everything else it tries to
// serve the exact file from the embedded FS or falls back to index.html.
func spaHandler(distFS fs.FS) gin.HandlerFunc {
	fileServer := http.FileServer(http.FS(distFS))

	return func(c *gin.Context) {
		reqPath := c.Request.URL.Path

		// API/system paths that don't match a registered route → JSON 404.
		for _, prefix := range apiPrefixes {
			if strings.HasPrefix(reqPath, prefix) || reqPath == prefix {
				c.JSON(http.StatusNotFound, gin.H{
					"error": gin.H{
						"code":    "NOT_FOUND",
						"message": "resource not found",
					},
				})
				return
			}
		}

		// Try to serve the exact file from the embedded FS.
		cleanPath := strings.TrimPrefix(reqPath, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		if file, err := distFS.(fs.ReadFileFS).ReadFile(cleanPath); err == nil {
			setCacheHeader(c, cleanPath)
			contentType := detectContentType(cleanPath)
			c.Data(http.StatusOK, contentType, file)
			return
		}

		// Fall back to index.html for SPA client-side routing.
		indexData, err := fs.ReadFile(distFS, "index.html")
		if err != nil {
			// No index.html in the embedded FS — serve via file server as last resort.
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}
		setCacheHeader(c, "index.html")
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexData)
	}
}

// setCacheHeader sets Cache-Control based on whether the file is a hashed asset.
// Hashed assets (files under _app/ with hash-like patterns) get immutable caching.
// index.html and other files get no-cache to ensure fresh content on deploys.
func setCacheHeader(c *gin.Context, filePath string) {
	if isHashedAsset(filePath) {
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		c.Header("Cache-Control", "no-cache")
	}
}

// isHashedAsset returns true if the file path looks like a hashed asset
// (e.g., _app/immutable/chunks/entry.Dh3Xk2f1.js).
func isHashedAsset(filePath string) bool {
	// SvelteKit puts hashed assets under _app/immutable/
	if strings.HasPrefix(filePath, "_app/") {
		return true
	}
	return false
}

// detectContentType returns the MIME type based on file extension.
func detectContentType(filePath string) string {
	ext := strings.ToLower(path.Ext(filePath))
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript"
	case ".json":
		return "application/json"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".webp":
		return "image/webp"
	case ".webm":
		return "video/webm"
	case ".mp4":
		return "video/mp4"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".xml":
		return "application/xml"
	case ".wasm":
		return "application/wasm"
	default:
		return "application/octet-stream"
	}
}
