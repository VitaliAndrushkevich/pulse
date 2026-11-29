package discovery

import (
	"encoding/json"
	"strings"
	"testing"
)

func alb(proto string, port int32) Found {
	return Found{
		AccountID: "123456789012", Region: "eu-west-1",
		LBARN: "arn:aws:elasticloadbalancing:eu-west-1:123456789012:loadbalancer/app/web/abc", LBName: "web",
		LBType: "application", Scheme: "internet-facing", DNSName: "web-1.eu-west-1.elb.amazonaws.com",
		ListenerARN: "arn:l/1", Protocol: proto, Port: port, Tags: map[string]string{"Env": "prod"},
	}
}

func mustTpl(t *testing.T, raw string) Template {
	t.Helper()
	tpl, err := ParseTemplate([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

func TestMapALBHTTPSUsesDNSByDefault(t *testing.T) {
	m, err := MapMonitor(alb("HTTPS", 443), mustTpl(t, `{}`), "src-1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != "http" || m.Target != "https://web-1.eu-west-1.elb.amazonaws.com/" || m.Name != "web HTTPS:443" {
		t.Fatalf("%+v", m)
	}
}

func TestMapALBHostAndNonDefaultPort(t *testing.T) {
	f := alb("HTTPS", 8443)
	h := "app.example.com"
	f.Host = &h
	m, err := MapMonitor(f, mustTpl(t, `{"http_path":"/ping"}`), "s")
	if err != nil {
		t.Fatal(err)
	}
	if m.Target != "https://app.example.com:8443/ping" {
		t.Fatal(m.Target)
	}
	f2 := alb("HTTP", 80)
	m2, _ := MapMonitor(f2, mustTpl(t, `{}`), "s")
	if m2.Target != "http://web-1.eu-west-1.elb.amazonaws.com/" {
		t.Fatal(m2.Target)
	}
}

func TestMapALBTargetGroupHealthPath(t *testing.T) {
	f := alb("HTTP", 80)
	hp := "/healthz"
	f.HealthPath = &hp
	m, _ := MapMonitor(f, mustTpl(t, `{"http_path":"/tpl"}`), "s")
	if !strings.HasSuffix(m.Target, "/healthz") {
		t.Fatal(m.Target)
	}
	m, _ = MapMonitor(f, mustTpl(t, `{"http_path":"/tpl","use_target_group_health_path":false}`), "s")
	if !strings.HasSuffix(m.Target, "/tpl") {
		t.Fatal(m.Target)
	}
	bad := "no-slash"
	f.HealthPath = &bad
	m, _ = MapMonitor(f, mustTpl(t, `{"http_path":"/tpl"}`), "s")
	if !strings.HasSuffix(m.Target, "/tpl") {
		t.Fatalf("invalid health path must fall back: %s", m.Target)
	}
}

func TestMapSettingsNeverSkipTLSByDefault(t *testing.T) {
	m, _ := MapMonitor(alb("HTTPS", 443), mustTpl(t, `{}`), "s")
	var s map[string]any
	if err := json.Unmarshal(m.Settings, &s); err != nil {
		t.Fatal(err)
	}
	if _, ok := s["skip_tls_verify"]; ok {
		t.Fatalf("skip_tls_verify must be absent by default: %s", m.Settings)
	}
	m, _ = MapMonitor(alb("HTTPS", 443), mustTpl(t, `{"skip_tls_verify":true,"follow_redirects":true,"expected_statuses":[200,301]}`), "s")
	json.Unmarshal(m.Settings, &s)
	if s["skip_tls_verify"] != true || s["follow_redirects"] != true || s["expected_statuses"] == nil {
		t.Fatalf("%s", m.Settings)
	}
}

func TestMapNLB(t *testing.T) {
	f := alb("TCP", 5432)
	f.LBType = "network"
	h := "ignored.example.com"
	f.Host = &h
	m, err := MapMonitor(f, mustTpl(t, `{}`), "s")
	if err != nil || m.Type != "tcp" || m.Target != "web-1.eu-west-1.elb.amazonaws.com:5432" || string(m.Settings) != "{}" {
		t.Fatalf("%+v %v", m, err)
	}
	f.Host = nil
	for proto, want := range map[string]string{"TLS": "tcp", "UDP": "udp", "TCP_UDP": "udp"} {
		f.Protocol = proto
		m, err := MapMonitor(f, mustTpl(t, `{}`), "s")
		if err != nil || m.Type != want {
			t.Errorf("%s: %+v %v", proto, m, err)
		}
	}
}

func TestMapRejectsUnsupportedCombos(t *testing.T) {
	f := alb("TCP", 80) // TCP on an ALB is impossible
	if _, err := MapMonitor(f, mustTpl(t, `{}`), "s"); err == nil {
		t.Error("ALB TCP accepted")
	}
	f = alb("HTTP", 80)
	f.LBType = "network"
	if _, err := MapMonitor(f, mustTpl(t, `{}`), "s"); err == nil {
		t.Error("NLB HTTP accepted")
	}
	f = alb("GENEVE", 6081)
	f.LBType = "gateway"
	if _, err := MapMonitor(f, mustTpl(t, `{}`), "s"); err == nil {
		t.Error("gateway accepted")
	}
	f = alb("HTTP", 80)
	f.DNSName = ""
	if _, err := MapMonitor(f, mustTpl(t, `{}`), "s"); err == nil {
		t.Error("empty dns accepted")
	}
	f = alb("HTTP", 0)
	if _, err := MapMonitor(f, mustTpl(t, `{}`), "s"); err == nil {
		t.Error("port 0 accepted")
	}
}

func TestMapTags(t *testing.T) {
	f := alb("HTTP", 80)
	f.Tags = map[string]string{
		"Env": "prod", "pulse:host": "x.example.com", "aws:cloudformation:stack-name": "s",
		"Team Name": "core", "empty": "", "ctrl": "a\x01b", "long": strings.Repeat("v", 257),
	}
	m, err := MapMonitor(f, mustTpl(t, `{}`), "src-uuid")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, tg := range m.Tags {
		got[tg.Key] = tg.Value
	}
	for k, v := range map[string]string{
		"aws_account": "123456789012", "aws_region": "eu-west-1", "aws_lb": "web",
		"aws_discovery_source": "src-uuid", "aws_env": "prod", "aws_team_name": "core",
	} {
		if got[k] != v {
			t.Errorf("tag %s=%q want %q (all: %v)", k, got[k], v, got)
		}
	}
	for _, k := range []string{"aws_pulse_host", "aws_aws_cloudformation_stack-name", "aws_empty", "aws_ctrl", "aws_long"} {
		if _, ok := got[k]; ok {
			t.Errorf("tag %s must be skipped", k)
		}
	}
}

func TestMapTagsRespectLimitAndValidity(t *testing.T) {
	f := alb("HTTP", 80)
	f.Tags = map[string]string{}
	for i := 0; i < 40; i++ {
		f.Tags["k"+string(rune('a'+i%26))+string(rune('a'+i/26))] = "v"
	}
	m, err := MapMonitor(f, mustTpl(t, `{}`), "s")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tags) > 20 {
		t.Fatalf("tags = %d", len(m.Tags))
	}
	if err := validateMappedTags(m.Tags); err != nil {
		t.Fatalf("mapped tags fail shared validation: %v", err)
	}
}

func TestHostTagMustBeValidHostname(t *testing.T) {
	f := alb("HTTPS", 443)
	f.Tags = map[string]string{"pulse:host": "evil.com/path?x"}
	m, err := MapMonitor(f, mustTpl(t, `{}`), "s")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Target, "elb.amazonaws.com") {
		t.Fatalf("invalid host tag used: %s", m.Target)
	}
	for _, ok := range []string{"app.example.com", "a-b.c1.io", "web.corp.example.com", "x.internalcorp.com"} {
		if !validHostname(ok) {
			t.Errorf("%s rejected", ok)
		}
	}
	for _, bad := range []string{"", "-a.com", "a..com", "a b", "a/b", "a:80", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 130) + "com", "1.2.3.4", "ex_ample.com",
		"localhost", "LOCALHOST", "intranet", "kubernetes.default.svc", "a.b.svc.cluster.local", "metadata.google.internal",
		"printer.local", "x.localhost", "router.lan", "nas.home.arpa", "dc.corp", "Host.INTERNAL", "foo.svc", "foo.cluster.local"} {
		if validHostname(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestHashStableAndSensitive(t *testing.T) {
	a, _ := MapMonitor(alb("HTTP", 80), mustTpl(t, `{}`), "s")
	b, _ := MapMonitor(alb("HTTP", 80), mustTpl(t, `{}`), "s")
	if a.Hash() != b.Hash() || a.Hash() == "" {
		t.Fatal("hash not stable")
	}
	c, _ := MapMonitor(alb("HTTP", 80), mustTpl(t, `{"timeout_seconds":5}`), "s")
	if a.Hash() == c.Hash() {
		t.Fatal("hash ignores timeout")
	}
	// Settings key order / whitespace must not matter (Postgres jsonb reorders).
	x := ManagedHash("n", "http", "t", 60, 10, json.RawMessage(`{"a":1,"b":2}`))
	y := ManagedHash("n", "http", "t", 60, 10, json.RawMessage(`{ "b":2, "a":1 }`))
	if x != y {
		t.Fatal("hash depends on json formatting")
	}
}

func TestSafeAWSError(t *testing.T) {
	if got := SafeAWSError(nil); got != "" {
		t.Fatal(got)
	}
	e := &fakeAPIError{code: "AccessDenied", msg: "User: arn:aws:iam::123456789012:user/x secret=abcd"}
	got := SafeAWSError(e)
	if got != "AWS error: AccessDenied" {
		t.Fatal(got)
	}
	e2 := &fakeAPIError{code: "bad code\nwith newline", msg: "m"}
	if got := SafeAWSError(e2); strings.Contains(got, "newline") || got != "AWS request failed" {
		t.Fatal(got)
	}
	if got := SafeAWSError(errString("secret AKIAxxxx leaked")); strings.Contains(got, "leaked") {
		t.Fatal(got)
	}
}
