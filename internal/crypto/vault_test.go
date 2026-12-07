package crypto_test

import (
	"bytes"
	"testing"

	"github.com/josephferrero/garmin-telemetry/internal/crypto"
)

func TestVaultRoundTripAndTamper(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	v, err := crypto.NewVault(key)
	if err != nil {
		t.Fatalf("NewVault: %v", err)
	}

	plain := []byte("garmin-personal-api-key-12345")
	enc, err := v.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Equal(enc, plain) {
		t.Fatal("ciphertext must not equal plaintext")
	}

	dec, err := v.Decrypt(enc)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(dec, plain) {
		t.Fatalf("got %q, want %q", dec, plain)
	}

	// Flip a bit in ciphertext and verify authentication fails.
	enc[len(enc)-1] ^= 0xff
	if _, err := v.Decrypt(enc); err == nil {
		t.Fatal("expected tamper error")
	}
}

func TestKeyDigestAndSessionToken(t *testing.T) {
	v, _ := crypto.NewVault(bytes.Repeat([]byte{0x11}, 32))
	d := v.KeyDigest("secret-key")
	if !v.VerifyKeyDigest("secret-key", d) {
		t.Fatal("expected key digest verification to succeed")
	}
	if v.VerifyKeyDigest("wrong-key", d) {
		t.Fatal("expected wrong key to fail")
	}

	raw, hash, err := crypto.NewSessionToken()
	if err != nil || raw == "" || hash == "" {
		t.Fatalf("NewSessionToken: raw=%q hash=%q err=%v", raw, hash, err)
	}
	if crypto.HashSessionToken(raw) != hash {
		t.Fatal("HashSessionToken mismatch")
	}
}
