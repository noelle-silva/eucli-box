package main

import (
	"context"
	"testing"
)

func TestRunHelpAndInvalidRoot(t *testing.T) {
	if err := run(context.Background(), []string{"-help"}); err != nil {
		t.Fatalf("run(-help) error = %v", err)
	}
	if err := run(context.Background(), []string{"-root", t.TempDir()}); err == nil {
		t.Fatal("缺少 go.mod / fw-app.json 时应报错")
	}
	if err := run(context.Background(), []string{"extra-arg"}); err == nil {
		t.Fatal("位置参数应被拒绝")
	}
}
