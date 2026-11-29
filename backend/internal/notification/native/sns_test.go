package native

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	"github.com/VitaliAndrushkevich/pulse/internal/awscreds/awsfake"
	"github.com/VitaliAndrushkevich/pulse/internal/notification"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
)

type fakeSource struct {
	err     error
	gotID   uuid.UUID
	gotReg  string
	calls   int
	keyID   string
	secrets string
}

func (f *fakeSource) AWSConfig(_ context.Context, id uuid.UUID, region string) (aws.Config, error) {
	f.calls++
	f.gotID, f.gotReg = id, region
	if f.err != nil {
		return aws.Config{}, f.err
	}
	f.keyID, f.secrets = awsfake.KeyID("TEST", "WXYZ"), awsfake.Secret("sns")
	return aws.Config{Region: region, Credentials: credentials.NewStaticCredentialsProvider(f.keyID, f.secrets, "")}, nil
}

type fakePublisher struct {
	in  *sns.PublishInput
	err error
	ctx context.Context
}

func (f *fakePublisher) Publish(ctx context.Context, in *sns.PublishInput, _ ...func(*sns.Options)) (*sns.PublishOutput, error) {
	f.in, f.ctx = in, ctx
	if f.err != nil {
		return nil, f.err
	}
	return &sns.PublishOutput{MessageId: aws.String("m-1")}, nil
}

func newSNSTest(src *fakeSource, pub *fakePublisher) *SNSDeliverer {
	return &SNSDeliverer{Configs: src, NewPublisher: func(aws.Config) SNSPublisher { return pub }}
}

func snsData() notification.TemplateData {
	return notification.TemplateData{
		Monitor: notification.MonitorData{ID: uuid.New(), Name: "API", Target: "example.com"},
		Status:  "down", Timestamp: time.Unix(1700000000, 0), BaseURL: "https://pulse.example",
	}
}

func TestSNSDeliverStandardTopic(t *testing.T) {
	t.Parallel()
	cred := uuid.New()
	src, pub := &fakeSource{}, &fakePublisher{}
	d := newSNSTest(src, pub)
	if err := d.Deliver(t.Context(), snsRaw(stdARN, cred.String(), ""), snsData(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	if src.gotID != cred || src.gotReg != "eu-west-1" {
		t.Fatalf("credential/region not resolved from config: %v %q", src.gotID, src.gotReg)
	}
	in := pub.in
	if aws.ToString(in.TopicArn) != stdARN {
		t.Fatalf("topic %q", aws.ToString(in.TopicArn))
	}
	if in.MessageGroupId != nil || in.MessageDeduplicationId != nil {
		t.Fatal("standard topic must not set FIFO fields")
	}
	subject := aws.ToString(in.Subject)
	if subject == "" || len(subject) > 100 || strings.ContainsAny(subject, "\r\n") {
		t.Fatalf("bad subject %q", subject)
	}
	if !strings.Contains(aws.ToString(in.Message), "API") {
		t.Fatalf("message missing monitor: %q", aws.ToString(in.Message))
	}
}

func TestSNSDeliverFIFOSetsGroupAndDedup(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	pub := &fakePublisher{}
	d := newSNSTest(&fakeSource{}, pub)
	if err := d.Deliver(t.Context(), snsRaw(fifoARN, uuid.NewString(), "grp"), snsData(), id); err != nil {
		t.Fatal(err)
	}
	if aws.ToString(pub.in.MessageGroupId) != "grp" || aws.ToString(pub.in.MessageDeduplicationId) != id.String() {
		t.Fatalf("fifo ids wrong: %v %v", aws.ToString(pub.in.MessageGroupId), aws.ToString(pub.in.MessageDeduplicationId))
	}
	// Missing group falls back to the default; nil delivery id still gets a dedup id.
	if err := d.Deliver(t.Context(), snsRaw(fifoARN, uuid.NewString(), ""), snsData(), uuid.Nil); err != nil {
		t.Fatal(err)
	}
	if aws.ToString(pub.in.MessageGroupId) != "pulse" || aws.ToString(pub.in.MessageDeduplicationId) == "" {
		t.Fatal("fifo defaults missing")
	}
}

func TestSNSSubjectSanitizedAndMessageCapped(t *testing.T) {
	t.Parallel()
	pub := &fakePublisher{}
	d := newSNSTest(&fakeSource{}, pub)
	data := snsData()
	data.Monitor.Name = "evil\r\nname \u00fc\u4e16" + strings.Repeat("x", 300)
	if err := d.Deliver(t.Context(), snsRaw(stdARN, uuid.NewString(), ""), data, uuid.New()); err != nil {
		t.Fatal(err)
	}
	subject := aws.ToString(pub.in.Subject)
	if len(subject) > 100 || len(subject) == 0 {
		t.Fatalf("subject length %d", len(subject))
	}
	for _, r := range subject {
		if r < 0x20 || r > 0x7e {
			t.Fatalf("non printable ASCII in subject %q", subject)
		}
	}
	if subject != strings.TrimSpace(subject) {
		t.Fatal("subject must not start or end with spaces")
	}
	if got := capBytes(strings.Repeat("\u4e16", 200000), maxSNSMessageBytes); len(got) > maxSNSMessageBytes || !strings.HasPrefix(got, "\u4e16") {
		t.Fatalf("message not capped on rune boundary: %d", len(got))
	}
	if got := capBytes("short", maxSNSMessageBytes); got != "short" {
		t.Fatal("short message altered")
	}
}

func TestSNSDeliverRejectsInvalidConfigPermanently(t *testing.T) {
	t.Parallel()
	src := &fakeSource{}
	d := newSNSTest(src, &fakePublisher{})
	for _, raw := range []string{`{`, `{}`, `{"topic_arn":"bad","aws_credential_id":"` + uuid.NewString() + `"}`} {
		err := d.Deliver(t.Context(), []byte(raw), snsData(), uuid.New())
		assertDelivery(t, err, false)
	}
	if src.calls != 0 {
		t.Fatal("credentials resolved for invalid config")
	}
}

func assertDelivery(t *testing.T, err error, retryable bool) {
	t.Helper()
	var de *notification.DeliveryError
	if !errors.As(err, &de) {
		t.Fatalf("expected DeliveryError, got %v", err)
	}
	if de.Retryable != retryable {
		t.Fatalf("retryable = %v want %v (%v)", de.Retryable, retryable, err)
	}
}

func TestSNSErrorClassification(t *testing.T) {
	t.Parallel()
	api := func(code string) error {
		return &smithy.GenericAPIError{Code: code, Message: "detail that must not leak", Fault: smithy.FaultUnknown}
	}
	httpErr := func(status int) error {
		return &smithyhttp.ResponseError{Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status}}, Err: errors.New("raw body must not leak")}
	}
	cases := []struct {
		name      string
		err       error
		retryable bool
	}{
		{"throttling", api("Throttling"), true},
		{"throttling exception", api("ThrottlingException"), true},
		{"request limit", api("RequestLimitExceeded"), true},
		{"kms throttling", api("KMSThrottling"), true},
		{"internal error", api("InternalError"), true},
		{"http 503", httpErr(503), true},
		{"http 500 wrapped api", fmt.Errorf("wrap: %w", &smithy.OperationError{Err: httpErr(500)}), true},
		{"network", &net.OpError{Op: "dial", Err: errors.New("refused")}, true},
		{"deadline", context.DeadlineExceeded, true},
		{"authorization", api("AuthorizationError"), false},
		{"invalid parameter", api("InvalidParameter"), false},
		{"invalid parameter value", api("InvalidParameterValue"), false},
		{"not found", api("NotFound"), false},
		{"kms access denied", api("KMSAccessDenied"), false},
		{"kms disabled", api("KMSDisabled"), false},
		{"kms not found", api("KMSNotFound"), false},
		{"kms invalid state", api("KMSInvalidState"), false},
		{"kms opt in", api("KMSOptInRequired"), false},
		{"bad key id", api("InvalidClientTokenId"), false},
		{"bad signature", api("SignatureDoesNotMatch"), false},
		{"expired token", api("ExpiredToken"), false},
		{"unknown 4xx api error", api("SomethingNew"), false},
		{"http 403", httpErr(403), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pub := &fakePublisher{err: tc.err}
			err := newSNSTest(&fakeSource{}, pub).Deliver(t.Context(), snsRaw(stdARN, uuid.NewString(), ""), snsData(), uuid.New())
			if err == nil {
				t.Fatal("expected error")
			}
			assertDelivery(t, err, tc.retryable)
			for _, leak := range []string{"must not leak", "refused"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaks provider detail: %v", err)
				}
			}
		})
	}
}

func TestSNSCredentialErrorsAreClassifiedAndNeverLeak(t *testing.T) {
	t.Parallel()
	leaky := fmt.Errorf("%w: %s", awscreds.ErrDecrypt, awsfake.Secret("leak"))
	cases := []struct {
		name      string
		err       error
		retryable bool
	}{
		{"no credentials", awscreds.ErrNoCredentials, false},
		{"not found", awscreds.ErrNotFound, false},
		{"decrypt", awscreds.ErrDecrypt, false},
		{"decrypt with detail", leaky, false},
		{"region", awscreds.ErrRegionRequired, false},
		{"load", awscreds.ErrLoad, true},
		{"unknown", errors.New(awsfake.Secret("unk")), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pub := &fakePublisher{}
			err := newSNSTest(&fakeSource{err: tc.err}, pub).Deliver(t.Context(), snsRaw(stdARN, uuid.NewString(), ""), snsData(), uuid.New())
			assertDelivery(t, err, tc.retryable)
			if pub.in != nil {
				t.Fatal("published despite credential failure")
			}
			if strings.Contains(err.Error(), awsfake.Secret("leak")) || strings.Contains(err.Error(), awsfake.Secret("unk")) {
				t.Fatalf("error leaks secret: %v", err)
			}
		})
	}
}

func TestSNSPublishHonoursContextDeadline(t *testing.T) {
	t.Parallel()
	pub := &fakePublisher{}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := newSNSTest(&fakeSource{}, pub).Deliver(ctx, snsRaw(stdARN, uuid.NewString(), ""), snsData(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, ok := pub.ctx.Deadline(); !ok {
		t.Fatal("publish context lost the caller deadline")
	}
	// A context without any deadline still gets a bounded one.
	if err := newSNSTest(&fakeSource{}, pub).Deliver(context.Background(), snsRaw(stdARN, uuid.NewString(), ""), snsData(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, ok := pub.ctx.Deadline(); !ok {
		t.Fatal("publish context has no deadline")
	}
}

func TestDeliverFnRoutesSNSAndFailsClosedWithoutSource(t *testing.T) {
	t.Parallel()
	err := Deliver(t.Context(), "sns", snsRaw(stdARN, uuid.NewString(), ""), nil, snsData(), uuid.New())
	assertDelivery(t, err, false)
	if err := NewDeliverFn(nil)(t.Context(), "sns", snsRaw(stdARN, uuid.NewString(), ""), nil, snsData(), uuid.New()); err == nil {
		t.Fatal("nil source delivered")
	}
	src := &fakeSource{err: awscreds.ErrNotFound}
	fn := NewDeliverFn(src)
	assertDelivery(t, fn(t.Context(), "sns", snsRaw(stdARN, uuid.NewString(), ""), nil, snsData(), uuid.New()), false)
	if src.calls != 1 {
		t.Fatal("sns not routed to the AWS deliverer")
	}
}
