//go:build windows

package accesssystem

import (
	"context"
	"strings"
	"testing"
)

func TestWindowsDPAPIRoundTrip(t *testing.T) {
	plain := "eucli-box-windows-dpapi-secret-value-2026"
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
	if firstCipher == secondCipher {
		t.Fatal("protectSecret() returned identical ciphertext for two encryptions")
	}

	decrypted, err := unprotectSecret(context.Background(), firstCipher)
	if err != nil {
		t.Fatalf("unprotectSecret() error = %v", err)
	}
	if decrypted != plain {
		t.Fatalf("unprotectSecret() = %q, want %q", decrypted, plain)
	}
}

func TestWindowsDPAPIRejectsInvalidCiphertext(t *testing.T) {
	cases := []string{
		"",
		"not-base64!!!",
		"dG9vLXNob3J0",
	}
	for _, raw := range cases {
		if _, err := unprotectSecret(context.Background(), raw); err == nil {
			t.Fatalf("unprotectSecret(%q) error = nil, want failure", raw)
		}
	}
}
