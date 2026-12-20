package migrations

import (
	"strings"
	"testing"
)

func TestTimingsMigrationShape(t *testing.T) {
	up, err := FS.ReadFile("028_check_results_timings.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := FS.ReadFile("028_check_results_timings.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(up), "ALTER TABLE check_results ADD COLUMN timings JSONB") || strings.Contains(string(up), "NOT NULL") {
		t.Fatal("up must add a nullable JSONB timings column")
	}
	if !strings.Contains(string(down), "DROP COLUMN IF EXISTS timings") {
		t.Fatal("down must drop the timings column")
	}
}
