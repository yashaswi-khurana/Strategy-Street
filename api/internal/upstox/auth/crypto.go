package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

const (
	aes256KeySize = 32
	gcmNonceSize  = 12
	redactedValue = "[REDACTED]"
)

// ParseEncryptionKey parses a 32-byte AES-256 key from 64-char hex, 44-char base64,
// or a raw 32-byte string.
func ParseEncryptionKey(raw string) ([]byte, error) {
	switch len(raw) {
	case 64:
		key, err := hex.DecodeString(raw)
		if err != nil {
			return nil, fmt.Errorf("parse hex encryption key: %w", err)
		}
		if len(key) != aes256KeySize {
			return nil, fmt.Errorf("invalid hex encryption key length: got %d, want %d", len(key), aes256KeySize)
		}
		return key, nil
	case 44:
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, fmt.Errorf("parse base64 encryption key: %w", err)
		}
		if len(key) != aes256KeySize {
			return nil, fmt.Errorf("invalid base64 encryption key length: got %d, want %d", len(key), aes256KeySize)
		}
		return key, nil
	case aes256KeySize:
		return []byte(raw), nil
	default:
		return nil, fmt.Errorf("invalid encryption key length %d: expected 64-char hex, 44-char base64, or 32-byte raw key", len(raw))
	}
}

// Encrypt encrypts plaintext using AES-256-GCM with a random 12-byte nonce prepended.
func Encrypt(plaintext string, key []byte) ([]byte, error) {
	if len(key) != aes256KeySize {
		return nil, fmt.Errorf("invalid AES-256 key length: got %d, want %d", len(key), aes256KeySize)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}

	nonce := make([]byte, gcmNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	return gcm.Seal(nonce, nonce, []byte(plaintext), nil), nil
}

// Decrypt decrypts AES-256-GCM ciphertext where the 12-byte nonce is prepended.
func Decrypt(ciphertext []byte, key []byte) (string, error) {
	if len(key) != aes256KeySize {
		return "", fmt.Errorf("invalid AES-256 key length: got %d, want %d", len(key), aes256KeySize)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("create AES cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create GCM: %w", err)
	}

	if len(ciphertext) < gcmNonceSize+gcm.Overhead() {
		return "", errors.New("ciphertext too short")
	}

	nonce, payload := ciphertext[:gcmNonceSize], ciphertext[gcmNonceSize:]
	plaintext, err := gcm.Open(nil, nonce, payload, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt ciphertext: %w", err)
	}

	return string(plaintext), nil
}

// Redact returns "[REDACTED]" for any non-empty token and "" for an empty token.
func Redact(token string) string {
	if token == "" {
		return ""
	}
	return redactedValue
}
