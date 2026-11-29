package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

var discoveryRoutes = []struct{ method, path string }{
	{"GET", "/api/v1/discovery-sources"},
	{"POST", "/api/v1/discovery-sources"},
	{"POST", "/api/v1/discovery-sources/preview"},
	{"GET", "/api/v1/discovery-sources/x"},
	{"PUT", "/api/v1/discovery-sources/x"},
	{"DELETE", "/api/v1/discovery-sources/x"},
	{"POST", "/api/v1/discovery-sources/x/scan"},
	{"POST", "/api/v1/discovery-sources/x/test"},
	{"GET", "/api/v1/discovery-sources/x/resources"},
	{"POST", "/api/v1/discovery-sources/x/resources/import"},
	{"POST", "/api/v1/discovery-sources/x/resources/ignore"},
	{"POST", "/api/v1/discovery-sources/x/resources/unignore"},
}

func discoveryAuthzEngine(role, authType string) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("role", role)
		c.Set("auth_type", authType)
		c.Next()
	}, authorizeRequest())
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	for _, rt := range discoveryRoutes {
		r.Handle(rt.method, rt.path, ok)
	}
	return r
}

func TestDiscoveryRoutesAreAdminJWTOnly(t *testing.T) {
	cases := []struct {
		name, role, authType string
		want                 int
	}{
		{"admin jwt", "admin", "jwt", http.StatusOK},
		{"admin api token", "admin", "api_token", http.StatusForbidden},
		{"read_write jwt", roleReadWrite, "jwt", http.StatusForbidden},
		{"read_write api token", roleReadWrite, "api_token", http.StatusForbidden},
		{"read_only jwt", roleReadOnly, "jwt", http.StatusForbidden},
		{"read_only api token", roleReadOnly, "api_token", http.StatusForbidden},
		{"unknown role jwt", "viewer", "jwt", http.StatusForbidden},
		{"empty role", "", "jwt", http.StatusForbidden},
	}
	for _, tc := range cases {
		for _, rt := range discoveryRoutes {
			w := httptest.NewRecorder()
			discoveryAuthzEngine(tc.role, tc.authType).ServeHTTP(w, httptest.NewRequest(rt.method, rt.path, nil))
			if w.Code != tc.want {
				t.Errorf("%s %s %s: got %d want %d", tc.name, rt.method, rt.path, w.Code, tc.want)
			}
		}
	}
}

func TestIsDiscoveryPathMatchesWholeSegments(t *testing.T) {
	cases := map[string]bool{
		"/api/v1/discovery-sources":          true,
		"/api/v1/discovery-sources/x":        true,
		"/api/v1/discovery-sources/x/scan":   true,
		"/api/v1/discovery-sourcesX":         false,
		"/api/v1/discovery-sources-extra":    false,
		"/api/v1/discovery":                  false,
		"/api/v1/monitors/discovery-sources": false,
	}
	for p, want := range cases {
		if got := isDiscoveryPath(p); got != want {
			t.Errorf("%s: got %v want %v", p, got, want)
		}
	}
}

func TestAllowedDiscoveryPolicy(t *testing.T) {
	if !allowed(roleAdmin, "GET", "/api/v1/discovery-sources", "jwt") {
		t.Fatal("admin must read")
	}
	for _, role := range []string{roleReadWrite, roleReadOnly} {
		for _, m := range []string{"GET", "POST", "PUT", "DELETE"} {
			if allowed(role, m, "/api/v1/discovery-sources/x", "jwt") {
				t.Errorf("%s %s allowed", role, m)
			}
		}
	}
}
