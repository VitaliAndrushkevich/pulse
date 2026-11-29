package discovery

import (
	"strings"
	"testing"
)

func TestMatchTags(t *testing.T) {
	tags := map[string]string{"env": "prod", "team": "core", "empty": ""}
	cases := []struct {
		name             string
		include, exclude []TagFilter
		tags             map[string]string
		want             bool
	}{
		{"no filters", nil, nil, tags, true},
		{"include value match", []TagFilter{{Key: "env", Values: []string{"prod", "stage"}}}, nil, tags, true},
		{"include value miss", []TagFilter{{Key: "env", Values: []string{"stage"}}}, nil, tags, false},
		{"include key exists", []TagFilter{{Key: "team"}}, nil, tags, true},
		{"include key missing", []TagFilter{{Key: "owner"}}, nil, tags, false},
		{"include AND across items", []TagFilter{{Key: "env", Values: []string{"prod"}}, {Key: "team", Values: []string{"x"}}}, nil, tags, false},
		{"include AND all match", []TagFilter{{Key: "env", Values: []string{"prod"}}, {Key: "team"}}, nil, tags, true},
		{"exclude match", nil, []TagFilter{{Key: "env", Values: []string{"prod"}}}, tags, false},
		{"exclude key exists", nil, []TagFilter{{Key: "team"}}, tags, false},
		{"exclude miss", nil, []TagFilter{{Key: "env", Values: []string{"stage"}}}, tags, true},
		{"implicit pulse:ignore=true", nil, nil, map[string]string{"pulse:ignore": "true"}, false},
		{"pulse:ignore other value kept", nil, nil, map[string]string{"pulse:ignore": "false"}, true},
		{"exclude wins over include", []TagFilter{{Key: "env"}}, []TagFilter{{Key: "team"}}, tags, false},
		{"nil tags with include", []TagFilter{{Key: "env"}}, nil, nil, false},
		{"values are case sensitive", []TagFilter{{Key: "env", Values: []string{"Prod"}}}, nil, tags, false},
	}
	for _, tc := range cases {
		if got := MatchTags(tc.tags, tc.include, tc.exclude); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestValidateTagFilters(t *testing.T) {
	many := make([]TagFilter, 11)
	for i := range many {
		many[i] = TagFilter{Key: "k"}
	}
	vals := make([]string, 21)
	for i := range vals {
		vals[i] = "v"
	}
	bad := [][]TagFilter{
		many,
		{{Key: ""}},
		{{Key: strings.Repeat("k", 129)}},
		{{Key: "k", Values: vals}},
		{{Key: "k", Values: []string{strings.Repeat("v", 257)}}},
		{{Key: "k\x00"}},
		{{Key: "k", Values: []string{"a\nb"}}},
	}
	for i, f := range bad {
		if err := ValidateTagFilters(f); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
	ok := []TagFilter{{Key: strings.Repeat("k", 128), Values: []string{strings.Repeat("v", 256)}}, {Key: "aws:cloudformation:stack"}}
	if err := ValidateTagFilters(ok); err != nil {
		t.Errorf("valid filters rejected: %v", err)
	}
	if err := ValidateTagFilters(nil); err != nil {
		t.Errorf("nil rejected: %v", err)
	}
}
