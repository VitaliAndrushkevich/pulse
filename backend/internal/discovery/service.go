package discovery

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/google/uuid"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

const (
	// DefaultScanTimeout bounds one scan of one source.
	DefaultScanTimeout = 5 * time.Minute
	// PreviewMaxResources caps the listeners returned by a preview.
	PreviewMaxResources = 1000
	leaseSlack          = time.Minute
	finishTimeout       = 10 * time.Second
)

var (
	// ErrNotFound means the discovery source does not exist.
	ErrNotFound = errors.New("discovery: source not found")
	// ErrInProgress means a scan of the source is already running.
	ErrInProgress = errors.New("discovery: scan in progress")
	// ErrBusy means every scan worker is occupied; try again later.
	ErrBusy = errors.New("discovery: all scan workers are busy")
	// ErrNotRunning means the background runner is not accepting scans.
	ErrNotRunning = errors.New("discovery: runner not running")
)

// ScanStore is the persistence surface of scanning and the runner.
// *db.Queries implements it.
type ScanStore interface {
	Store
	ClaimDueDiscoverySources(ctx context.Context, arg db.ClaimDueDiscoverySourcesParams) ([]db.DiscoverySource, error)
	ClaimDiscoverySource(ctx context.Context, arg db.ClaimDiscoverySourceParams) (db.DiscoverySource, error)
	GetDiscoverySource(ctx context.Context, id uuid.UUID) (db.DiscoverySource, error)
	FinishDiscoveryScan(ctx context.Context, arg db.FinishDiscoveryScanParams) error
	ReleaseDiscoveryScanLease(ctx context.Context, id uuid.UUID) error
	CountDiscoveredResourcesByState(ctx context.Context) ([]db.CountDiscoveredResourcesByStateRow, error)
}

// Identity is the result of sts:GetCallerIdentity.
type Identity struct {
	AccountID string
	ARN       string
}

// Service scans sources and reconciles the results.
type Service struct {
	Store       ScanStore
	Creator     MonitorCreator
	Builder     ConfigBuilder
	Decrypt     func([]byte) ([]byte, error)
	NewELB      func(aws.Config) ELBAPI
	Identity    func(context.Context, aws.Config) (Identity, error)
	ScanTimeout time.Duration
	Metrics     *Metrics
}

func (s *Service) timeout() time.Duration {
	if s.ScanTimeout > 0 {
		return s.ScanTimeout
	}
	return DefaultScanTimeout
}

func (s *Service) elb(cfg aws.Config) ELBAPI {
	if s.NewELB != nil {
		return s.NewELB(cfg)
	}
	return elbv2.NewFromConfig(cfg)
}

// safeCredentialError maps credential/config failures to fixed text.
func safeCredentialError(err error) string {
	switch {
	case errors.Is(err, awscreds.ErrNotFound):
		return "credential not found"
	case errors.Is(err, awscreds.ErrDecrypt):
		return "credential cannot be decrypted"
	case errors.Is(err, awscreds.ErrLoad):
		return "credential cannot be loaded"
	}
	return SafeAWSError(err)
}

// scanRegions scans every configured region sequentially. A failing region
// is recorded and the others still run.
func (s *Service) scanRegions(ctx context.Context, src Source) []RegionResult {
	results := make([]RegionResult, 0, len(src.Regions))
	for _, region := range src.Regions {
		rr := RegionResult{Region: region}
		cfg, err := s.Builder.Build(ctx, src.CredentialID, region, src.RoleARN, src.ExternalID)
		if err != nil {
			rr.Err = safeCredentialError(err)
			results = append(results, rr)
			continue
		}
		found, err := ScanRegion(ctx, s.elb(cfg), region, src.ScanConfig())
		if err != nil {
			rr.Err = err.Error()
		} else {
			rr.Found = found
		}
		results = append(results, rr)
	}
	return results
}

// ScanSource scans one already-claimed source and always releases its lease.
func (s *Service) ScanSource(ctx context.Context, row db.DiscoverySource) {
	status, errText := "error", "scan failed"
	defer func() {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
		defer cancel()
		var errPtr *string
		if errText != "" {
			errPtr = &errText
		}
		if err := s.Store.FinishDiscoveryScan(fctx, db.FinishDiscoveryScanParams{ID: row.ID, LastScanStatus: &status, LastScanError: errPtr}); err != nil {
			slog.Error("discovery: cannot record scan result", "source", row.ID)
		}
		s.Metrics.observeScan(status)
		s.Metrics.refresh(fctx, s.Store)
	}()

	src, err := SourceFromRow(row, s.Decrypt)
	if err != nil {
		errText = "source configuration is invalid or cannot be decrypted"
		return
	}
	sctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	results := s.scanRegions(sctx, src)
	sum, err := Reconcile(sctx, s.Store, s.Creator, src, results, time.Now())
	s.Metrics.observePruned(sum.Pruned)
	if err != nil {
		if sctx.Err() != nil {
			errText = "scan timed out or was canceled"
		} else {
			errText = "scan results could not be saved"
			slog.Error("discovery: reconcile failed", "source", row.ID)
		}
		return
	}
	status, errText = ScanStatus(results, sum)
}

// PreviewMonitor is the monitor a listener would become.
type PreviewMonitor struct {
	Name            string `json:"name"`
	Type            string `json:"type"`
	Target          string `json:"target"`
	IntervalSeconds int32  `json:"interval_seconds"`
	TimeoutSeconds  int32  `json:"timeout_seconds"`
}

// PreviewResource is one scanned listener.
type PreviewResource struct {
	AccountID   string            `json:"account_id"`
	Region      string            `json:"region"`
	LBARN       string            `json:"lb_arn"`
	LBName      string            `json:"lb_name"`
	LBType      string            `json:"lb_type"`
	Scheme      string            `json:"scheme"`
	DNSName     string            `json:"dns_name"`
	ListenerARN string            `json:"listener_arn"`
	Protocol    string            `json:"protocol"`
	Port        int32             `json:"port"`
	Host        *string           `json:"host"`
	HealthPath  *string           `json:"health_path"`
	Tags        map[string]string `json:"tags"`
	Monitor     *PreviewMonitor   `json:"monitor"`
}

// RegionError reports a failed region scan.
type RegionError struct {
	Region string `json:"region"`
	Error  string `json:"error"`
}

// PreviewResult is the outcome of a dry-run scan.
type PreviewResult struct {
	Resources    []PreviewResource `json:"resources"`
	RegionErrors []RegionError     `json:"region_errors"`
	Truncated    bool              `json:"truncated"`
}

// Preview scans a draft configuration without persisting anything.
func (s *Service) Preview(ctx context.Context, src Source) (PreviewResult, error) {
	res := PreviewResult{Resources: []PreviewResource{}, RegionErrors: []RegionError{}}
	for _, rr := range s.scanRegions(ctx, src) {
		if rr.Err != "" {
			res.RegionErrors = append(res.RegionErrors, RegionError{Region: rr.Region, Error: rr.Err})
			continue
		}
		for _, f := range rr.Found {
			if len(res.Resources) >= PreviewMaxResources {
				res.Truncated = true
				break
			}
			pr := PreviewResource{
				AccountID: f.AccountID, Region: f.Region, LBARN: f.LBARN, LBName: f.LBName, LBType: f.LBType, Scheme: f.Scheme,
				DNSName: f.DNSName, ListenerARN: f.ListenerARN, Protocol: f.Protocol, Port: f.Port, Host: f.Host,
				HealthPath: f.HealthPath, Tags: f.Tags,
			}
			if pr.Tags == nil {
				pr.Tags = map[string]string{}
			}
			if m, err := MapMonitor(f, src.Template, src.ID.String()); err == nil {
				pr.Monitor = &PreviewMonitor{Name: m.Name, Type: m.Type, Target: m.Target, IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds}
			}
			res.Resources = append(res.Resources, pr)
		}
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, nil
}

// CallerIdentity checks the source's credential (and role) with
// sts:GetCallerIdentity using the first configured region.
func (s *Service) CallerIdentity(ctx context.Context, src Source) (Identity, error) {
	if len(src.Regions) == 0 {
		return Identity{}, errors.New("source has no regions")
	}
	cfg, err := s.Builder.Build(ctx, src.CredentialID, src.Regions[0], src.RoleARN, src.ExternalID)
	if err != nil {
		return Identity{}, err
	}
	if s.Identity != nil {
		return s.Identity(ctx, cfg)
	}
	out, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return Identity{}, err
	}
	return Identity{AccountID: aws.ToString(out.Account), ARN: aws.ToString(out.Arn)}, nil
}
