//go:build unix

package localrun

import (
	"strings"
	"testing"
)

func TestAcquireDataLockExcludesSecondHandleAndAllowsReacquire(t *testing.T) {
	dataDir := t.TempDir()
	first, err := AcquireDataLock(dataDir)
	if err != nil {
		t.Fatalf("first AcquireDataLock() error = %v", err)
	}
	second, err := AcquireDataLock(dataDir)
	if second != nil || err == nil || !strings.Contains(err.Error(), "LOCAL_BOX_DATA_IN_USE") {
		t.Fatalf("second AcquireDataLock() = %#v, %v; want LOCAL_BOX_DATA_IN_USE", second, err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("first.Release() error = %v", err)
	}
	third, err := AcquireDataLock(dataDir)
	if err != nil {
		t.Fatalf("third AcquireDataLock() after Release() error = %v", err)
	}
	if err := third.Release(); err != nil {
		t.Fatalf("third.Release() error = %v", err)
	}
}
