package notification

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestSNSIsAllowlistedChannelType(t *testing.T) {
	t.Parallel()
	if got := classifyChannelType(DeliveryJob{ChannelType: "sns"}); got != "sns" {
		t.Fatalf("metric label = %q", got)
	}
	if got := classifyChannelType(DeliveryJob{ChannelType: "sqs"}); got != "unknown" {
		t.Fatalf("unexpected label %q", got)
	}
	for _, kind := range []string{"slack", "matrix", "telegram", "sns"} {
		if !isNativeChannelType(kind) {
			t.Fatalf("%s must route to the native provider", kind)
		}
	}
	for _, kind := range []string{"email", "webhook", "sqs", ""} {
		if isNativeChannelType(kind) {
			t.Fatalf("%q must not route to the native provider", kind)
		}
	}
}

func TestRotateChannelConfigSNSIsNoOp(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`{"topic_arn":"arn:aws:sns:eu-west-1:123456789012:t","aws_credential_id":"` + uuid.NewString() + `"}`)
	got, err := RotateChannelConfig("sns", raw, bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("sns config changed by rotation: %s", got)
	}
	// Unknown types still fail closed.
	if _, err := RotateChannelConfig("future", raw, bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)); err == nil {
		t.Fatal("unknown type rotated")
	}
}
