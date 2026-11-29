package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSanitizeHeaders_RedactsAuthorization(t *testing.T) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer secret-token-value")
	headers.Set("Content-Type", "application/json")

	sanitized := sanitizeHeaders(headers)

	if sanitized.Get("Authorization") != "[REDACTED]" {
		t.Errorf("expected Authorization to be [REDACTED], got %q", sanitized.Get("Authorization"))
	}
	if sanitized.Get("Content-Type") != "application/json" {
		t.Errorf("expected Content-Type to be preserved, got %q", sanitized.Get("Content-Type"))
	}
}

func TestSanitizeHeaders_NoAuthHeader(t *testing.T) {
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")

	sanitized := sanitizeHeaders(headers)

	if sanitized.Get("Authorization") != "" {
		t.Errorf("expected Authorization to remain empty, got %q", sanitized.Get("Authorization"))
	}
	if sanitized.Get("Content-Type") != "application/json" {
		t.Errorf("expected Content-Type to be preserved, got %q", sanitized.Get("Content-Type"))
	}
}

func TestSanitizeHeaders_DoesNotMutateOriginal(t *testing.T) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer my-secret")

	_ = sanitizeHeaders(headers)

	if headers.Get("Authorization") != "Bearer my-secret" {
		t.Errorf("original headers were mutated: got %q", headers.Get("Authorization"))
	}
}

func TestSanitizedLogger_RedactsTokenInOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var logOutput string
	logger := gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		sanitized := sanitizeHeaders(param.Request.Header)
		logOutput = sanitized.Get("Authorization")
		return ""
	})

	r := gin.New()
	r.Use(logger)
	r.GET("/test", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer super-secret-token-12345")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if strings.Contains(logOutput, "super-secret-token-12345") {
		t.Error("raw token appeared in log output")
	}
	if logOutput != "[REDACTED]" {
		t.Errorf("expected [REDACTED] in log output, got %q", logOutput)
	}
}

func TestSanitizePath_RedactsHeartbeatPingToken(t *testing.T) {
	const tok = "pingtokenpingtokenpingtokenpingtokenpingtok"
	cases := map[string]string{
		"/ping/" + tok:                     "/ping/[REDACTED]",
		"/ping/" + tok + "/fail":           "/ping/[REDACTED]/fail",
		"/ping/" + tok + "?x=1":            "/ping/[REDACTED]?x=1",
		"/ping/" + tok + "/fail?token=abc": "/ping/[REDACTED]/fail?token=[REDACTED]",
		"/ping/":                           "/ping/",
		"/pinger/" + tok:                   "/pinger/" + tok,
		"/api/v1/heartbeats/" + tok + "/x": "/api/v1/heartbeats/" + tok + "/x",
		"/ws?token=abc":                    "/ws?token=[REDACTED]",
	}
	for in, want := range cases {
		if got := sanitizePath(in); got != want {
			t.Errorf("sanitizePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizedLogger_RedactsPingTokenInOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf strings.Builder
	prev := gin.DefaultWriter
	gin.DefaultWriter = &buf
	t.Cleanup(func() { gin.DefaultWriter = prev })
	r := gin.New()
	r.Use(SanitizedLogger())
	r.GET("/ping/:token", func(c *gin.Context) { c.String(http.StatusOK, "OK") })
	const tok = "pingtokenpingtokenpingtokenpingtokenpingtok"
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ping/"+tok, nil))
	if strings.Contains(buf.String(), tok) {
		t.Fatalf("ping token leaked into log: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "/ping/[REDACTED]") {
		t.Fatalf("expected redacted ping path in log: %s", buf.String())
	}
}
