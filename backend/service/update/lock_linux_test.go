//go:build linux

package update

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestUpdateFileLockExcludesSecondHandleAndReleasesOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apply.lock")
	release, err := lockUpdateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := lockUpdateFile(path); !errors.Is(err, errUpdateTaskActive) {
		if other != nil {
			other()
		}
		release()
		t.Fatalf("second lock=%v", err)
	}
	release()
	again, err := lockUpdateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	again()
}
