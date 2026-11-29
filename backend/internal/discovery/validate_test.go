package discovery

import (
	"strings"
	"testing"
)

func TestValidateRegions(t *testing.T) {
	good := [][]string{{"us-east-1"}, {"eu-west-3", "ap-southeast-2"}, {"us-gov-west-1"}, {"cn-north-1"}}
	for _, g := range good {
		if err := ValidateRegions(g); err != nil {
			t.Errorf("%v: %v", g, err)
		}
	}
	twenty1 := make([]string, 21)
	for i := range twenty1 {
		twenty1[i] = "us-east-1"
	}
	bad := [][]string{nil, {}, {""}, {"US-EAST-1"}, {"us-east"}, {"us-east-1 "}, {"us_east_1"}, {"us-east-1\n"}, {"x"}, twenty1, {"us-east-1", "us-east-1"}}
	for _, b := range bad {
		if err := ValidateRegions(b); err == nil {
			t.Errorf("%q: expected error", b)
		}
	}
}

func TestValidateRoleARN(t *testing.T) {
	good := []string{
		"arn:aws:iam::123456789012:role/PulseDiscovery",
		"arn:aws-cn:iam::123456789012:role/path/to/Role+=,.@-_",
		"arn:aws-us-gov:iam::123456789012:role/r",
	}
	for _, g := range good {
		if err := ValidateRoleARN(g); err != nil {
			t.Errorf("%s: %v", g, err)
		}
	}
	bad := []string{
		"", "arn:aws:iam::12345:role/x", "arn:aws:iam::123456789012:user/x", "arn:aws:s3:::bucket",
		"arn:aws:iam::123456789012:role/", "arn:aws:iam::123456789012:role/a b",
		"arn:aws:iam::123456789012:role/x\n", "arn:aws:iam::123456789012:role/" + strings.Repeat("a", 513),
		"arn:azure:iam::123456789012:role/x",
	}
	for _, b := range bad {
		if err := ValidateRoleARN(b); err == nil {
			t.Errorf("%q: expected error", b)
		}
	}
}

func TestValidateExternalID(t *testing.T) {
	good := []string{"ab", "my-external_id.1:2/3=+,@", strings.Repeat("a", 1224)}
	for _, g := range good {
		if err := ValidateExternalID(g); err != nil {
			t.Errorf("%q: %v", g, err)
		}
	}
	bad := []string{"", "a", strings.Repeat("a", 1225), "has space", "new\nline", "semi;colon", "quote\""}
	for _, b := range bad {
		if err := ValidateExternalID(b); err == nil {
			t.Errorf("%q: expected error", b)
		}
	}
}

func TestParseTemplateDefaultsAreSecure(t *testing.T) {
	tpl, err := ParseTemplate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if tpl.SkipTLSVerify {
		t.Fatal("skip_tls_verify must default to false")
	}
	if tpl.FollowRedirects || tpl.HTTPPath != "/" || !tpl.UseTargetGroupHealthPath || tpl.IntervalSeconds != 60 || tpl.TimeoutSeconds != 10 {
		t.Fatalf("defaults: %+v", tpl)
	}
	tpl2, err := ParseTemplate([]byte(`{"use_target_group_health_path":false}`))
	if err != nil || tpl2.UseTargetGroupHealthPath {
		t.Fatalf("explicit false lost: %+v %v", tpl2, err)
	}
}

func TestParseTemplateValidation(t *testing.T) {
	bad := []string{
		`{"interval_seconds":0}`, `{"interval_seconds":-1}`, `{"interval_seconds":86401}`,
		`{"timeout_seconds":0}`, `{"timeout_seconds":301}`,
		`{"interval_seconds":10,"timeout_seconds":20}`,
		`{"http_path":"nohead"}`, `{"http_path":"/a b"}`, `{"http_path":"/a\n"}`, `{"http_path":"//evil.example"}`,
		`{"http_path":"/` + strings.Repeat("a", 2048) + `"}`,
		`{"expected_statuses":[99]}`, `{"expected_statuses":[600]}`,
		`{"unknown":1}`, `[]`, `"x"`, `{"skip_tls_verify":"yes"}`,
	}
	for _, b := range bad {
		if _, err := ParseTemplate([]byte(b)); err == nil {
			t.Errorf("%s: expected error", b)
		}
	}
	tpl, err := ParseTemplate([]byte(`{"interval_seconds":30,"timeout_seconds":5,"http_path":"/health?x=1","expected_statuses":[200,204],"skip_tls_verify":true,"follow_redirects":true}`))
	if err != nil || !tpl.SkipTLSVerify || !tpl.FollowRedirects || tpl.HTTPPath != "/health?x=1" || len(tpl.ExpectedStatuses) != 2 {
		t.Fatalf("%+v %v", tpl, err)
	}
}

func TestValidateScalarOptions(t *testing.T) {
	if err := ValidateLBTypes([]string{"application", "network"}); err != nil {
		t.Error(err)
	}
	for _, b := range [][]string{nil, {}, {"gateway"}, {"application", "application"}} {
		if err := ValidateLBTypes(b); err == nil {
			t.Errorf("lb types %v accepted", b)
		}
	}
	if err := ValidateSchemes([]string{"internet-facing", "internal"}); err != nil {
		t.Error(err)
	}
	for _, b := range [][]string{nil, {"public"}, {"internal", "internal"}} {
		if err := ValidateSchemes(b); err == nil {
			t.Errorf("schemes %v accepted", b)
		}
	}
	for _, v := range []int{899, 86401, 0, -5} {
		if err := ValidateScanInterval(v); err == nil {
			t.Errorf("interval %d accepted", v)
		}
	}
	for _, v := range []int{900, 3600, 86400} {
		if err := ValidateScanInterval(v); err != nil {
			t.Errorf("interval %d rejected", v)
		}
	}
	for _, v := range []int{0, 1001, -1} {
		if err := ValidateMaxMonitors(v); err == nil {
			t.Errorf("max %d accepted", v)
		}
	}
	if err := ValidateMaxMonitors(1000); err != nil {
		t.Error(err)
	}
	if err := ValidateMode("auto"); err != nil {
		t.Error(err)
	}
	if err := ValidateMode("hybrid"); err == nil {
		t.Error("mode hybrid accepted")
	}
}
