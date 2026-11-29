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
