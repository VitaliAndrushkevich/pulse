package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func authzEngine(role, authType string) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("role", role)
		c.Set("auth_type", authType)
		c.Next()
	}, authorizeRequest())
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	for _, m := range []string{"GET", "POST", "PUT", "DELETE"} {
		r.Handle(m, "/api/v1/aws-credentials", ok)
		r.Handle(m, "/api/v1/aws-credentials/:id", ok)
		r.Handle(m, "/api/v1/aws-credentials/:id/test", ok)
		r.Handle(m, "/api/v1/monitors", ok)
	}
	return r
}

func TestAWSCredentialsRoutesRejectAPITokens(t *testing.T) {
	routes := []struct{ method, path string }{
		{"GET", "/api/v1/aws-credentials"}, {"POST", "/api/v1/aws-credentials"},
		{"GET", "/api/v1/aws-credentials/x"}, {"PUT", "/api/v1/aws-credentials/x"},
		{"DELETE", "/api/v1/aws-credentials/x"}, {"POST", "/api/v1/aws-credentials/x/test"},
	}
	cases := []struct {
		name, role, authType string
		want                 int
	}{
		{"admin api token", "admin", "api_token", http.StatusForbidden},
		{"admin jwt", "admin", "jwt", http.StatusOK},
		{"viewer jwt", "viewer", "jwt", http.StatusForbidden},
		{"viewer api token", "viewer", "api_token", http.StatusForbidden},
		{"read_only jwt", roleReadOnly, "jwt", http.StatusForbidden},
		{"read_write jwt", roleReadWrite, "jwt", http.StatusForbidden},
		{"read_write api token", roleReadWrite, "api_token", http.StatusForbidden},
	}
	for _, tc := range cases {
		for _, rt := range routes {
			w := httptest.NewRecorder()
			authzEngine(tc.role, tc.authType).ServeHTTP(w, httptest.NewRequest(rt.method, rt.path, nil))
			if w.Code != tc.want {
				t.Errorf("%s %s %s: got %d want %d", tc.name, rt.method, rt.path, w.Code, tc.want)
			}
		}
	}
}

func TestIsAWSCredentialsPathMatchesWholeSegments(t *testing.T) {
	cases := map[string]bool{
		"/api/v1/aws-credentials":          true,
		"/api/v1/aws-credentials/x":        true,
		"/api/v1/aws-credentials/x/test":   true,
		"/api/v1/aws-credentialsX":         false,
		"/api/v1/monitors/aws-credentials": false,
	}
	for path, want := range cases {
		if got := isAWSCredentialsPath(path); got != want {
			t.Errorf("%s: got %v want %v", path, got, want)
		}
	}
}

func TestAdminAPITokenStillWorksOnOtherRoutes(t *testing.T) {
	w := httptest.NewRecorder()
	authzEngine("admin", "api_token").ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/monitors", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("got %d", w.Code)
	}
}
