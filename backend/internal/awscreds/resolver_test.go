package awscreds

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/google/uuid"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds/awsfake"
)

var (
	testKeyID  = awsfake.KeyID("AKIA", "MNOP")
	testSecret = awsfake.Secret("Test")
)

func fixedDecrypter(ct []byte) ([]byte, error) {
	switch string(ct) {
	case "enc-id":
		return []byte(testKeyID), nil
	case "enc-secret":
		return []byte(testSecret), nil
	}
	return nil, errors.New("boom: " + testSecret)
}

func okLoader(_ context.Context, _ uuid.UUID) (Record, error) {
	return Record{AccessKeyIDEnc: []byte("enc-id"), SecretAccessKeyEnc: []byte("enc-secret")}, nil
}

func TestConfigStaticCredentials(t *testing.T) {
	r := New(Options{Loader: okLoader, Decrypter: fixedDecrypter, Region: "eu-west-1"})
	id := uuid.New()
	cfg, err := r.Config(context.Background(), &id)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Region != "eu-west-1" {
		t.Fatalf("region %q", cfg.Region)
	}
	if cfg.ClientLogMode != 0 {
		t.Fatal("client log mode must be zero")
	}
	creds, err := cfg.Credentials.Retrieve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if creds.AccessKeyID != testKeyID || creds.SecretAccessKey != testSecret || creds.SessionToken != "" {
		t.Fatal("unexpected credentials")
	}
}

func TestConfigRequiresRegion(t *testing.T) {
	r := New(Options{Loader: okLoader, Decrypter: fixedDecrypter})
	id := uuid.New()
	if _, err := r.Config(context.Background(), &id); !errors.Is(err, ErrRegionRequired) {
		t.Fatalf("got %v", err)
	}
}

func TestConfigNotFoundAndDecryptErrorsDoNotLeak(t *testing.T) {
	id := uuid.New()
	r := New(Options{Loader: func(context.Context, uuid.UUID) (Record, error) { return Record{}, ErrNotFound }, Decrypter: fixedDecrypter, Region: "us-east-1"})
	if _, err := r.Config(context.Background(), &id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	r = New(Options{Loader: func(context.Context, uuid.UUID) (Record, error) {
		return Record{AccessKeyIDEnc: []byte("bad"), SecretAccessKeyEnc: []byte("bad")}, nil
	}, Decrypter: fixedDecrypter, Region: "us-east-1"})
	_, err := r.Config(context.Background(), &id)
	if !errors.Is(err, ErrDecrypt) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), testSecret) {
		t.Fatal("error leaks secret")
	}
	r = New(Options{Loader: func(context.Context, uuid.UUID) (Record, error) { return Record{}, errors.New("db down " + testSecret) }, Decrypter: fixedDecrypter, Region: "us-east-1"})
	if _, err = r.Config(context.Background(), &id); err == nil || strings.Contains(err.Error(), testSecret) {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestNilIDAmbientDisabledByDefault(t *testing.T) {
	called := false
	r := New(Options{Loader: okLoader, Decrypter: fixedDecrypter, Region: "us-east-1",
		Ambient: func(context.Context, string) (aws.Config, error) { called = true; return aws.Config{}, nil }})
	if _, err := r.Config(context.Background(), nil); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("got %v", err)
	}
	if called {
		t.Fatal("ambient chain must not be consulted when disabled")
	}
}

func TestNilIDAmbientEnabled(t *testing.T) {
	var gotRegion string
	r := New(Options{AllowAmbient: true, Region: "us-east-1",
		Ambient: func(_ context.Context, region string) (aws.Config, error) {
			gotRegion = region
			return aws.Config{Region: region}, nil
		}})
	cfg, err := r.Config(context.Background(), nil)
	if err != nil || cfg.Region != "us-east-1" || gotRegion != "us-east-1" {
		t.Fatalf("cfg=%v err=%v", cfg.Region, err)
	}
	r = New(Options{AllowAmbient: true})
	if _, err := r.Config(context.Background(), nil); !errors.Is(err, ErrRegionRequired) {
		t.Fatalf("got %v", err)
	}
}

func TestWithRegionDoesNotMutateOriginal(t *testing.T) {
	r := New(Options{Loader: okLoader, Decrypter: fixedDecrypter, Region: "us-east-1"})
	r2 := r.WithRegion("eu-central-1")
	id := uuid.New()
	a, _ := r.Config(context.Background(), &id)
	b, _ := r2.Config(context.Background(), &id)
	if a.Region != "us-east-1" || b.Region != "eu-central-1" {
		t.Fatal("region leaked between resolvers")
	}
}

func TestAWSConfigUsesRequestedRegionAndLeavesResolverUnchanged(t *testing.T) {
	r := New(Options{Loader: okLoader, Decrypter: fixedDecrypter, Region: "us-east-1"})
	id := uuid.New()
	cfg, err := r.AWSConfig(context.Background(), id, "eu-west-1")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Region != "eu-west-1" {
		t.Fatalf("region %q", cfg.Region)
	}
	if again, _ := r.Config(context.Background(), &id); again.Region != "us-east-1" {
		t.Fatal("resolver region mutated")
	}
	if _, err := r.AWSConfig(context.Background(), id, ""); !errors.Is(err, ErrRegionRequired) {
		t.Fatalf("empty region: %v", err)
	}
}
