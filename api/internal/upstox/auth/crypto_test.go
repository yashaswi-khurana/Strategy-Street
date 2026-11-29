package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"
)

func TestParseEncryptionKey(t *testing.T) {
	raw32 := "0123456789abcdef0123456789abcdef" // 32 bytes
	hex64 := hex.EncodeToString([]byte(raw32))
	b64_44 := base64.StdEncoding.EncodeToString([]byte(raw32))

	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{name: "valid_64_hex", input: hex64, wantErr: false},
		{name: "valid_44_base64", input: b64_44, wantErr: false},
		{name: "valid_32_raw", input: raw32, wantErr: false},
		{name: "empty", input: "", wantErr: true},
		{name: "wrong_length_31", input: raw32[:31], wantErr: true},
		{name: "wrong_length_33", input: raw32 + "x", wantErr: true},
		{name: "invalid_hex_64", input: strings.Repeat("z", 64), wantErr: true},
		{name: "invalid_base64_44", input: strings.Repeat("!", 44), wantErr: true},
		{name: "base64_decodes_to_wrong_len", input: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcde")) + "=", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key, err := ParseEncryptionKey(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(key) != aes256KeySize {
				t.Fatalf("got key len %d, want %d", len(key), aes256KeySize)
			}
			if !bytes.Equal(key, []byte(raw32)) {
				t.Fatalf("parsed key mismatch")
			}
		})
	}
}

func TestEncryptDecryptRoundTripAndCorruption(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	wrongKey := []byte("fedcba9876543210fedcba9876543210")

	for _, plaintext := range []string{
		"eyJhbGciOiJIUzI1NiJ9.eyJleHAiOjE5MDAwMDAwMDB9.sig",
		"",
		"token-with-unicode-🔑-and-\x00-null",
	} {
		ct1, err := Encrypt(plaintext, key)
		if err != nil {
			t.Fatalf("Encrypt failed: %v", err)
		}
		ct2, err := Encrypt(plaintext, key)
		if err != nil {
			t.Fatalf("Encrypt second call failed: %v", err)
		}
		if bytes.Equal(ct1, ct2) {
			t.Fatalf("expected distinct nonces for identical plaintext")
		}

		got, err := Decrypt(ct1, key)
		if err != nil {
			t.Fatalf("Decrypt failed: %v", err)
		}
		if got != plaintext {
			t.Fatalf("got %q, want %q", got, plaintext)
		}

		// Corrupt ciphertext byte
		corrupted := append([]byte(nil), ct1...)
		corrupted[len(corrupted)-1] ^= 0xff
		if _, err := Decrypt(corrupted, key); err == nil {
			t.Fatalf("expected error on corrupted ciphertext")
		}

		// Corrupt nonce byte
		corruptNonce := append([]byte(nil), ct1...)
		corruptNonce[0] ^= 0xff
		if _, err := Decrypt(corruptNonce, key); err == nil {
			t.Fatalf("expected error on corrupted nonce")
		}

		// Wrong key
		if _, err := Decrypt(ct1, wrongKey); err == nil {
			t.Fatalf("expected error on wrong key")
		}
	}

	// Short ciphertext & bad key lengths
	if _, err := Decrypt([]byte("short"), key); err == nil {
		t.Fatalf("expected error on short ciphertext")
	}
	if _, err := Encrypt("abc", []byte("short-key")); err == nil {
		t.Fatalf("expected error on short key in Encrypt")
	}
	if _, err := Decrypt([]byte("0123456789abcdef0123456789abcdef"), []byte("short-key")); err == nil {
		t.Fatalf("expected error on short key in Decrypt")
	}
}

func TestRedactAndLogRedaction(t *testing.T) {
	if got := Redact(""); got != "" {
		t.Fatalf("Redact(\"\") = %q, want \"\"", got)
	}

	secret := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.z9x8c7v6b5n4m3k2j1"
	if got := Redact(secret); got != "[REDACTED]" {
		t.Fatalf("Redact(secret) = %q, want [REDACTED]", got)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	tok := Token{
		AccessToken: secret,
		UserID:      "U12345",
	}

	logger.Info("token loaded", "token", tok, "redacted", Redact(secret))

	store := newFakeTokenStore()
	_ = store.Upsert(context.Background(), tok)
	ts := NewTokenSource(store, logger)
	_ = ts.Refresh(context.Background())
	ts.runRefreshCheck(context.Background())

	logged := buf.String()
	if logged == "" {
		t.Fatalf("expected non-empty log buffer")
	}
	if strings.Contains(logged, secret) {
		t.Fatalf("plaintext token leaked in logs: %s", logged)
	}
	// Assert no 6-char substring of the secret appears anywhere in logs.
	for i := 0; i <= len(secret)-6; i++ {
		sub := secret[i : i+6]
		if strings.Contains(logged, sub) {
			t.Fatalf("token substring %q leaked in logs: %s", sub, logged)
		}
	}
}
