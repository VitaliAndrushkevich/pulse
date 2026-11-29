package discovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	regionPattern   = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d$`)
	roleARNPattern  = regexp.MustCompile(`^arn:aws(-cn|-us-gov)?:iam::\d{12}:role/[\w+=,.@/-]{1,512}$`)
	externalIDChars = regexp.MustCompile(`^[\w+=,.@:/-]+$`)
	pathPattern     = regexp.MustCompile(`^/[^\s\x00-\x1f\x7f]*$`)
)

const (
	maxRegions     = 20
	maxHTTPPathLen = 2048
)

// ValidateRegions checks 1-20 unique well-formed region names.
func ValidateRegions(regions []string) error {
	if len(regions) < 1 || len(regions) > maxRegions {
		return fmt.Errorf("regions must contain between 1 and %d entries", maxRegions)
	}
	seen := map[string]bool{}
	for _, r := range regions {
		if !regionPattern.MatchString(r) {
			return errors.New("regions contains an invalid region name")
		}
		if seen[r] {
			return errors.New("regions must not contain duplicates")
		}
		seen[r] = true
	}
	return nil
}

// ValidateRoleARN checks an IAM role ARN.
func ValidateRoleARN(arn string) error {
	if !roleARNPattern.MatchString(arn) {
		return errors.New("role_arn must be an IAM role ARN")
	}
	return nil
}

// ValidateExternalID checks an STS external id (2-1224 chars).
func ValidateExternalID(id string) error {
	if len(id) < 2 || len(id) > 1224 || !externalIDChars.MatchString(id) {
		return errors.New("external_id must be 2-1224 characters from [A-Za-z0-9_+=,.@:/-]")
	}
	return nil
}

func validateSubset(name string, got, allowed []string) error {
	if len(got) < 1 {
		return fmt.Errorf("%s must contain at least one value", name)
	}
	seen := map[string]bool{}
	for _, g := range got {
		ok := false
		for _, a := range allowed {
			if g == a {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("%s must be a subset of: %s", name, strings.Join(allowed, ", "))
		}
		if seen[g] {
			return fmt.Errorf("%s must not contain duplicates", name)
		}
		seen[g] = true
	}
	return nil
}

// ValidateLBTypes checks the load balancer type list.
func ValidateLBTypes(v []string) error {
	return validateSubset("lb_types", v, []string{"application", "network"})
}

// ValidateSchemes checks the scheme list.
func ValidateSchemes(v []string) error {
	return validateSubset("schemes", v, []string{"internet-facing", "internal"})
}

// ValidateScanInterval checks the scan interval (15 minutes to 24 hours).
func ValidateScanInterval(sec int) error {
	if sec < 900 || sec > 86400 {
		return errors.New("scan_interval_seconds must be between 900 and 86400")
	}
	return nil
}

// ValidateMaxMonitors checks the per-source monitor cap.
func ValidateMaxMonitors(n int) error {
	if n < 1 || n > 1000 {
		return errors.New("max_monitors must be between 1 and 1000")
	}
	return nil
}

// ValidateMode checks the source mode.
func ValidateMode(m string) error {
	if m != "auto" && m != "manual" {
		return errors.New("mode must be auto or manual")
	}
	return nil
}

// Template configures the monitors a source creates.
type Template struct {
	IntervalSeconds          int32  `json:"interval_seconds"`
	TimeoutSeconds           int32  `json:"timeout_seconds"`
	HTTPPath                 string `json:"http_path"`
	UseTargetGroupHealthPath bool   `json:"use_target_group_health_path"`
	ExpectedStatuses         []int  `json:"expected_statuses,omitempty"`
	// SkipTLSVerify disables certificate verification for the created HTTP
	// monitors. It weakens security and is therefore opt-in (default false).
	SkipTLSVerify   bool `json:"skip_tls_verify"`
	FollowRedirects bool `json:"follow_redirects"`
}

type templateInput struct {
	IntervalSeconds          *int32 `json:"interval_seconds"`
	TimeoutSeconds           *int32 `json:"timeout_seconds"`
	HTTPPath                 string `json:"http_path"`
	UseTargetGroupHealthPath *bool  `json:"use_target_group_health_path"`
	ExpectedStatuses         []int  `json:"expected_statuses"`
	SkipTLSVerify            bool   `json:"skip_tls_verify"`
	FollowRedirects          bool   `json:"follow_redirects"`
}

// ParseTemplate decodes, defaults and validates a monitor template. Empty
// input yields the defaults.
func ParseTemplate(raw json.RawMessage) (Template, error) {
	var in templateInput
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return Template{}, errors.New("monitor_template is invalid")
		}
	}
	t := Template{
		IntervalSeconds: 60, TimeoutSeconds: 10, HTTPPath: "/", UseTargetGroupHealthPath: true,
		ExpectedStatuses: in.ExpectedStatuses, SkipTLSVerify: in.SkipTLSVerify, FollowRedirects: in.FollowRedirects,
	}
	if in.IntervalSeconds != nil {
		t.IntervalSeconds = *in.IntervalSeconds
	}
	if in.TimeoutSeconds != nil {
		t.TimeoutSeconds = *in.TimeoutSeconds
	}
	if in.HTTPPath != "" {
		t.HTTPPath = in.HTTPPath
	}
	if in.UseTargetGroupHealthPath != nil {
		t.UseTargetGroupHealthPath = *in.UseTargetGroupHealthPath
	}
	if t.IntervalSeconds < 1 || t.IntervalSeconds > 86400 {
		return Template{}, errors.New("monitor_template.interval_seconds must be between 1 and 86400")
	}
	if t.TimeoutSeconds < 1 || t.TimeoutSeconds > 300 || t.TimeoutSeconds > t.IntervalSeconds {
		return Template{}, errors.New("monitor_template.timeout_seconds must be between 1 and 300 and not exceed the interval")
	}
	if !validPath(t.HTTPPath) {
		return Template{}, errors.New("monitor_template.http_path must be an absolute path")
	}
	for _, s := range t.ExpectedStatuses {
		if s < 100 || s > 599 {
			return Template{}, errors.New("monitor_template.expected_statuses must be HTTP status codes")
		}
	}
	return t, nil
}

func validPath(p string) bool {
	return len(p) <= maxHTTPPathLen && pathPattern.MatchString(p) && !strings.HasPrefix(p, "//")
}

// JSON returns the normalized template for storage and responses.
func (t Template) JSON() json.RawMessage {
	b, _ := json.Marshal(t)
	return b
}
