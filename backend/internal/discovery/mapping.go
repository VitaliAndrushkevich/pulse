package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aws/smithy-go"

	"github.com/VitaliAndrushkevich/pulse/internal/tags"
)

// HostTagKey names the load balancer tag that sets the monitored hostname.
const HostTagKey = "pulse:host"

// Found is one listener of one load balancer.
type Found struct {
	AccountID   string
	Region      string
	LBARN       string
	LBName      string
	LBType      string // application | network
	Scheme      string
	DNSName     string
	ListenerARN string
	Protocol    string
	Port        int32
	Host        *string // validated pulse:host tag
	HealthPath  *string // target group health check path (ALB)
	Tags        map[string]string
}

// Mapped is the monitor a Found listener becomes.
type Mapped struct {
	Name            string
	Type            string
	Target          string
	IntervalSeconds int32
	TimeoutSeconds  int32
	Settings        json.RawMessage
	Tags            []tags.TagRequest
}

var labelPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// internalSuffixes are name suffixes that resolve inside a private network.
// A pulse:host tag may never point at them.
var internalSuffixes = []string{".local", ".localhost", ".internal", ".svc", ".cluster.local", ".lan", ".home.arpa", ".corp"}

// validHostname accepts public-looking RFC 1123 DNS names. Literal IPs, anything
// with a port, path or userinfo, single-label names, localhost and well-known
// internal suffixes are rejected so a tag cannot redirect checks inward.
func validHostname(h string) bool {
	if h == "" || len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	lower := strings.ToLower(h)
	if lower == "localhost" {
		return false
	}
	for _, suffix := range internalSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}
	labels := strings.Split(h, ".")
	allNumeric := true
	for _, l := range labels {
		if !labelPattern.MatchString(l) {
			return false
		}
		if strings.IndexFunc(l, func(r rune) bool { return !unicode.IsDigit(r) }) >= 0 {
			allNumeric = false
		}
	}
	return !allNumeric
}

// MapMonitor converts a listener into a monitor definition.
func MapMonitor(f Found, t Template, sourceID string) (Mapped, error) {
	if f.DNSName == "" || f.Port < 1 || f.Port > 65535 {
		return Mapped{}, errors.New("listener has no usable address")
	}
	m := Mapped{
		Name:            f.LBName + " " + f.Protocol + ":" + strconv.Itoa(int(f.Port)),
		IntervalSeconds: t.IntervalSeconds,
		TimeoutSeconds:  t.TimeoutSeconds,
		Settings:        json.RawMessage(`{}`),
	}
	switch f.LBType {
	case "application":
		var scheme string
		var defPort int32
		switch f.Protocol {
		case "HTTPS":
			scheme, defPort = "https", 443
		case "HTTP":
			scheme, defPort = "http", 80
		default:
			return Mapped{}, errors.New("unsupported protocol for application load balancer")
		}
		host := f.DNSName
		if f.Host != nil && validHostname(*f.Host) {
			host = *f.Host
		}
		path := t.HTTPPath
		if t.UseTargetGroupHealthPath && f.HealthPath != nil && validPath(*f.HealthPath) {
			path = *f.HealthPath
		}
		authority := host
		if f.Port != defPort {
			authority += ":" + strconv.Itoa(int(f.Port))
		}
		m.Type = "http"
		m.Target = scheme + "://" + authority + path
		settings := map[string]any{}
		if len(t.ExpectedStatuses) > 0 {
			settings["expected_statuses"] = t.ExpectedStatuses
		}
		if t.SkipTLSVerify {
			settings["skip_tls_verify"] = true
		}
		if t.FollowRedirects {
			settings["follow_redirects"] = true
		}
		b, _ := json.Marshal(settings)
		m.Settings = b
	case "network":
		switch f.Protocol {
		case "TCP", "TLS":
			m.Type = "tcp"
		case "UDP", "TCP_UDP":
			m.Type = "udp"
		default:
			return Mapped{}, errors.New("unsupported protocol for network load balancer")
		}
		m.Target = f.DNSName + ":" + strconv.Itoa(int(f.Port))
	default:
		return Mapped{}, errors.New("unsupported load balancer type")
	}
	m.Tags = buildTags(f, sourceID)
	return m, nil
}

// ListenerTag is the stable, short identity of a listener written to its
// monitor ("aws_discovery_listener"). Together with the source id it lets a
// later scan find the monitor again when the database link was never stored.
func ListenerTag(listenerARN string) string {
	sum := sha256.Sum256([]byte(listenerARN))
	return hex.EncodeToString(sum[:])[:24]
}

var tagKeyClean = regexp.MustCompile(`[^a-z0-9_-]`)

const maxMappedTags = 20

// buildTags returns fixed discovery tags plus sanitized load balancer tags.
// Pulse tag keys cannot contain ':', so the "aws:" namespace is written
// "aws_". Invalid or oversized LB tags are skipped; the total stays within
// the monitor tag limit.
func buildTags(f Found, sourceID string) []tags.TagRequest {
	out := []tags.TagRequest{
		{Key: "aws_account", Value: f.AccountID},
		{Key: "aws_region", Value: f.Region},
		{Key: "aws_lb", Value: f.LBName},
		{Key: "aws_discovery_source", Value: sourceID},
		{Key: "aws_discovery_listener", Value: ListenerTag(f.ListenerARN)},
	}
	keys := make([]string, 0, len(f.Tags))
	for k := range f.Tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	used := map[string]bool{}
	for _, t := range out {
		used[t.Key] = true
	}
	for _, k := range keys {
		if len(out) >= maxMappedTags {
			break
		}
		if strings.HasPrefix(strings.ToLower(k), "aws:") || strings.HasPrefix(strings.ToLower(k), "pulse:") {
			continue
		}
		key := "aws_" + tagKeyClean.ReplaceAllString(strings.ToLower(strings.TrimSpace(k)), "_")
		if len(key) > 64 {
			continue
		}
		v := f.Tags[k]
		if v == "" || utf8.RuneCountInString(v) > 256 || len(v) > 256 || hasControl(v) || used[key] {
			continue
		}
		if len(key) == len("aws_") {
			continue
		}
		cand := tags.TagRequest{Key: key, Value: v}
		if validateMappedTags(append(append([]tags.TagRequest{}, out...), cand)) != nil {
			continue
		}
		used[key] = true
		out = append(out, cand)
	}
	return out
}

// validateMappedTags applies the same rules as the monitor API.
func validateMappedTags(t []tags.TagRequest) error { return tags.ValidateTags(t) }

// ManagedHash fingerprints the fields discovery manages on a monitor. JSON
// settings are canonicalised so key order and whitespace do not matter.
func ManagedHash(name, typ, target string, interval, timeout int32, settings json.RawMessage) string {
	var s any
	if len(settings) > 0 {
		_ = json.Unmarshal(settings, &s)
	}
	canon, _ := json.Marshal(s)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%s", name, typ, target, interval, timeout, canon)))
	return hex.EncodeToString(sum[:])
}

// Hash is the ManagedHash of the mapped monitor.
func (m Mapped) Hash() string {
	return ManagedHash(m.Name, m.Type, m.Target, m.IntervalSeconds, m.TimeoutSeconds, m.Settings)
}

var awsCodePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// SafeAWSError reduces an error to fixed text plus a validated AWS error
// code. Raw messages can carry ARNs, request ids or signed values.
func SafeAWSError(err error) string {
	if err == nil {
		return ""
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && awsCodePattern.MatchString(apiErr.ErrorCode()) {
		return "AWS error: " + apiErr.ErrorCode()
	}
	return "AWS request failed"
}
