package migrations

import (
	"strings"
	"testing"
)

func TestSNSMigrationShape(t *testing.T) {
	up, err := FS.ReadFile("025_sns_notification_channel.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	down, err := FS.ReadFile("025_sns_notification_channel.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"'sns'",
		"aws_credential_id UUID REFERENCES aws_credentials(id) ON DELETE RESTRICT",
		"(channel_type = 'sns') = (aws_credential_id IS NOT NULL)",
		"CREATE INDEX",
	} {
		if !strings.Contains(string(up), want) {
			t.Fatalf("up migration missing %q", want)
		}
	}
	// Down must restore the pre-sns constraint, which fails while sns rows exist.
	if !strings.Contains(string(down), "CHECK (channel_type IN ('email', 'webhook', 'slack', 'matrix', 'telegram'))") || strings.Contains(string(down), "DELETE") {
		t.Fatal("down migration must restore the previous constraint without deleting channels")
	}
}
