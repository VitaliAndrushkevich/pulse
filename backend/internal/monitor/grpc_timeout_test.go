package monitor

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// When the check's own deadline has passed, grpc-go can surface the RPC as
// codes.Canceled ("context done") instead of codes.DeadlineExceeded, depending
// on which goroutine notices first. The checker must report it as a timeout.
func TestTimeoutStatusMapsCanceledAfterDeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancel()

	got := timeoutStatus(ctx, status.New(codes.Canceled, "context done"))
	if got.Code() != codes.DeadlineExceeded {
		t.Fatalf("code = %v, want DeadlineExceeded", got.Code())
	}
	if !strings.Contains(strings.ToLower(got.Message()), "deadline") {
		t.Fatalf("message %q should mention the deadline", got.Message())
	}
}

func TestTimeoutStatusKeepsOtherStatuses(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancelExpired()
	live, cancelLive := context.WithTimeout(context.Background(), time.Minute)
	defer cancelLive()
	cancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()

	cases := []struct {
		name string
		ctx  context.Context
		st   *status.Status
	}{
		// A real server-side Canceled while our deadline is still live stays Canceled.
		{"canceled before deadline", live, status.New(codes.Canceled, "server canceled")},
		// Plain cancellation (shutdown) is not a timeout.
		{"caller canceled", cancelled, status.New(codes.Canceled, "context canceled")},
		// Non-Canceled codes are never rewritten, even after the deadline.
		{"unavailable after deadline", expired, status.New(codes.Unavailable, "down")},
		{"ok", expired, status.New(codes.OK, "")},
	}
	for _, tc := range cases {
		got := timeoutStatus(tc.ctx, tc.st)
		if got.Code() != tc.st.Code() || got.Message() != tc.st.Message() {
			t.Errorf("%s: got %v %q, want unchanged %v %q", tc.name, got.Code(), got.Message(), tc.st.Code(), tc.st.Message())
		}
	}
}
