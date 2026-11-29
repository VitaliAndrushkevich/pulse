// Package awscreds resolves stored AWS credentials into SDK configurations.
//
// Secrets are decrypted per call and never cached. Errors are fixed sentinels
// that never embed key material or underlying error text.
package awscreds

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/google/uuid"
)

var (
	// ErrNoCredentials means no credential was selected and ambient credentials are disabled.
	ErrNoCredentials = errors.New("awscreds: no credentials configured")
	// ErrRegionRequired means no explicit region was supplied.
	ErrRegionRequired = errors.New("awscreds: region is required")
	// ErrNotFound means the referenced credential does not exist.
	ErrNotFound = errors.New("awscreds: credential not found")
	// ErrDecrypt means stored ciphertext could not be decrypted.
	ErrDecrypt = errors.New("awscreds: cannot decrypt credential")
	// ErrLoad means the credential could not be loaded.
	ErrLoad = errors.New("awscreds: cannot load credential")
)

// Record is the encrypted form of a stored credential.
type Record struct {
	AccessKeyIDEnc     []byte
	SecretAccessKeyEnc []byte
}

// Loader fetches an encrypted credential by id. It must return ErrNotFound for a missing row.
type Loader func(ctx context.Context, id uuid.UUID) (Record, error)

// Decrypter decrypts one ciphertext produced by internal/crypto.Encrypt.
type Decrypter func(ciphertext []byte) ([]byte, error)

// AmbientLoader loads the SDK default credential chain.
type AmbientLoader func(ctx context.Context, region string) (aws.Config, error)

// Options configures a Resolver.
type Options struct {
	Loader       Loader
	Decrypter    Decrypter
	Region       string
	AllowAmbient bool // PULSE_AWS_ALLOW_AMBIENT_CREDENTIALS
	Ambient      AmbientLoader
}

// Resolver builds aws.Config values. It holds no credential state.
type Resolver struct {
	loader       Loader
	decrypt      Decrypter
	region       string
	allowAmbient bool
	ambient      AmbientLoader
}

// New creates a Resolver.
func New(o Options) *Resolver {
	amb := o.Ambient
	if amb == nil {
		amb = defaultAmbient
	}
	return &Resolver{loader: o.Loader, decrypt: o.Decrypter, region: o.Region, allowAmbient: o.AllowAmbient, ambient: amb}
}

// WithRegion returns a copy of the resolver bound to another region.
func (r *Resolver) WithRegion(region string) *Resolver {
	c := *r
	c.region = region
	return &c
}

func defaultAmbient(ctx context.Context, region string) (aws.Config, error) {
	return awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
}

// Config returns an SDK config. A non-nil id selects a stored static credential;
// nil uses the default chain only when ambient credentials are explicitly allowed.
func (r *Resolver) Config(ctx context.Context, id *uuid.UUID) (aws.Config, error) {
	if r.region == "" {
		return aws.Config{}, ErrRegionRequired
	}
	if id == nil {
		if !r.allowAmbient {
			return aws.Config{}, ErrNoCredentials
		}
		cfg, err := r.ambient(ctx, r.region)
		if err != nil {
			return aws.Config{}, ErrNoCredentials
		}
		cfg.ClientLogMode = 0
		return cfg, nil
	}
	if r.loader == nil || r.decrypt == nil {
		return aws.Config{}, ErrLoad
	}
	rec, err := r.loader(ctx, *id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return aws.Config{}, ErrNotFound
		}
		return aws.Config{}, ErrLoad
	}
	keyID, err := r.decrypt(rec.AccessKeyIDEnc)
	if err != nil {
		return aws.Config{}, ErrDecrypt
	}
	secret, err := r.decrypt(rec.SecretAccessKeyEnc)
	if err != nil {
		wipe(keyID)
		return aws.Config{}, ErrDecrypt
	}
	// Strings are copies; the plaintext byte slices can be wiped immediately.
	provider := credentials.NewStaticCredentialsProvider(string(keyID), string(secret), "")
	wipe(keyID)
	wipe(secret)
	return aws.Config{Region: r.region, Credentials: provider, ClientLogMode: 0}, nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// AWSConfig returns the stored credential's SDK config bound to region. It
// does not change the resolver, so it is safe for concurrent use.
func (r *Resolver) AWSConfig(ctx context.Context, id uuid.UUID, region string) (aws.Config, error) {
	return r.WithRegion(region).Config(ctx, &id)
}
