package config

import "testing"

func TestAWSAmbientCredentialsDefaultsFalse(t *testing.T) {
	t.Setenv("PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS", "")
	if LoadApp().AWSAllowAmbientCredentials {
		t.Fatal("must default to false")
	}
	for _, v := range []string{"1", "TRUE", "yes"} {
		t.Setenv("PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS", v)
		if LoadApp().AWSAllowAmbientCredentials {
			t.Fatalf("%q must not enable ambient credentials", v)
		}
	}
	t.Setenv("PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS", "true")
	if !LoadApp().AWSAllowAmbientCredentials {
		t.Fatal("true must enable")
	}
}

func TestDiscoveryWorkers(t *testing.T) {
	cases := map[string]int{"": 4, "1": 1, "8": 8, "32": 32, "0": 4, "-3": 4, "33": 4, "abc": 4, "999999": 4}
	for in, want := range cases {
		t.Setenv("PULSE_DISCOVERY_WORKERS", in)
		if got := LoadApp().DiscoveryWorkers; got != want {
			t.Errorf("%q: got %d want %d", in, got, want)
		}
	}
}
