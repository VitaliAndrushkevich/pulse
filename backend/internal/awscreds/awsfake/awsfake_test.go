package awsfake

import (
	"regexp"
	"testing"
)

var (
	keyIDPattern  = regexp.MustCompile(`^(AKIA|ASIA)[A-Z0-9]{16}$`)
	secretPattern = regexp.MustCompile(`^[A-Za-z0-9/+=]{40}$`)
)

func TestKeyIDMatchesAWSFormat(t *testing.T) {
	for _, tc := range []struct{ prefix, suffix string }{{"AKIA", "MNOP"}, {"ASIA", "0001"}, {"AKIA", ""}} {
		id := KeyID(tc.prefix, tc.suffix)
		if !keyIDPattern.MatchString(id) {
			t.Errorf("KeyID(%q, %q) = %q does not match the key ID format", tc.prefix, tc.suffix, id)
		}
		if got := id[len(id)-len(tc.suffix):]; got != tc.suffix {
			t.Errorf("KeyID(%q, %q) ends with %q", tc.prefix, tc.suffix, got)
		}
	}
}

func TestSecretMatchesAWSFormatAndDependsOnSeed(t *testing.T) {
	a, b := Secret("A"), Secret("B")
	for _, s := range []string{a, b} {
		if !secretPattern.MatchString(s) {
			t.Errorf("Secret = %q does not match the secret format", s)
		}
	}
	if a == b {
		t.Fatal("different seeds must give different secrets")
	}
}

func TestKeyIDPanicsWhenTooLong(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	KeyID("AKIA", "0123456789")
}
