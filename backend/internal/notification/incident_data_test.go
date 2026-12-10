package notification

import (
	"strings"
	"testing"
	"time"

	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestIncidentData(t *testing.T) {
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	at := start.Add(5 * time.Minute)

	open := incidentData(db.Incident{StartedAt: start}, at)
	if open.Duration != 5*time.Minute {
		t.Errorf("open incident: got %v, want 5m (event time, not wall clock)", open.Duration)
	}

	resolved := incidentData(db.Incident{StartedAt: start, ResolvedAt: pgtype.Timestamptz{Time: start.Add(2 * time.Minute), Valid: true}}, at)
	if resolved.Duration != 2*time.Minute {
		t.Errorf("resolved incident: got %v, want 2m", resolved.Duration)
	}

	if got := incidentData(db.Incident{StartedAt: at.Add(time.Hour)}, at).Duration; got != 0 {
		t.Errorf("negative duration must clamp to 0, got %v", got)
	}
}

func TestCleanCause(t *testing.T) {
	if got := cleanCause(nil); got != "" {
		t.Errorf("nil cause: got %q", got)
	}
	multi := "dial tcp:\n\tconnection   refused"
	if got := cleanCause(&multi); got != "dial tcp: connection refused" {
		t.Errorf("whitespace not collapsed: %q", got)
	}
	long := strings.Repeat("x", 500)
	if got := []rune(cleanCause(&long)); len(got) != 200 {
		t.Errorf("want 200 runes, got %d", len(got))
	}
}
