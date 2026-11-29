package discovery

import (
	"context"
	"errors"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

const (
	roleSessionName = "pulse-discovery"
	roleDuration    = 15 * time.Minute
)

// ConfigBuilder builds SDK configs for a discovery source: the stored static
// key directly, or that key used to assume a role. The ambient credential
// chain is never consulted.
type ConfigBuilder struct {
	Resolver *awscreds.Resolver
	// NewSTS creates the STS client used for AssumeRole (tests replace it).
	NewSTS func(aws.Config) stscreds.AssumeRoleAPIClient
}

// Build returns a config for region. roleARN empty means direct access.
func (b ConfigBuilder) Build(ctx context.Context, credentialID uuid.UUID, region, roleARN, externalID string) (aws.Config, error) {
	if b.Resolver == nil {
		return aws.Config{}, awscreds.ErrLoad
	}
	id := credentialID
	cfg, err := b.Resolver.WithRegion(region).Config(ctx, &id)
	if err != nil {
		return aws.Config{}, err
	}
	if roleARN == "" {
		return cfg, nil
	}
	newSTS := b.NewSTS
	if newSTS == nil {
		newSTS = func(c aws.Config) stscreds.AssumeRoleAPIClient { return sts.NewFromConfig(c) }
	}
	client := newSTS(cfg)
	if client == nil {
		return aws.Config{}, errors.New("discovery: sts client unavailable")
	}
	provider := stscreds.NewAssumeRoleProvider(client, roleARN, func(o *stscreds.AssumeRoleOptions) {
		o.RoleSessionName = roleSessionName
		o.Duration = roleDuration
		if externalID != "" {
			o.ExternalID = aws.String(externalID)
		}
	})
	cfg.Credentials = aws.NewCredentialsCache(provider)
	return cfg, nil
}

// CredentialGetter loads a stored AWS key row (*db.Queries).
type CredentialGetter interface {
	GetAWSCredential(ctx context.Context, id uuid.UUID) (db.AwsCredential, error)
}

// NewResolver builds a resolver over the stored AWS key store. Ambient
// credentials are never allowed for discovery.
func NewResolver(g CredentialGetter, decrypt func([]byte) ([]byte, error)) *awscreds.Resolver {
	return awscreds.New(awscreds.Options{
		Region: "us-east-1", // replaced per scan region by ConfigBuilder
		Loader: func(ctx context.Context, id uuid.UUID) (awscreds.Record, error) {
			row, err := g.GetAWSCredential(ctx, id)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return awscreds.Record{}, awscreds.ErrNotFound
				}
				return awscreds.Record{}, err
			}
			return awscreds.Record{AccessKeyIDEnc: row.AccessKeyIDEnc, SecretAccessKeyEnc: row.SecretAccessKeyEnc}, nil
		},
		Decrypter: decrypt,
	})
}
