//go:build !windows

package accesssystem

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalSecretProtectRoundTripAndFileMode(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "nested", "secret.key")
	t.Setenv(localSecretKeyEnv, keyPath)

	plain := "eucli-secret-token-value-12345"
	firstCipher, err := protectSecret(context.Background(), plain)
	if err != nil {
		t.Fatalf("protectSecret() error = %v", err)
	}
	if firstCipher == "" || strings.Contains(firstCipher, plain) {
		t.Fatalf("protectSecret() produced unsafe output: %q", firstCipher)
	}
	secondCipher, err := protectSecret(context.Background(), plain)
	if err != nil {
		t.Fatalf("second protectSecret() error = %v", err)
	}
	if secondCipher == firstCipher {
		t.Fatal("protectSecret() reused identical nonce/ciphertext for two encryptions")
	}

	decrypted, err := unprotectSecret(context.Background(), firstCipher)
	if err != nil {
		t.Fatalf("unprotectSecret() error = %v", err)
	}
	if decrypted != plain {
		t.Fatalf("unprotectSecret() = %q, want %q", decrypted, plain)
	}

	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("Stat(keyPath) error = %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("secret.key mode = %o, want 0600", mode)
	}
}

func TestLocalSecretUnprotectRejectsTamperedOrInvalidData(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	t.Setenv(localSecretKeyEnv, keyPath)

	cipherText, err := protectSecret(context.Background(), "hello-world")
	if err != nil {
		t.Fatalf("protectSecret() error = %v", err)
	}
	for _, invalid := range []string{"", "not-base64!!!", "QUFBQQ==", cipherText[:len(cipherText)-2] + "AA"} {
		if _, err := unprotectSecret(context.Background(), invalid); err == nil {
			t.Fatalf("unprotectSecret(%q) error = nil, want failure", invalid)
		}
	}
}
