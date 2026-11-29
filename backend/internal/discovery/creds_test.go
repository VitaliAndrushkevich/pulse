package discovery

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds"
	"github.com/VitaliAndrushkevich/pulse/internal/awscreds/awsfake"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

type fakeSTS struct {
	got   *sts.AssumeRoleInput
	calls int
}

func (f *fakeSTS) AssumeRole(_ context.Context, in *sts.AssumeRoleInput, _ ...func(*sts.Options)) (*sts.AssumeRoleOutput, error) {
	f.calls++
	f.got = in
	return &sts.AssumeRoleOutput{Credentials: &ststypes.Credentials{
		AccessKeyId: aws.String(awsfake.KeyID("ASIA", "ROLE")), SecretAccessKey: aws.String(awsfake.Secret("role")),
		SessionToken: aws.String("fake-session"), Expiration: aws.Time(time.Now().Add(time.Hour)),
	}}, nil
}

func testResolver(keyID, secret string) *awscreds.Resolver {
	return awscreds.New(awscreds.Options{
		Region: "us-east-1",
		Loader: func(context.Context, uuid.UUID) (awscreds.Record, error) {
			return awscreds.Record{AccessKeyIDEnc: []byte(keyID), SecretAccessKeyEnc: []byte(secret)}, nil
		},
		Decrypter: func(b []byte) ([]byte, error) { return b, nil },
	})
}

func TestBuildDirectUsesStoredKeyOnly(t *testing.T) {
	kid := awsfake.KeyID("AKIA", "WXYZ")
	b := ConfigBuilder{Resolver: testResolver(kid, awsfake.Secret("a"))}
	cfg, err := b.Build(context.Background(), uuid.New(), "eu-west-1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Region != "eu-west-1" {
		t.Fatalf("region %s", cfg.Region)
	}
	c, err := cfg.Credentials.Retrieve(context.Background())
	if err != nil || c.AccessKeyID != kid {
		t.Fatalf("%v %v", c, err)
	}
}

func TestBuildAssumeRoleSetsParametersAndCaches(t *testing.T) {
	f := &fakeSTS{}
	var stsCfgRegion string
	b := ConfigBuilder{
		Resolver: testResolver(awsfake.KeyID("AKIA", "WXYZ"), awsfake.Secret("a")),
		NewSTS: func(c aws.Config) stscreds.AssumeRoleAPIClient {
			stsCfgRegion = c.Region
			return f
		},
	}
	role := "arn:aws:iam::123456789012:role/PulseDiscovery"
	cfg, err := b.Build(context.Background(), uuid.New(), "eu-west-1", role, "ext-1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Credentials.(*aws.CredentialsCache); !ok {
		t.Fatalf("credentials must be wrapped in a cache, got %T", cfg.Credentials)
	}
	for i := 0; i < 2; i++ {
		creds, err := cfg.Credentials.Retrieve(context.Background())
		if err != nil || creds.AccessKeyID != awsfake.KeyID("ASIA", "ROLE") {
			t.Fatalf("%v %v", creds, err)
		}
	}
	if f.calls != 1 {
		t.Fatalf("AssumeRole called %d times, want 1 (cached)", f.calls)
	}
	if aws.ToString(f.got.RoleArn) != role || aws.ToString(f.got.ExternalId) != "ext-1234" ||
		aws.ToString(f.got.RoleSessionName) != "pulse-discovery" || aws.ToInt32(f.got.DurationSeconds) != 900 {
		t.Fatalf("%+v", f.got)
	}
	if stsCfgRegion != "eu-west-1" {
		t.Fatalf("sts region %s", stsCfgRegion)
	}
}

func TestBuildAssumeRoleWithoutExternalID(t *testing.T) {
	f := &fakeSTS{}
	b := ConfigBuilder{Resolver: testResolver(awsfake.KeyID("AKIA", "WXYZ"), awsfake.Secret("a")), NewSTS: func(aws.Config) stscreds.AssumeRoleAPIClient { return f }}
	cfg, _ := b.Build(context.Background(), uuid.New(), "eu-west-1", "arn:aws:iam::123456789012:role/r", "")
	if _, err := cfg.Credentials.Retrieve(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.got.ExternalId != nil {
		t.Fatalf("external id must be unset, got %q", *f.got.ExternalId)
	}
}

func TestBuildNeverFallsBackToAmbient(t *testing.T) {
	ambientCalled := false
	r := awscreds.New(awscreds.Options{
		Region:       "us-east-1",
		AllowAmbient: true,
		Ambient: func(context.Context, string) (aws.Config, error) {
			ambientCalled = true
			return aws.Config{}, nil
		},
		Loader: func(context.Context, uuid.UUID) (awscreds.Record, error) {
			return awscreds.Record{}, awscreds.ErrNotFound
		},
		Decrypter: func(b []byte) ([]byte, error) { return b, nil },
	})
	_, err := ConfigBuilder{Resolver: r}.Build(context.Background(), uuid.New(), "eu-west-1", "", "")
	if !errors.Is(err, awscreds.ErrNotFound) || ambientCalled {
		t.Fatalf("err=%v ambient=%v", err, ambientCalled)
	}
}

func TestBuildRequiresResolver(t *testing.T) {
	if _, err := (ConfigBuilder{}).Build(context.Background(), uuid.New(), "eu-west-1", "", ""); err == nil {
		t.Fatal("expected error")
	}
}

type fakeGetter struct {
	row db.AwsCredential
	err error
}

func (f fakeGetter) GetAWSCredential(context.Context, uuid.UUID) (db.AwsCredential, error) {
	return f.row, f.err
}

func TestNewResolverMapsMissingAndNeverUsesAmbient(t *testing.T) {
	kid := awsfake.KeyID("AKIA", "WXYZ")
	r := NewResolver(fakeGetter{row: db.AwsCredential{AccessKeyIDEnc: []byte(kid), SecretAccessKeyEnc: []byte(awsfake.Secret("q"))}}, func(b []byte) ([]byte, error) { return b, nil })
	cfg, err := ConfigBuilder{Resolver: r}.Build(context.Background(), uuid.New(), "eu-west-1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := cfg.Credentials.Retrieve(context.Background()); c.AccessKeyID != kid {
		t.Fatal("wrong key")
	}
	missing := NewResolver(fakeGetter{err: pgx.ErrNoRows}, func(b []byte) ([]byte, error) { return b, nil })
	if _, err := (ConfigBuilder{Resolver: missing}).Build(context.Background(), uuid.New(), "eu-west-1", "", ""); !errors.Is(err, awscreds.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if _, err := r.Config(context.Background(), nil); !errors.Is(err, awscreds.ErrNoCredentials) {
		t.Fatalf("ambient must be refused: %v", err)
	}
}
