// Command rotate re-encrypts all secret values from an old key to a new key
// within a single database transaction. If any step fails, the entire operation
// rolls back and no data is modified.
//
// Usage:
//
//	PULSE_SECRET_KEY=<old-key-base64> PULSE_SECRET_KEY_NEW=<new-key-base64> \
//	  DATABASE_URL=<postgres-url> go run ./cmd/rotate
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/VitaliAndrushkevich/pulse/internal/crypto"
	"github.com/VitaliAndrushkevich/pulse/internal/discovery"
	"github.com/VitaliAndrushkevich/pulse/internal/notification"
	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/jackc/pgx/v5"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Load old key from PULSE_SECRET_KEY.
	oldKey, err := crypto.LoadKey("PULSE_SECRET_KEY")
	if err != nil {
		log.Fatalf("failed to load old key: %v", err)
	}

	// Load new key from PULSE_SECRET_KEY_NEW.
	newKey, err := crypto.LoadKey("PULSE_SECRET_KEY_NEW")
	if err != nil {
		log.Fatalf("failed to load new key: %v", err)
	}

	// Validate keys are different.
	if base64.StdEncoding.EncodeToString(oldKey) == base64.StdEncoding.EncodeToString(newKey) {
		log.Fatal("old and new keys are identical; nothing to rotate")
	}

	// Connect to database.
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		databaseURL = "postgres://pulse:pulse@localhost:5432/pulse?sslmode=disable"
	}

	pool, err := db.Connect(ctx, databaseURL)
	if err != nil {
		log.Fatalf("failed to connect to database: %v", err)
	}
	defer pool.Close()

	// Begin transaction.
	tx, err := pool.Begin(ctx)
	if err != nil {
		log.Fatalf("failed to begin transaction: %v", err)
	}
	defer func() {
		// Rollback is a no-op if tx was already committed.
		_ = tx.Rollback(ctx)
	}()

	queries := db.New(tx)

	// Fetch all secrets.
	secrets, err := queries.ListAllSecrets(ctx)
	if err != nil {
		log.Fatalf("failed to list secrets: %v", err)
	}

	fmt.Printf("rotating %d secret(s)...\n", len(secrets))

	// Re-encrypt each secret.
	for i, s := range secrets {
		// Decode the stored base64 ciphertext.
		ciphertext, err := base64.StdEncoding.DecodeString(s.EncryptedValue)
		if err != nil {
			log.Fatalf("secret %s: failed to decode stored value: %v", s.ID, err)
		}

		// Decrypt with old key.
		plaintext, err := crypto.Decrypt(oldKey, ciphertext)
		if err != nil {
			log.Fatalf("secret %s: failed to decrypt with old key: %v", s.ID, err)
		}

		// Encrypt with new key.
		newCiphertext, err := crypto.Encrypt(newKey, plaintext)
		if err != nil {
			log.Fatalf("secret %s: failed to encrypt with new key: %v", s.ID, err)
		}

		// Update in database (within transaction).
		_, err = queries.UpdateSecret(ctx, db.UpdateSecretParams{
			ID:             s.ID,
			Name:           s.Name,
			EncryptedValue: base64.StdEncoding.EncodeToString(newCiphertext),
		})
		if err != nil {
			log.Fatalf("secret %s: failed to update: %v", s.ID, err)
		}

		fmt.Printf("  [%d/%d] rotated secret %q (%s)\n", i+1, len(secrets), s.Name, s.ID)
	}

	// Fetch all monitor credentials.
	credentials, err := queries.ListAllCredentials(ctx)
	if err != nil {
		log.Fatalf("failed to list monitor credentials: %v", err)
	}

	fmt.Printf("rotating %d monitor credential(s)...\n", len(credentials))

	// Re-encrypt each monitor credential.
	for i, c := range credentials {
		// Decode the stored base64 ciphertext.
		ciphertext, err := base64.StdEncoding.DecodeString(c.EncryptedValue)
		if err != nil {
			log.Fatalf("credential %s: failed to decode stored value: %v", c.ID, err)
		}

		// Decrypt with old key.
		plaintext, err := crypto.Decrypt(oldKey, ciphertext)
		if err != nil {
			log.Fatalf("credential %s: failed to decrypt with old key: %v", c.ID, err)
		}

		// Encrypt with new key.
		newCiphertext, err := crypto.Encrypt(newKey, plaintext)
		if err != nil {
			log.Fatalf("credential %s: failed to encrypt with new key: %v", c.ID, err)
		}

		// Update in database (within transaction).
		err = queries.UpdateCredentialEncryptedValue(ctx, db.UpdateCredentialEncryptedValueParams{
			ID:             c.ID,
			EncryptedValue: base64.StdEncoding.EncodeToString(newCiphertext),
		})
		if err != nil {
			log.Fatalf("credential %s: failed to update: %v", c.ID, err)
		}

		fmt.Printf("  [%d/%d] rotated credential (%s)\n", i+1, len(credentials), c.ID)
	}

	channels, err := queries.ListChannelsForRotation(ctx)
	if err != nil {
		log.Fatalf("failed to list notification channels: %v", err)
	}
	for _, channel := range channels {
		config, err := notification.RotateChannelConfig(channel.ChannelType, channel.Config, oldKey, newKey)
		if err != nil {
			log.Fatalf("channel %s: %v", channel.ID, err)
		}
		if _, err := queries.UpdateChannel(ctx, db.UpdateChannelParams{ID: channel.ID, Name: channel.Name, ChannelType: channel.ChannelType, Config: config}); err != nil {
			log.Fatalf("channel %s: failed to update", channel.ID)
		}
	}
	awsCreds, err := queries.ListAllAWSCredentialsForRotation(ctx)
	if err != nil {
		log.Fatal("failed to list AWS credentials")
	}
	for _, row := range awsCreds {
		idEnc, secretEnc, err := notification.RotateAWSCredential(row.AccessKeyIDEnc, row.SecretAccessKeyEnc, oldKey, newKey)
		if err != nil {
			log.Fatalf("aws credential %s: %v", row.ID, err)
		}
		if err := queries.UpdateAWSCredentialCiphertexts(ctx, db.UpdateAWSCredentialCiphertextsParams{ID: row.ID, AccessKeyIDEnc: idEnc, SecretAccessKeyEnc: secretEnc}); err != nil {
			log.Fatalf("aws credential %s: failed to update", row.ID)
		}
	}
	discoveryIDs, err := queries.ListDiscoveryExternalIDsForRotation(ctx)
	if err != nil {
		log.Fatal("failed to list discovery external ids")
	}
	for _, row := range discoveryIDs {
		enc, err := discovery.RotateExternalID(row.ExternalIDEnc, oldKey, newKey)
		if err != nil {
			log.Fatalf("discovery source %s: %v", row.ID, err)
		}
		if err := queries.UpdateDiscoveryExternalIDCiphertext(ctx, db.UpdateDiscoveryExternalIDCiphertextParams{ID: row.ID, ExternalIDEnc: enc}); err != nil {
			log.Fatalf("discovery source %s: failed to update", row.ID)
		}
	}
	smtpCount := 0
	smtp, err := queries.GetSMTPSettings(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Fatal("failed to load SMTP settings")
	}
	if err == nil && len(smtp.PasswordEnc) > 0 {
		plain, err := crypto.Decrypt(oldKey, smtp.PasswordEnc)
		if err != nil {
			log.Fatal("failed to decrypt SMTP password")
		}
		cipher, err := crypto.Encrypt(newKey, plain)
		if err != nil {
			log.Fatal("failed to encrypt SMTP password")
		}
		if _, err := queries.UpsertSMTPSettings(ctx, db.UpsertSMTPSettingsParams{ID: smtp.ID, Host: smtp.Host, Port: smtp.Port, Username: smtp.Username, PasswordEnc: cipher, FromAddress: smtp.FromAddress, TlsEnabled: smtp.TlsEnabled}); err != nil {
			log.Fatal("failed to update SMTP password")
		}
		smtpCount = 1
	}
	totalRotated := len(secrets) + len(credentials) + len(channels) + smtpCount + len(awsCreds) + len(discoveryIDs)
	if totalRotated == 0 {
		fmt.Println("no secrets or credentials to rotate")
		return
	}

	// Commit transaction.
	if err := tx.Commit(ctx); err != nil {
		log.Fatalf("failed to commit transaction: %v", err)
	}

	fmt.Printf("\nsuccessfully rotated %d secret(s) and %d credential(s)\n", len(secrets), len(credentials))
	fmt.Printf("rotated %d notification channel(s) and %d SMTP password(s)\n", len(channels), smtpCount)
	fmt.Printf("rotated %d AWS credential(s)\n", len(awsCreds))
	fmt.Printf("rotated %d discovery external id(s)\n", len(discoveryIDs))
	fmt.Println("update PULSE_SECRET_KEY to the new key value and remove PULSE_SECRET_KEY_NEW")
}
