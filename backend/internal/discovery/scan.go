package discovery

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
)

const (
	describeTagsBatch      = 20
	describeTargetGroupsAt = 20
	maxLBPages             = 200
	maxListenerPages       = 20
)

// ELBAPI is the subset of the elasticloadbalancingv2 client used by the
// scanner; tests supply a fake.
type ELBAPI interface {
	DescribeLoadBalancers(ctx context.Context, in *elbv2.DescribeLoadBalancersInput, opts ...func(*elbv2.Options)) (*elbv2.DescribeLoadBalancersOutput, error)
	DescribeListeners(ctx context.Context, in *elbv2.DescribeListenersInput, opts ...func(*elbv2.Options)) (*elbv2.DescribeListenersOutput, error)
	DescribeTags(ctx context.Context, in *elbv2.DescribeTagsInput, opts ...func(*elbv2.Options)) (*elbv2.DescribeTagsOutput, error)
	DescribeTargetGroups(ctx context.Context, in *elbv2.DescribeTargetGroupsInput, opts ...func(*elbv2.Options)) (*elbv2.DescribeTargetGroupsOutput, error)
}

// ScanConfig is the part of a source that drives one region scan.
type ScanConfig struct {
	LBTypes  []string
	Schemes  []string
	Include  []TagFilter
	Exclude  []TagFilter
	Template Template
	// AllowHostTag honours the pulse:host load balancer tag.
	AllowHostTag bool
}

var (
	errScanCanceled     = errors.New("scan canceled")
	errTooManyLBs       = errors.New("too many load balancers")
	errTooManyListeners = errors.New("too many listeners")
)

// scanError reduces an AWS failure to fixed text.
func scanError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errScanCanceled
	}
	return errors.New(SafeAWSError(err))
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func accountFromARN(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) > 4 {
		return parts[4]
	}
	return ""
}

// listenerProtocolOK reports whether discovery can monitor this protocol on
// the given load balancer type.
func listenerProtocolOK(lbType, proto string) bool {
	switch lbType {
	case "application":
		return proto == "HTTP" || proto == "HTTPS"
	case "network":
		return proto == "TCP" || proto == "TLS" || proto == "UDP" || proto == "TCP_UDP"
	}
	return false
}

// forwardTargetGroup returns the target group a default action set forwards
// to, or "" when it never forwards (redirect / fixed-response).
func forwardTargetGroup(actions []types.Action) (tg string, skip bool) {
	for _, a := range actions {
		switch a.Type {
		case types.ActionTypeEnumRedirect, types.ActionTypeEnumFixedResponse:
			return "", true
		case types.ActionTypeEnumForward:
			if a.TargetGroupArn != nil {
				return *a.TargetGroupArn, false
			}
			if a.ForwardConfig != nil && len(a.ForwardConfig.TargetGroups) > 0 {
				return aws.ToString(a.ForwardConfig.TargetGroups[0].TargetGroupArn), false
			}
		}
	}
	return "", false
}

// ScanRegion lists the in-scope listeners of one region. Errors carry fixed
// text only (never raw AWS messages).
func ScanRegion(ctx context.Context, api ELBAPI, region string, cfg ScanConfig) ([]Found, error) {
	var lbs []types.LoadBalancer
	var marker *string
	for page := 0; page < maxLBPages; page++ {
		if ctx.Err() != nil {
			return nil, errScanCanceled
		}
		out, err := api.DescribeLoadBalancers(ctx, &elbv2.DescribeLoadBalancersInput{Marker: marker})
		if err != nil {
			return nil, scanError(ctx, err)
		}
		for _, lb := range out.LoadBalancers {
			t := string(lb.Type)
			if !contains(cfg.LBTypes, t) || !contains(cfg.Schemes, string(lb.Scheme)) {
				continue
			}
			lbs = append(lbs, lb)
		}
		if out.NextMarker == nil || *out.NextMarker == "" {
			break
		}
		if page == maxLBPages-1 {
			// The cap is hit with more pages pending: the listing is incomplete,
			// so the region must fail rather than report a partial success.
			return nil, errTooManyLBs
		}
		marker = out.NextMarker
	}

	tagsByARN := map[string]map[string]string{}
	for i := 0; i < len(lbs); i += describeTagsBatch {
		end := i + describeTagsBatch
		if end > len(lbs) {
			end = len(lbs)
		}
		arns := make([]string, 0, end-i)
		for _, lb := range lbs[i:end] {
			arns = append(arns, aws.ToString(lb.LoadBalancerArn))
		}
		out, err := api.DescribeTags(ctx, &elbv2.DescribeTagsInput{ResourceArns: arns})
		if err != nil {
			return nil, scanError(ctx, err)
		}
		for _, td := range out.TagDescriptions {
			m := map[string]string{}
			for _, tg := range td.Tags {
				m[aws.ToString(tg.Key)] = aws.ToString(tg.Value)
			}
			tagsByARN[aws.ToString(td.ResourceArn)] = m
		}
	}

	var found []Found
	listenerTG := map[string]string{} // listener ARN -> target group ARN
	for _, lb := range lbs {
		if ctx.Err() != nil {
			return nil, errScanCanceled
		}
		arn := aws.ToString(lb.LoadBalancerArn)
		tags := tagsByARN[arn]
		if !MatchTags(tags, cfg.Include, cfg.Exclude) {
			continue
		}
		var host *string
		if h, ok := tags[HostTagKey]; ok && cfg.AllowHostTag && validHostname(h) {
			host = aws.String(h)
		}
		lbType := string(lb.Type)
		var lmarker *string
		for page := 0; page < maxListenerPages; page++ {
			out, err := api.DescribeListeners(ctx, &elbv2.DescribeListenersInput{LoadBalancerArn: lb.LoadBalancerArn, Marker: lmarker})
			if err != nil {
				return nil, scanError(ctx, err)
			}
			for _, l := range out.Listeners {
				proto := string(l.Protocol)
				tg, skip := forwardTargetGroup(l.DefaultActions)
				if skip || !listenerProtocolOK(lbType, proto) || l.Port == nil {
					continue
				}
				f := Found{
					AccountID: accountFromARN(arn), Region: region, LBARN: arn, LBName: aws.ToString(lb.LoadBalancerName),
					LBType: lbType, Scheme: string(lb.Scheme), DNSName: aws.ToString(lb.DNSName),
					ListenerARN: aws.ToString(l.ListenerArn), Protocol: proto, Port: *l.Port, Host: host, Tags: tags,
				}
				if lbType == "application" && tg != "" {
					listenerTG[f.ListenerARN] = tg
				}
				found = append(found, f)
			}
			if out.NextMarker == nil || *out.NextMarker == "" {
				break
			}
			if page == maxListenerPages-1 {
				return nil, errTooManyListeners
			}
			lmarker = out.NextMarker
		}
	}

	if cfg.Template.UseTargetGroupHealthPath && len(listenerTG) > 0 {
		paths := lookupHealthPaths(ctx, api, listenerTG)
		for i := range found {
			if tg, ok := listenerTG[found[i].ListenerARN]; ok {
				if p, ok := paths[tg]; ok {
					found[i].HealthPath = aws.String(p)
				}
			}
		}
	}
	return found, nil
}

// lookupHealthPaths returns HTTP(S) health check paths by target group ARN.
// It is best effort: a failure only means the template path is used.
func lookupHealthPaths(ctx context.Context, api ELBAPI, listenerTG map[string]string) map[string]string {
	seen := map[string]bool{}
	var arns []string
	for _, tg := range listenerTG {
		if !seen[tg] {
			seen[tg] = true
			arns = append(arns, tg)
		}
	}
	paths := map[string]string{}
	for i := 0; i < len(arns); i += describeTargetGroupsAt {
		end := i + describeTargetGroupsAt
		if end > len(arns) {
			end = len(arns)
		}
		out, err := api.DescribeTargetGroups(ctx, &elbv2.DescribeTargetGroupsInput{TargetGroupArns: arns[i:end]})
		if err != nil {
			continue
		}
		for _, tg := range out.TargetGroups {
			if tg.HealthCheckPath == nil || (tg.HealthCheckProtocol != types.ProtocolEnumHttp && tg.HealthCheckProtocol != types.ProtocolEnumHttps) {
				continue
			}
			paths[aws.ToString(tg.TargetGroupArn)] = *tg.HealthCheckPath
		}
	}
	return paths
}
