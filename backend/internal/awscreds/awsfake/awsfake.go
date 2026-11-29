// Package awsfake builds obviously fake AWS access key fixtures for tests.
//
// Values are assembled at runtime so no key-shaped literal appears in the
// source tree. That keeps secret scanners (GitHub push protection, gitleaks)
// quiet without excluding test paths from scanning, so a real key committed
// to a test file would still be caught. Never use these values outside tests.
package awsfake

import "strings"

// keyIDBody is the fixed, clearly fake middle part of every fake key ID.
const keyIDBody = "TESTONLY"

// KeyID returns a 20-character key ID: prefix (for example "AKIA" or "ASIA"),
// a fake body, zero padding, and suffix as the last characters. The suffix
// controls the hint the API shows ("AKIA...<last 4>"). prefix and suffix must
// use A-Z and 0-9 to match the AWS key ID format.
func KeyID(prefix, suffix string) string {
	pad := 20 - len(prefix) - len(keyIDBody) - len(suffix)
	if pad < 0 {
		panic("awsfake: prefix and suffix too long for a 20-character key ID")
	}
	return prefix + keyIDBody + strings.Repeat("0", pad) + suffix
}

// Secret returns a 40-character fake secret access key built from seed.
// Different seeds give different secrets. seed must use A-Z, a-z, 0-9, '/',
// '+' or '=' to match the AWS secret format.
func Secret(seed string) string {
	if seed == "" {
		panic("awsfake: empty seed")
	}
	return strings.Repeat("fake"+seed+"/", 40)[:40]
}
