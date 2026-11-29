//go:build integration

package handlers_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/VitaliAndrushkevich/pulse/internal/api/handlers"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/VitaliAndrushkevich/pulse/migrations"
)

// TestPutMonitorCredentialLock runs against an explicitly named, empty,
// disposable database (name must start with pulse_multiuser_verify_).
func TestPutMonitorCredentialLock(t *testing.T) {
	dsn := os.Getenv("PULSE_MULTIUSER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set PULSE_MULTIUSER_TEST_DATABASE_URL to a new isolated verification database")
	}
	parsed, err := url.Parse(dsn)
	if err != nil || !strings.HasPrefix(parsed.Path, "/pulse_multiuser_verify_") {
		t.Fatal("verification database name must start with pulse_multiuser_verify_")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var exists bool
	if err = pool.QueryRow(ctx, "SELECT to_regclass('public.monitors') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("verification database must be empty; refusing to modify an existing schema")
	}
	source, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	migrator, err := migrate.NewWithSourceInstance("iofs", source, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer migrator.Close()
	if err = migrator.Up(); err != nil {
		t.Fatal(err)
	}

	queries := db.New(pool)
	withCreds, noCreds := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{withCreds, noCreds} {
		if _, err = pool.Exec(ctx, `INSERT INTO monitors (id, name, type, target, interval_seconds, timeout_seconds, status, settings)
			VALUES ($1, 'm', 'http', 'https://good.example', 60, 10, 'active', '{}')`, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = pool.Exec(ctx, `INSERT INTO monitor_credentials (monitor_id, auth_type, name, encrypted_value)
		VALUES ($1, 'bearer', 'api', '\x00')`, withCreds); err != nil {
		t.Fatal(err)
	}

	put := func(role string, id uuid.UUID, target string) *httptest.ResponseRecorder {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set("role", role); c.Next() })
		handlers.NewMonitorHandler(queries, pool, nil).Register(r.Group("/api/v1"))
		body := `{"name":"m","type":"http","target":"` + target + `"}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/monitors/"+id.String(), bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	if w := put("read_write", withCreds, "https://evil.example"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "CREDENTIALS_LOCKED") {
		t.Fatalf("read_write repoint of credentialed monitor: got %d %s", w.Code, w.Body.String())
	}
	if w := put("read_write", withCreds, "https://good.example"); w.Code != http.StatusOK {
		t.Fatalf("read_write edit without target change: got %d %s", w.Code, w.Body.String())
	}
	if w := put("read_write", noCreds, "https://other.example"); w.Code != http.StatusOK {
		t.Fatalf("read_write repoint without credentials: got %d %s", w.Code, w.Body.String())
	}
	if w := put("admin", withCreds, "https://new-good.example"); w.Code != http.StatusOK {
		t.Fatalf("admin repoint of credentialed monitor: got %d %s", w.Code, w.Body.String())
	}
	var target string
	if err = pool.QueryRow(ctx, "SELECT target FROM monitors WHERE id=$1", withCreds).Scan(&target); err != nil || !strings.HasPrefix(target, "https://new-good.example") {
		t.Fatalf("unexpected stored target %q (%v)", target, err)
	}
}
