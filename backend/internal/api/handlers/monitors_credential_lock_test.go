package handlers

import (
	"testing"

	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

// A non-admin must not be able to repoint a monitor that already holds
// credentials: the scheduler would send the decrypted secret to the new target.
func TestCredentialedMonitorChangeBlocked(t *testing.T) {
	existing := db.Monitor{Type: "http", Target: "https://api.internal.example/health"}

	tests := []struct {
		name           string
		role           string
		typ, target    string
		credentialsSet int
		want           bool
	}{
		{"admin may repoint", "admin", "http", "https://evil.example", 1, false},
		{"read_write cannot change target", "read_write", "http", "https://evil.example", 1, true},
		{"read_write cannot change type", "read_write", "websocket", "https://api.internal.example/health", 1, true},
		{"read_only is blocked too", "read_only", "http", "https://evil.example", 1, true},
		{"read_write may edit with same type and target", "read_write", "http", "https://api.internal.example/health", 1, false},
		{"read_write may repoint without credentials", "read_write", "http", "https://other.example", 0, false},
		{"unknown role is blocked", "bogus", "http", "https://evil.example", 1, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := credentialedChangeBlocked(tc.role, existing, tc.typ, tc.target, tc.credentialsSet)
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
