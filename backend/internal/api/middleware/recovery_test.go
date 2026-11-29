package middleware

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"
)

const recoveryTestToken = "pingtokenpingtokenpingtokenpingtokenpingtok"

func recoveryRouter(t *testing.T, buf *bytes.Buffer, panicValue any) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.DebugMode) // the debug path is the one that used to dump requests
	t.Cleanup(func() { gin.SetMode(gin.TestMode) })
	r := gin.New()
	r.Use(RecoveryWithLogger(log.New(buf, "", 0)))
	r.GET("/ping/:token", func(c *gin.Context) { panic(panicValue) })
	return r
}

func TestRecoveryReturns500AndNeverLogsRequestSecrets(t *testing.T) {
	var buf bytes.Buffer
	r := recoveryRouter(t, &buf, "boom")
	req := httptest.NewRequest(http.MethodGet, "/ping/"+recoveryTestToken+"?token=abc", nil)
	req.Header.Set("Authorization", "Bearer super-secret-token-12345")
	req.Header.Set("Cookie", "session=secret-cookie")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	out := buf.String()
	for _, secret := range []string{recoveryTestToken, "super-secret-token-12345", "secret-cookie", "token=abc"} {
		if strings.Contains(out, secret) {
			t.Fatalf("recovery log leaked %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, "/ping/[REDACTED]") || !strings.Contains(out, "boom") {
		t.Fatalf("recovery log missing sanitized path or panic value: %s", out)
	}
}

func TestRecoveryBrokenPipeAbortsWithoutDump(t *testing.T) {
	var buf bytes.Buffer
	r := recoveryRouter(t, &buf, error(syscall.EPIPE))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping/"+recoveryTestToken, nil))

	if strings.Contains(buf.String(), recoveryTestToken) {
		t.Fatalf("broken-pipe log leaked the token: %s", buf.String())
	}
}
