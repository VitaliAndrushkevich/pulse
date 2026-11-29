package discovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
)

type fakeLB struct {
	lb        types.LoadBalancer
	tags      []types.Tag
	listeners []types.Listener
}

type fakeELB struct {
	lbs          []fakeLB
	pageSize     int
	tgPaths      map[string]string // tg arn -> health path
	tgProto      map[string]types.ProtocolEnum
	tagCalls     []int
	tgCalls      int
	failDescribe error
	failTags     error
	failTG       error
}

func (f *fakeELB) DescribeLoadBalancers(_ context.Context, in *elbv2.DescribeLoadBalancersInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeLoadBalancersOutput, error) {
	if f.failDescribe != nil {
		return nil, f.failDescribe
	}
	start := 0
	if in.Marker != nil {
		fmt.Sscanf(*in.Marker, "%d", &start)
	}
	size := f.pageSize
	if size == 0 {
		size = len(f.lbs)
	}
	end := start + size
	if end > len(f.lbs) {
		end = len(f.lbs)
	}
	out := &elbv2.DescribeLoadBalancersOutput{}
	for _, l := range f.lbs[start:end] {
		out.LoadBalancers = append(out.LoadBalancers, l.lb)
	}
	if end < len(f.lbs) {
		out.NextMarker = aws.String(fmt.Sprint(end))
	}
	return out, nil
}

func (f *fakeELB) DescribeListeners(_ context.Context, in *elbv2.DescribeListenersInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeListenersOutput, error) {
	for _, l := range f.lbs {
		if aws.ToString(l.lb.LoadBalancerArn) == aws.ToString(in.LoadBalancerArn) {
			return &elbv2.DescribeListenersOutput{Listeners: l.listeners}, nil
		}
	}
	return &elbv2.DescribeListenersOutput{}, nil
}

func (f *fakeELB) DescribeTags(_ context.Context, in *elbv2.DescribeTagsInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeTagsOutput, error) {
	if f.failTags != nil {
		return nil, f.failTags
	}
	f.tagCalls = append(f.tagCalls, len(in.ResourceArns))
	out := &elbv2.DescribeTagsOutput{}
	for _, arn := range in.ResourceArns {
		for _, l := range f.lbs {
			if aws.ToString(l.lb.LoadBalancerArn) == arn {
				out.TagDescriptions = append(out.TagDescriptions, types.TagDescription{ResourceArn: aws.String(arn), Tags: l.tags})
			}
		}
	}
	return out, nil
}

func (f *fakeELB) DescribeTargetGroups(_ context.Context, in *elbv2.DescribeTargetGroupsInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeTargetGroupsOutput, error) {
	f.tgCalls++
	if f.failTG != nil {
		return nil, f.failTG
	}
	out := &elbv2.DescribeTargetGroupsOutput{}
	for _, arn := range in.TargetGroupArns {
		if p, ok := f.tgPaths[arn]; ok {
			proto := types.ProtocolEnumHttp
			if v, ok := f.tgProto[arn]; ok {
				proto = v
			}
			out.TargetGroups = append(out.TargetGroups, types.TargetGroup{TargetGroupArn: aws.String(arn), HealthCheckPath: aws.String(p), HealthCheckProtocol: proto})
		}
	}
	return out, nil
}

func lbArn(kind, name string) string {
	return "arn:aws:elasticloadbalancing:eu-west-1:123456789012:loadbalancer/" + kind + "/" + name + "/abc"
}

func newLB(kind, name, scheme string, tags map[string]string, listeners ...types.Listener) fakeLB {
	typ := types.LoadBalancerTypeEnumApplication
	if kind == "net" {
		typ = types.LoadBalancerTypeEnumNetwork
	}
	arn := lbArn(kind, name)
	var ts []types.Tag
	for k, v := range tags {
		ts = append(ts, types.Tag{Key: aws.String(k), Value: aws.String(v)})
	}
	for i := range listeners {
		listeners[i].LoadBalancerArn = aws.String(arn)
	}
	return fakeLB{
		lb: types.LoadBalancer{
			LoadBalancerArn: aws.String(arn), LoadBalancerName: aws.String(name), Type: typ,
			Scheme: types.LoadBalancerSchemeEnum(scheme), DNSName: aws.String(name + ".elb.example.amazonaws.com"),
		},
		tags: ts, listeners: listeners,
	}
}

func fwd(tg string) []types.Action {
	return []types.Action{{Type: types.ActionTypeEnumForward, TargetGroupArn: aws.String(tg)}}
}

func lst(name string, proto types.ProtocolEnum, port int32, actions []types.Action) types.Listener {
	return types.Listener{ListenerArn: aws.String("arn:listener/" + name), Protocol: proto, Port: aws.Int32(port), DefaultActions: actions}
}

func cfgFor(t *testing.T, tplJSON string) ScanConfig {
	return ScanConfig{
		LBTypes: []string{"application", "network"}, Schemes: []string{"internet-facing", "internal"},
		Template: mustTpl(t, tplJSON),
	}
}

func TestScanFindsListenersAndPaginates(t *testing.T) {
	api := &fakeELB{pageSize: 1, lbs: []fakeLB{
		newLB("app", "a", "internet-facing", nil, lst("a1", types.ProtocolEnumHttps, 443, fwd("tg1"))),
		newLB("net", "b", "internet-facing", nil, lst("b1", types.ProtocolEnumTcp, 5432, fwd("tg2"))),
		newLB("app", "c", "internal", nil, lst("c1", types.ProtocolEnumHttp, 80, fwd("tg3"))),
	}}
	got, err := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("found %d, want 3", len(got))
	}
	byL := map[string]Found{}
	for _, f := range got {
		byL[f.ListenerARN] = f
	}
	a := byL["arn:listener/a1"]
	if a.AccountID != "123456789012" || a.Region != "eu-west-1" || a.LBType != "application" || a.Protocol != "HTTPS" || a.Port != 443 || a.LBName != "a" {
		t.Fatalf("%+v", a)
	}
	if byL["arn:listener/b1"].LBType != "network" {
		t.Fatal("nlb type")
	}
}

func TestScanFiltersTypeAndScheme(t *testing.T) {
	api := &fakeELB{lbs: []fakeLB{
		newLB("app", "pub", "internet-facing", nil, lst("p", types.ProtocolEnumHttp, 80, fwd("t"))),
		newLB("app", "priv", "internal", nil, lst("q", types.ProtocolEnumHttp, 80, fwd("t"))),
		newLB("net", "nlb", "internet-facing", nil, lst("n", types.ProtocolEnumTcp, 1, fwd("t"))),
	}}
	cfg := cfgFor(t, `{}`)
	cfg.Schemes = []string{"internet-facing"}
	cfg.LBTypes = []string{"application"}
	got, _ := ScanRegion(context.Background(), api, "eu-west-1", cfg)
	if len(got) != 1 || got[0].LBName != "pub" {
		t.Fatalf("%+v", got)
	}
}

func TestScanSkipsRedirectAndFixedResponse(t *testing.T) {
	redirect := []types.Action{{Type: types.ActionTypeEnumRedirect}}
	fixed := []types.Action{{Type: types.ActionTypeEnumFixedResponse}}
	api := &fakeELB{lbs: []fakeLB{newLB("app", "a", "internet-facing", nil,
		lst("r", types.ProtocolEnumHttp, 80, redirect),
		lst("f", types.ProtocolEnumHttp, 8080, fixed),
		lst("ok", types.ProtocolEnumHttps, 443, fwd("tg")),
	)}}
	got, _ := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
	if len(got) != 1 || got[0].ListenerARN != "arn:listener/ok" {
		t.Fatalf("%+v", got)
	}
}

func TestScanSkipsUnsupportedProtocols(t *testing.T) {
	api := &fakeELB{lbs: []fakeLB{
		newLB("net", "n", "internet-facing", nil,
			lst("geneve", types.ProtocolEnumGeneve, 6081, fwd("t")),
			lst("quic", types.ProtocolEnumQuic, 443, fwd("t")),
			lst("udp", types.ProtocolEnumUdp, 53, fwd("t")),
		),
	}}
	got, _ := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
	if len(got) != 1 || got[0].Protocol != "UDP" {
		t.Fatalf("%+v", got)
	}
}

func TestScanTagFiltersAndIgnore(t *testing.T) {
	api := &fakeELB{lbs: []fakeLB{
		newLB("app", "keep", "internet-facing", map[string]string{"env": "prod"}, lst("k", types.ProtocolEnumHttp, 80, fwd("t"))),
		newLB("app", "other", "internet-facing", map[string]string{"env": "dev"}, lst("o", types.ProtocolEnumHttp, 80, fwd("t"))),
		newLB("app", "ignored", "internet-facing", map[string]string{"env": "prod", "pulse:ignore": "true"}, lst("i", types.ProtocolEnumHttp, 80, fwd("t"))),
	}}
	cfg := cfgFor(t, `{}`)
	cfg.Include = []TagFilter{{Key: "env", Values: []string{"prod"}}}
	got, _ := ScanRegion(context.Background(), api, "eu-west-1", cfg)
	if len(got) != 1 || got[0].LBName != "keep" {
		t.Fatalf("%+v", got)
	}
	if got[0].Tags["env"] != "prod" {
		t.Fatalf("tags not carried: %+v", got[0].Tags)
	}
}

func TestScanDescribeTagsBatchesBy20(t *testing.T) {
	var lbs []fakeLB
	for i := 0; i < 45; i++ {
		lbs = append(lbs, newLB("app", fmt.Sprintf("lb%02d", i), "internet-facing", nil, lst(fmt.Sprintf("l%02d", i), types.ProtocolEnumHttp, 80, fwd("t"))))
	}
	api := &fakeELB{lbs: lbs}
	got, err := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
	if err != nil || len(got) != 45 {
		t.Fatalf("%d %v", len(got), err)
	}
	if len(api.tagCalls) != 3 || api.tagCalls[0] != 20 || api.tagCalls[1] != 20 || api.tagCalls[2] != 5 {
		t.Fatalf("tag batches %v", api.tagCalls)
	}
}

func TestScanHealthPathAndHostTag(t *testing.T) {
	api := &fakeELB{
		tgPaths: map[string]string{"tg-ok": "/healthz", "tg-tcp": "/ignored"},
		tgProto: map[string]types.ProtocolEnum{"tg-tcp": types.ProtocolEnumTcp},
		lbs: []fakeLB{
			newLB("app", "a", "internet-facing", map[string]string{"pulse:host": "app.example.com"},
				lst("ok", types.ProtocolEnumHttp, 80, fwd("tg-ok")),
				lst("fw", types.ProtocolEnumHttp, 81, []types.Action{{Type: types.ActionTypeEnumForward, ForwardConfig: &types.ForwardActionConfig{TargetGroups: []types.TargetGroupTuple{{TargetGroupArn: aws.String("tg-ok")}}}}}),
				lst("tcp", types.ProtocolEnumHttp, 82, fwd("tg-tcp")),
			),
		},
	}
	cfg := cfgFor(t, `{}`)
	cfg.AllowHostTag = true
	got, _ := ScanRegion(context.Background(), api, "eu-west-1", cfg)
	by := map[string]Found{}
	for _, f := range got {
		by[f.ListenerARN] = f
	}
	if p := by["arn:listener/ok"].HealthPath; p == nil || *p != "/healthz" {
		t.Fatalf("health path: %v", p)
	}
	if p := by["arn:listener/fw"].HealthPath; p == nil || *p != "/healthz" {
		t.Fatalf("forward config health path: %v", p)
	}
	if by["arn:listener/tcp"].HealthPath != nil {
		t.Fatal("non-HTTP health check must not provide a path")
	}
	if h := by["arn:listener/ok"].Host; h == nil || *h != "app.example.com" {
		t.Fatalf("host: %v", h)
	}
	if api.tgCalls != 1 {
		t.Fatalf("target group lookups should be batched/cached, got %d calls", api.tgCalls)
	}
}

func TestScanHealthPathDisabledSkipsLookup(t *testing.T) {
	api := &fakeELB{tgPaths: map[string]string{"tg": "/h"}, lbs: []fakeLB{newLB("app", "a", "internet-facing", nil, lst("l", types.ProtocolEnumHttp, 80, fwd("tg")))}}
	got, _ := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{"use_target_group_health_path":false}`))
	if api.tgCalls != 0 || got[0].HealthPath != nil {
		t.Fatalf("calls=%d path=%v", api.tgCalls, got[0].HealthPath)
	}
}

func TestScanTargetGroupFailureIsNonFatal(t *testing.T) {
	api := &fakeELB{failTG: errors.New("boom"), lbs: []fakeLB{newLB("app", "a", "internet-facing", nil, lst("l", types.ProtocolEnumHttp, 80, fwd("tg")))}}
	got, err := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
	if err != nil || len(got) != 1 || got[0].HealthPath != nil {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestScanFailuresReturnSafeError(t *testing.T) {
	secret := "AKIAFAKE/secret-token"
	for name, api := range map[string]*fakeELB{
		"describe": {failDescribe: &fakeAPIError{code: "AccessDenied", msg: secret}},
		"tags":     {failTags: errors.New(secret), lbs: []fakeLB{newLB("app", "a", "internet-facing", nil)}},
	} {
		_, err := ScanRegion(context.Background(), api, "eu-west-1", cfgFor(t, `{}`))
		if err == nil {
			t.Fatalf("%s: expected error", name)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "AKIA") {
			t.Fatalf("%s: error leaks: %v", name, err)
		}
	}
}

func TestScanStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	api := &fakeELB{lbs: []fakeLB{newLB("app", "a", "internet-facing", nil, lst("l", types.ProtocolEnumHttp, 80, fwd("t")))}}
	if _, err := ScanRegion(ctx, api, "eu-west-1", cfgFor(t, `{}`)); err == nil {
		t.Fatal("expected context error")
	}
}
