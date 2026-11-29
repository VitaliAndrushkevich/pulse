package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	"github.com/VitaliAndrushkevich/pulse/internal/notification"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/smithy-go"
	"github.com/google/uuid"
)

const (
	// maxSNSMessageBytes is the SNS payload limit (256 KiB).
	maxSNSMessageBytes = 256 * 1024
	maxSNSSubjectChars = 100
	snsDefaultTimeout  = 10 * time.Second
)

// DeliverFn is the signature the dispatcher uses for native providers.
type DeliverFn func(context.Context, string, json.RawMessage, []byte, notification.TemplateData, uuid.UUID) error

// AWSConfigSource builds an SDK config for a stored credential and a region.
// Implementations must return fixed sentinel errors (see internal/awscreds).
type AWSConfigSource interface {
	AWSConfig(ctx context.Context, id uuid.UUID, region string) (aws.Config, error)
}

// SNSPublisher is the subset of the SNS client used for delivery.
type SNSPublisher interface {
	Publish(ctx context.Context, in *sns.PublishInput, opts ...func(*sns.Options)) (*sns.PublishOutput, error)
}

// SNSDeliverer publishes Pulse notifications to SNS topics.
type SNSDeliverer struct {
	Configs      AWSConfigSource
	NewPublisher func(aws.Config) SNSPublisher
}

// NewSNSDeliverer returns a deliverer that talks to the real SNS API.
func NewSNSDeliverer(src AWSConfigSource) *SNSDeliverer {
	return &SNSDeliverer{Configs: src, NewPublisher: func(cfg aws.Config) SNSPublisher { return sns.NewFromConfig(cfg) }}
}

// NewDeliverFn returns a DeliverFn handling every native provider, with SNS
// resolving credentials through src. A nil src makes SNS fail closed.
func NewDeliverFn(src AWSConfigSource) DeliverFn {
	var d *SNSDeliverer
	if src != nil {
		d = NewSNSDeliverer(src)
	}
	return func(ctx context.Context, kind string, raw json.RawMessage, key []byte, data notification.TemplateData, id uuid.UUID) error {
		if kind == "sns" {
			if d == nil {
				return errSNSNotConfigured()
			}
			return d.Deliver(ctx, raw, data, id)
		}
		return Deliver(ctx, kind, raw, key, data, id)
	}
}

func errSNSNotConfigured() error {
	return notification.NewNonRetryableError(fmt.Errorf("SNS delivery is not configured"))
}

// Deliver publishes one notification. Errors never contain keys, signed
// headers, or raw AWS response bodies; only a validated AWS error code.
func (d *SNSDeliverer) Deliver(ctx context.Context, raw json.RawMessage, data notification.TemplateData, deliveryID uuid.UUID) error {
	cfg, _, err := decode(raw)
	if err != nil || validateSNS(cfg) != nil {
		return notification.NewNonRetryableError(fmt.Errorf("invalid sns configuration"))
	}
	region, fifo, _ := ParseTopicARN(cfg.TopicARN)
	credID, _ := parseCredentialID(cfg.AWSCredentialID)
	if d == nil || d.Configs == nil || d.NewPublisher == nil {
		return errSNSNotConfigured()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, snsDefaultTimeout)
		defer cancel()
	}
	awsCfg, err := d.Configs.AWSConfig(ctx, credID, region)
	if err != nil {
		return classifyCredentialError(err)
	}
	awsCfg.Region = region
	in := &sns.PublishInput{
		TopicArn: aws.String(cfg.TopicARN),
		Subject:  aws.String(snsSubject(data)),
		Message:  aws.String(capBytes(message(data), maxSNSMessageBytes)),
	}
	if fifo {
		group := cfg.MessageGroupID
		if group == "" {
			group = defaultMessageGroupID
		}
		if deliveryID == uuid.Nil {
			deliveryID = uuid.New()
		}
		in.MessageGroupId = aws.String(group)
		in.MessageDeduplicationId = aws.String(deliveryID.String())
	}
	if _, err := d.NewPublisher(awsCfg).Publish(ctx, in); err != nil {
		return classifyPublishError(err)
	}
	return nil
}

func classifyCredentialError(err error) error {
	switch {
	case errors.Is(err, awscreds.ErrLoad):
		return notification.NewRetryableError(fmt.Errorf("cannot load AWS credential"))
	case errors.Is(err, awscreds.ErrNotFound):
		return notification.NewNonRetryableError(fmt.Errorf("AWS credential not found"))
	case errors.Is(err, awscreds.ErrDecrypt):
		return notification.NewNonRetryableError(fmt.Errorf("cannot decrypt AWS credential"))
	case errors.Is(err, awscreds.ErrNoCredentials):
		return notification.NewNonRetryableError(fmt.Errorf("no AWS credentials configured"))
	default:
		return notification.NewNonRetryableError(fmt.Errorf("AWS credential unavailable"))
	}
}

var safeAWSCode = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

var retryableCodes = map[string]bool{
	"Throttling": true, "ThrottlingException": true, "ThrottledException": true,
	"RequestLimitExceeded": true, "KMSThrottling": true, "InternalError": true,
	"InternalFailure": true, "ServiceUnavailable": true, "RequestTimeout": true,
	"RequestTimeoutException": true,
}

type httpStatuser interface{ HTTPStatusCode() int }

// classifyPublishError maps an SDK error to a delivery error without echoing
// any provider-supplied text other than a validated error code.
func classifyPublishError(err error) error {
	var status httpStatuser
	hasStatus := errors.As(err, &status)
	serverStatus := hasStatus && (status.HTTPStatusCode() >= 500 || status.HTTPStatusCode() == 429)
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := apiErr.ErrorCode()
		label := "AWS error"
		if safeAWSCode.MatchString(code) {
			label = code
		}
		out := fmt.Errorf("SNS publish failed (%s)", label)
		if retryableCodes[code] || serverStatus || apiErr.ErrorFault() == smithy.FaultServer {
			return notification.NewRetryableError(out)
		}
		return notification.NewNonRetryableError(out)
	}
	if hasStatus {
		out := fmt.Errorf("SNS publish failed (HTTP %d)", status.HTTPStatusCode())
		if serverStatus {
			return notification.NewRetryableError(out)
		}
		return notification.NewNonRetryableError(out)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return notification.NewRetryableError(fmt.Errorf("SNS publish timed out"))
	}
	return notification.NewRetryableError(fmt.Errorf("SNS publish failed (network error)"))
}

// snsSubject builds an ASCII-printable, single-line subject of at most 100 characters.
func snsSubject(data notification.TemplateData) string {
	kind := "Monitor"
	if data.ResourceKind == "heartbeat" {
		kind = "Heartbeat"
	}
	raw := fmt.Sprintf("Pulse %s %s: %s", kind, data.Status, data.Monitor.Name)
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r > 0x7e {
			r = '?'
		}
		b.WriteRune(r)
	}
	subject := strings.TrimSpace(b.String())
	if len(subject) > maxSNSSubjectChars {
		subject = strings.TrimSpace(subject[:maxSNSSubjectChars])
	}
	if subject == "" {
		return "Pulse notification"
	}
	return subject
}

// capBytes truncates s to at most limit bytes on a rune boundary.
func capBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
