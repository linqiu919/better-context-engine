package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

// textCipher encrypts source content and secrets at rest. The persistent
// backends embed it, so they share one ciphertext format.
type textCipher struct{ aead cipher.AEAD }

func newTextCipher(secret, backend string) (textCipher, error) {
	if len(secret) < 20 {
		return textCipher{}, errors.New("BCE_ENCRYPTION_KEY must contain at least 20 characters when " + backend + " is enabled")
	}
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return textCipher{}, err
	}
	aead, err := cipher.NewGCM(block)
	return textCipher{aead: aead}, err
}

func blobAAD(name string) string        { return "blob:" + name }
func userTokenAAD(userID string) string { return "user_ace_token:" + userID }

// sealToken encrypts a personal token bound to its owning user ID; empty stays
// empty so users without a token do not produce a ciphertext.
func (c textCipher) sealToken(userID, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	return c.encryptWithAAD(token, userTokenAAD(userID))
}

// encryptWithAAD still writes the legacy enc:v1: format (no AAD): releases up
// to v0.2.59 only understand enc:v1: and return any other prefix verbatim as
// plaintext, so writing enc:v2: would make a rollback serve ciphertext as file
// content. aad is accepted for the future switch; decryptWithAAD already
// reads both formats.
func (c textCipher) encryptWithAAD(plaintext, _ string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := c.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return "enc:v1:" + base64.RawStdEncoding.EncodeToString(ciphertext), nil
}

// EstimatedStoredSize is the byte length encryptWithAAD produces for a
// plaintext of the given size: "enc:v1:" (7 bytes)
// plus unpadded base64 of nonce(12)||plaintext||tag(16). Quota accounting uses
// it so incoming uploads are measured in the same ciphertext units the
// database reports back. Keep it in lockstep with encryptWithAAD above.
func EstimatedStoredSize(plain int64) int64 {
	if plain < 0 {
		plain = 0
	}
	return (4*(plain+28)+2)/3 + 7
}

// decryptWithAAD opens enc:v2: ciphertexts bound to aad, and keeps backward
// compatibility with legacy enc:v1: (no AAD) rows. Plaintext fallback is only
// permitted for legacy unencrypted blobs, never for secret token columns.
func (c textCipher) decryptWithAAD(value, aad string, allowPlaintext bool) (string, error) {
	var encoded string
	var authData []byte
	switch {
	case strings.HasPrefix(value, "enc:v2:"):
		encoded = strings.TrimPrefix(value, "enc:v2:")
		authData = []byte(aad)
	case strings.HasPrefix(value, "enc:v1:"):
		encoded = strings.TrimPrefix(value, "enc:v1:")
	default:
		if allowPlaintext {
			return value, nil
		}
		return "", fmt.Errorf("unexpected unencrypted secret value")
	}
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	nonceSize := c.aead.NonceSize()
	if len(raw) < nonceSize {
		return "", fmt.Errorf("encrypted value is truncated")
	}
	plaintext, err := c.aead.Open(nil, raw[:nonceSize], raw[nonceSize:], authData)
	if err != nil {
		return "", fmt.Errorf("decrypt value: %w", err)
	}
	return string(plaintext), nil
}

func gitCredentialAAD(projectID string) string { return "managed_git_cred:" + projectID }
func gitWebhookAAD(projectID string) string    { return "managed_git_webhook:" + projectID }

func (c textCipher) sealGitSecret(aad, secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	return c.encryptWithAAD(secret, aad)
}

func (c textCipher) openGitSecret(aad, ciphertext string) (string, error) {
	if ciphertext == "" {
		return "", nil
	}
	return c.decryptWithAAD(ciphertext, aad, true)
}
