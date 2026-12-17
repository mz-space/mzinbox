package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

const secretPrefix = "enc:v1:"

// secretKey derives a 32-byte AES-256 key from the persisted session_secret
// using HKDF-SHA256. If session_secret does not exist yet, it is created.
func (s *Store) secretKey(ctx context.Context) ([]byte, error) {
	rawHex := s.KV(ctx, "session_secret")
	if rawHex == "" {
		rawHex = RandHex(32)
		if err := s.SetKV(ctx, "session_secret", rawHex); err != nil {
			return nil, err
		}
	}
	master, err := hex.DecodeString(rawHex)
	if err != nil || len(master) == 0 {
		return nil, errors.New("invalid session_secret")
	}
	return hkdf.Key(sha256.New, master, []byte("mzinbox-secret-salt-v1"), "mzinbox-secret-box-v1", 32)
}

// EncryptSecret encrypts plaintext with AES-256-GCM for storage in SQLite.
// An empty plaintext returns an empty string.
func (s *Store) EncryptSecret(ctx context.Context, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	key, err := s.secretKey(ctx)
	if err != nil {
		return "", err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return secretPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// DecryptSecret decrypts a value produced by EncryptSecret.
// Empty values return "".
func (s *Store) DecryptSecret(ctx context.Context, stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	b64, ok := strings.CutPrefix(stored, secretPrefix)
	if !ok {
		return "", errors.New("unsupported secret format")
	}
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	key, err := s.secretKey(ctx)
	if err != nil {
		return "", err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns+gcm.Overhead() {
		return "", errors.New("corrupted secret ciphertext")
	}
	plain, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
