package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLastUpdateLogErrorReturnsLastNonEmptyLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update.log")
	if err := os.WriteFile(path, []byte("pulling image\ncompose failed: service exited\n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := lastUpdateLogError(path); got != "compose failed: service exited" {
		t.Fatalf("last log line = %q", got)
	}
	if got := lastUpdateLogError(filepath.Join(t.TempDir(), "missing.log")); got != "" {
		t.Fatalf("missing log line = %q; want empty", got)
	}
}
