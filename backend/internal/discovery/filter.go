// Package discovery scans AWS ALB/NLB listeners and turns them into ordinary
// Pulse monitors. A discovery source is configuration, never a monitor.
package discovery

import (
	"errors"
	"fmt"
	"unicode"
	"unicode/utf8"
)

const (
	maxTagFilters      = 10
	maxTagFilterKey    = 128
	maxTagFilterValues = 20
	maxTagFilterValue  = 256

	// IgnoreTagKey / IgnoreTagValue mark a load balancer Pulse must never monitor.
	IgnoreTagKey   = "pulse:ignore"
	IgnoreTagValue = "true"
)

// TagFilter matches a load balancer tag. Empty Values means "key exists".
type TagFilter struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}

func (f TagFilter) matches(tags map[string]string) bool {
	v, ok := tags[f.Key]
	if !ok {
		return false
	}
	if len(f.Values) == 0 {
		return true
	}
	for _, want := range f.Values {
		if v == want {
			return true
		}
	}
	return false
}

// MatchTags reports whether a load balancer with tags is in scope. Include
// items are ANDed (values within an item are ORed); any matching exclude item
// removes the load balancer. pulse:ignore=true is always excluded.
func MatchTags(tags map[string]string, include, exclude []TagFilter) bool {
	if tags[IgnoreTagKey] == IgnoreTagValue {
		return false
	}
	for _, f := range exclude {
		if f.matches(tags) {
			return false
		}
	}
	for _, f := range include {
		if !f.matches(tags) {
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// ValidateTagFilters checks the size and content limits of a filter list.
func ValidateTagFilters(fs []TagFilter) error {
	if len(fs) > maxTagFilters {
		return fmt.Errorf("at most %d tag filters are allowed", maxTagFilters)
	}
	for i, f := range fs {
		n := utf8.RuneCountInString(f.Key)
		if n < 1 || n > maxTagFilterKey || hasControl(f.Key) {
			return fmt.Errorf("tag filter %d: key must be 1-%d characters without control characters", i, maxTagFilterKey)
		}
		if len(f.Values) > maxTagFilterValues {
			return fmt.Errorf("tag filter %d: at most %d values are allowed", i, maxTagFilterValues)
		}
		for _, v := range f.Values {
			if utf8.RuneCountInString(v) > maxTagFilterValue || hasControl(v) {
				return fmt.Errorf("tag filter %d: values must be at most %d characters without control characters", i, maxTagFilterValue)
			}
		}
	}
	return nil
}

var errInvalid = errors.New("invalid")
