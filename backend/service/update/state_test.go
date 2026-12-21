package update

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"
)

func TestIgnoreVersion_ClearsOnlyStaleFailedState(t *testing.T) {
	const latest = "v2.3.11"
	for _, tc := range []struct {
		name, storedStatus, runtimeStatus string
		restoreNotice, clearFailure       bool
	}{
		{name: "stale failure", storedStatus: "failed", runtimeStatus: "failed", clearFailure: true},
		{name: "running task", storedStatus: "running", runtimeStatus: "running"},
		{name: "running task with stale failure", storedStatus: "failed", runtimeStatus: "running"},
		{name: "applying task with stale failure", storedStatus: "failed", runtimeStatus: "applying"},
		{name: "downloaded task", storedStatus: "downloaded", runtimeStatus: "downloaded"},
		{name: "downloaded task with stale failure", storedStatus: "failed", runtimeStatus: "downloaded"},
		{name: "restore notice after failure", storedStatus: "failed", runtimeStatus: "failed", restoreNotice: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := isolatedUpdateService(t, "binary", "v2.3.10")
			s.binaryDownloadActive = tc.runtimeStatus == "running"
			settings := Settings{
				LastUpdateStatus: tc.storedStatus,
				LastUpdateTime:   time.Now().Format(time.RFC3339),
			}
			if tc.storedStatus == "failed" {
				settings.LastUpdateError = "previous attempt failed"
			}
			if tc.restoreNotice {
				settings.IgnoredVersion = latest
			}
			if err := s.saveSettings(&settings); err != nil {
				t.Fatal(err)
			}
			s.writeRuntimeUpdateState(runtimeUpdateState{
				Status: tc.runtimeStatus, LastUpdateTime: settings.LastUpdateTime, OwnerPID: os.Getpid(),
			})
			if err := os.WriteFile(s.updateLogPath(), []byte("update log\n"), 0600); err != nil {
				t.Fatal(err)
			}
			artifacts := []string{s.updateLogPath(), s.updateStatePath()}
			if tc.runtimeStatus == "failed" {
				if err := os.WriteFile(s.updateResultPath(), []byte("status=failed\n"), 0600); err != nil {
					t.Fatal(err)
				}
				artifacts = append(artifacts, s.updateResultPath())
			}

			if tc.restoreNotice {
				if err := s.ClearIgnoredVersion(); err != nil {
					t.Fatal(err)
				}
				settings.IgnoredVersion = ""
			} else {
				if err := s.IgnoreVersion(" " + latest + " "); err != nil {
					t.Fatal(err)
				}
				settings.IgnoredVersion = latest
			}
			if tc.clearFailure {
				settings.LastUpdateStatus = ""
				settings.LastUpdateError = ""
				settings.LastUpdateTime = ""
			}
			got, err := s.loadSettings()
			if err != nil || *got != settings {
				t.Fatalf("settings = %+v, err = %v; want %+v", got, err, settings)
			}
			for _, path := range artifacts {
				_, err := os.Stat(path)
				if tc.clearFailure && !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("expected %s to be removed, stat error: %v", path, err)
				}
				if !tc.clearFailure && err != nil {
					t.Errorf("expected %s to be preserved: %v", path, err)
				}
			}
		})
	}
}
