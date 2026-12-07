package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// Vault provides AES-256-GCM encryption, HMAC key verification, and session token generation.
type Vault struct {
	key []byte
	gcm cipher.AEAD
}

// NewVault constructs a Vault using a 32-byte secret key.
func NewVault(secretKey []byte) (*Vault, error) {
	if len(secretKey) != 32 {
		return nil, fmt.Errorf("vault secret key must be 32 bytes, got %d", len(secretKey))
	}
	block, err := aes.NewCipher(secretKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	keyCopy := make([]byte, 32)
	copy(keyCopy, secretKey)
	return &Vault{key: keyCopy, gcm: gcm}, nil
}

// Encrypt encrypts plaintext using AES-256-GCM with a random nonce prefixed to the output.
func (v *Vault) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, v.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return v.gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt decrypts ciphertext produced by Encrypt.
func (v *Vault) Decrypt(ciphertext []byte) ([]byte, error) {
	ns := v.gcm.NonceSize()
	if len(ciphertext) < ns {
		return nil, errors.New("ciphertext too short")
	}
	return v.gcm.Open(nil, ciphertext[:ns], ciphertext[ns:], nil)
}

// KeyDigest computes an HMAC-SHA256 hex digest of an API key for constant-time verification.
func (v *Vault) KeyDigest(apiKey string) string {
	mac := hmac.New(sha256.New, v.key)
	mac.Write([]byte("garmin-api-key:"))
	mac.Write([]byte(apiKey))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyKeyDigest reports whether apiKey matches expectedHex in constant time.
func (v *Vault) VerifyKeyDigest(apiKey, expectedHex string) bool {
	got := v.KeyDigest(apiKey)
	return subtle.ConstantTimeCompare([]byte(got), []byte(expectedHex)) == 1
}

// NewSessionToken returns a cryptographically random raw token and its SHA-256 hex hash.
func NewSessionToken() (raw string, hashHex string, err error) {
	buf := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, HashSessionToken(raw), nil
}

// HashSessionToken hashes a raw session cookie token using SHA-256.
func HashSessionToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
