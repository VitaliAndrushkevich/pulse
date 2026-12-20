package hub

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/VitaliAndrushkevich/pulse/internal/timings"
)

func TestMonitorStatusTimingsJSON(t *testing.T) {
	ms := int32(12)
	msg := NewMonitorStatusMessage("m", "up", 50, nil, nil, &timings.Timings{ConnectMs: &ms, TTFBMs: &ms}, "", time.Now())
	b, _ := json.Marshal(msg.Payload)
	var got map[string]map[string]int
	_ = json.Unmarshal(b, &got)
	if got["timings"]["connect_ms"] != 12 || got["timings"]["ttfb_ms"] != 12 || len(got["timings"]) != 2 {
		t.Fatalf("timings payload: %s", b)
	}

	msg = NewMonitorStatusMessage("m", "up", 50, nil, nil, nil, "", time.Now())
	b, _ = json.Marshal(msg.Payload)
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	if _, ok := raw["timings"]; ok {
		t.Fatalf("timings must be omitted when nil: %s", b)
	}
}
