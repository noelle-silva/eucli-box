package main

import (
	"context"
	"strings"
	"testing"
)

func TestPublishRemoteDelistRejectInvalidAuthMode(t *testing.T) {
	root := findRepoRootForTest(t)

	if err := runPublish(context.Background(), []string{
		"-root", root,
		"-target", "tool:file_reader",
		"-auth-mode", "invalid-mode",
		"-confirm-publish",
	}); err == nil || !strings.Contains(err.Error(), "不支持的发布认证方式") {
		t.Fatalf("runPublish invalid auth-mode error = %v", err)
	}

	if err := runRemote(context.Background(), []string{
		"-root", root,
		"-target", "tool:file_reader",
		"-auth-mode", "invalid-mode",
	}); err == nil || !strings.Contains(err.Error(), "不支持的发布认证方式") {
		t.Fatalf("runRemote invalid auth-mode error = %v", err)
	}

	if err := runDelist(context.Background(), []string{
		"-root", root,
		"-target", "tool:file_reader",
		"-auth-mode", "invalid-mode",
		"-confirm-delist",
	}); err == nil || !strings.Contains(err.Error(), "不支持的发布认证方式") {
		t.Fatalf("runDelist invalid auth-mode error = %v", err)
	}
}

func findRepoRootForTest(t *testing.T) string {
	t.Helper()
	root, err := repositoryRoot("../..")
	if err != nil {
		t.Fatalf("repositoryRoot: %v", err)
	}
	return root
}
