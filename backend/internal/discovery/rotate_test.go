package discovery

import (
	"bytes"
	"testing"

	"github.com/VitaliAndrushkevich/pulse/internal/crypto"
)

func TestRotateExternalID(t *testing.T) {
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	enc, err := crypto.Encrypt(oldKey, []byte("ext-id-value"))
	if err != nil {
		t.Fatal(err)
	}
	rot, err := RotateExternalID(enc, oldKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.Decrypt(oldKey, rot); err == nil {
		t.Fatal("still decryptable with old key")
	}
	plain, err := crypto.Decrypt(newKey, rot)
	if err != nil || string(plain) != "ext-id-value" {
		t.Fatalf("%v", err)
	}
	if _, err := RotateExternalID([]byte("garbage"), oldKey, newKey); err == nil {
		t.Fatal("expected error")
	} else if bytes.Contains([]byte(err.Error()), []byte("garbage")) {
		t.Fatal("error leaks ciphertext")
	}
}
