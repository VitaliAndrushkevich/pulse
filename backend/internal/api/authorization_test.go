package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestAuthorizeRequestMatrix checks the role x method x path x auth type policy
// without a database: identity is injected the way combinedAuth would set it.
func TestAuthorizeRequestMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		ro    = "read_only"
		rw    = "read_write"
		admin = "admin"
	)
	id := "00000000-0000-0000-0000-000000000001"

	tests := []struct {
		name     string
		role     string
		authType string
		method   string
		path     string
		mustPwd  bool
		want     int
	}{
		// Reads of monitor resources: every role.
		{"ro reads monitors", ro, "jwt", http.MethodGet, "/api/v1/monitors", false, 200},
		{"rw reads monitors", rw, "jwt", http.MethodGet, "/api/v1/monitors", false, 200},
		{"admin reads monitors", admin, "jwt", http.MethodGet, "/api/v1/monitors", false, 200},
		{"rw reads heartbeats", rw, "api_token", http.MethodGet, "/api/v1/heartbeats", false, 200},

		// Writes of monitor resources: read_write and admin only.
		{"ro cannot put monitor", ro, "jwt", http.MethodPut, "/api/v1/monitors/" + id, false, 403},
		{"rw can put monitor", rw, "jwt", http.MethodPut, "/api/v1/monitors/" + id, false, 200},
		{"rw can post monitor via token", rw, "api_token", http.MethodPost, "/api/v1/monitors", false, 200},
		{"rw can delete monitor", rw, "jwt", http.MethodDelete, "/api/v1/monitors/" + id, false, 200},
		{"admin can put monitor", admin, "jwt", http.MethodPut, "/api/v1/monitors/" + id, false, 200},
		{"ro cannot post heartbeat", ro, "jwt", http.MethodPost, "/api/v1/heartbeats", false, 403},
		{"rw can post heartbeat", rw, "jwt", http.MethodPost, "/api/v1/heartbeats", false, 200},
		{"rw can put bindings", rw, "jwt", http.MethodPut, "/api/v1/monitors/" + id + "/notification-bindings", false, 200},
		{"ro cannot put bindings", ro, "jwt", http.MethodPut, "/api/v1/monitors/" + id + "/notification-bindings", false, 403},

		// Admin-only resources.
		{"rw cannot list users", rw, "jwt", http.MethodGet, "/api/v1/users", false, 403},
		{"ro cannot list users", ro, "jwt", http.MethodGet, "/api/v1/users", false, 403},
		{"admin lists users", admin, "jwt", http.MethodGet, "/api/v1/users", false, 200},
		{"rw cannot create user", rw, "jwt", http.MethodPost, "/api/v1/users", false, 403},
		{"rw cannot read channels", rw, "jwt", http.MethodGet, "/api/v1/notifications/channels", false, 403},
		{"rw cannot write channels", rw, "jwt", http.MethodPost, "/api/v1/notifications/channels", false, 403},
		{"rw cannot read credentials", rw, "jwt", http.MethodGet, "/api/v1/monitors/" + id + "/credentials", false, 403},
		{"rw cannot write credentials", rw, "jwt", http.MethodPut, "/api/v1/monitors/" + id + "/credentials", false, 403},
		{"admin reads credentials", admin, "jwt", http.MethodGet, "/api/v1/monitors/" + id + "/credentials", false, 200},

		// Own API tokens: every role, session only for creation.
		{"ro lists own tokens", ro, "jwt", http.MethodGet, "/api/v1/tokens", false, 200},
		{"rw lists own tokens", rw, "jwt", http.MethodGet, "/api/v1/tokens", false, 200},
		{"ro creates token by session", ro, "jwt", http.MethodPost, "/api/v1/tokens", false, 200},
		{"rw creates token by session", rw, "jwt", http.MethodPost, "/api/v1/tokens", false, 200},
		{"rw cannot create token by token", rw, "api_token", http.MethodPost, "/api/v1/tokens", false, 403},
		{"admin cannot create token by token", admin, "api_token", http.MethodPost, "/api/v1/tokens", false, 403},
		{"ro deletes own token", ro, "jwt", http.MethodDelete, "/api/v1/tokens/" + id, false, 200},

		// Temporary password blocks everything except account routes.
		{"rw must change password", rw, "jwt", http.MethodGet, "/api/v1/monitors", true, 403},
		{"rw account route with temp password", rw, "jwt", http.MethodGet, "/api/v1/auth/me", true, 200},
		{"token cannot use account route", rw, "api_token", http.MethodGet, "/api/v1/auth/me", false, 403},

		// Unknown role never gets access beyond nothing.
		{"unknown role cannot write", "bogus", "jwt", http.MethodPut, "/api/v1/monitors/" + id, false, 403},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set("role", tc.role)
				c.Set("auth_type", tc.authType)
				c.Set("must_change_password", tc.mustPwd)
				c.Next()
			})
			r.Use(authorizeRequest())
			r.Any("/*path", func(c *gin.Context) { c.Status(http.StatusOK) })

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.want {
				t.Fatalf("%s %s as %s/%s: got %d, want %d", tc.method, tc.path, tc.role, tc.authType, w.Code, tc.want)
			}
		})
	}
}
