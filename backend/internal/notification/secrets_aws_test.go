package notification

import (
	"bytes"
	"strings"
	"testing"

	"github.com/VitaliAndrushkevich/pulse/internal/awscreds/awsfake"
	"github.com/VitaliAndrushkevich/pulse/internal/crypto"
)

func TestRotateAWSCredential(t *testing.T) {
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	id, _ := crypto.Encrypt(oldKey, []byte(awsfake.KeyID("AKIA", "MNOP")))
	sec, _ := crypto.Encrypt(oldKey, []byte("secret-value"))
	nid, nsec, err := RotateAWSCredential(id, sec, oldKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := crypto.Decrypt(newKey, nid); err != nil || string(p) != awsfake.KeyID("AKIA", "MNOP") {
		t.Fatal("key id not rotated")
	}
	if p, err := crypto.Decrypt(newKey, nsec); err != nil || string(p) != "secret-value" {
		t.Fatal("secret not rotated")
	}
	if _, err := crypto.Decrypt(oldKey, nid); err == nil {
		t.Fatal("old key still decrypts")
	}
}

func TestRotateAWSCredentialFailsClosedWithoutLeaking(t *testing.T) {
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	good, _ := crypto.Encrypt(oldKey, []byte("x"))
	for _, c := range [][2][]byte{{[]byte("junk-secret"), good}, {good, []byte("junk-secret")}} {
		_, _, err := RotateAWSCredential(c[0], c[1], oldKey, newKey)
		if err == nil || strings.Contains(err.Error(), "junk-secret") {
			t.Fatalf("unexpected %v", err)
		}
	}
}
