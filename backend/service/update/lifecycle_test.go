package update

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	filerepo "rabbit-panel/repository/file"
)

func isolatedUpdateService(t *testing.T, mode string, version string) *Service {
	t.Helper()
	t.Setenv("RABBIT_UPDATE_DIR", t.TempDir())
	t.Setenv("RABBIT_DEPLOY_MODE", mode)
	t.Setenv("RABBIT_IMAGE_TAG", "latest")
	t.Setenv("RABBIT_UPDATE_DOWNLOAD_PROXY", "")
	return New(&stubUpdateFileRepo{}, BuildInfo{Version: version, Commit: "fixture"}, "")
}

func TestUpdateCheck_DisabledNeverFetchesOrChangesLastCheck(t *testing.T) {
	s := isolatedUpdateService(t, "docker", "v1.0.0")
	t.Setenv(updateCheckDisabledEnv, "true")
	s.httpClient = nil // Any manifest request would fail the test.
	if err := s.saveSettings(&Settings{LastCheckTime: "unchanged"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Check(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got.HasUpdate || got.CanUpdate || got.CurrentCommit != "fixture" || got.LastCheckTime != "unchanged" || got.Message != "update check is disabled" {
		t.Fatalf("disabled check: %+v", got)
	}
}

func TestUpdateCheck_ComparesVersionsAndRespectsIgnoredRelease(t *testing.T) {
	for _, tc := range []struct {
		name, current, latest, ignore string
		available, ignored            bool
	}{
		{"newer", "v1.9.9", "v1.10.0", "", true, false},
		{"ignored release", "1.2.3", "v2.0.0", "2.0.0", false, true},
		{"dev build", "dev", "v2.0.0", "", false, false},
		{"same release", "v2.0", "2.0.0", "", false, false},
		{"older release", "v2.1", "2.0.0", "", false, false},
		{"invalid version", "v1.0.0", "bad", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := isolatedUpdateService(t, "docker", tc.current)
			t.Setenv(updateCheckDisabledEnv, "false")
			s.httpClient = nil
			s.manifestCache = &manifestCacheEntry{manifest: &Manifest{Version: tc.latest}, expiresAt: time.Now().Add(time.Hour)}
			if err := s.IgnoreVersion(tc.ignore); err != nil {
				t.Fatal(err)
			}
			got, err := s.Check(context.Background(), false)
			if err != nil {
				t.Fatal(err)
			}
			if got.LatestVersion != tc.latest || got.HasUpdate != tc.available || got.Ignored != tc.ignored || got.LastCheckTime == "" || got.CanUpdate {
				t.Fatalf("unexpected check: %+v", got)
			}
		})
	}

	t.Run("docker deployment rejects in-panel update", func(t *testing.T) {
		s := isolatedUpdateService(t, "docker", "v2.3.12")
		if err := s.StartUpdate(context.Background()); err == nil || !strings.Contains(err.Error(), "Docker") {
			t.Fatalf("StartUpdate on docker = %v, want manual update error", err)
		}
	})
}

func TestUpdateCheck_PreservesSettingsChangedWhileFetchingManifest(t *testing.T) {
	s := isolatedUpdateService(t, "binary", "1.0.0")
	t.Setenv(updateCheckDisabledEnv, "false")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.stateMu.TryLock() {
			t.Error("state lock held during fetch")
			w.WriteHeader(500)
			return
		}
		err := s.saveSettings(&Settings{IgnoredVersion: "9.9.9", LastUpdateStatus: "success"})
		s.stateMu.Unlock()
		if err != nil {
			t.Error(err)
		}
		io.WriteString(w, testManifestBody)
	}))
	defer server.Close()
	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", server.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", server.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", "off")
	result, err := s.Check(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ignored || result.HasUpdate || result.LastUpdateStatus != "success" {
		t.Fatalf("lost concurrent change: %+v", result)
	}
}

func TestUpdatePrepare_FixedDockerTagDoesNotLaunchTask(t *testing.T) {
	s := isolatedUpdateService(t, "docker", "1.0.0")
	t.Setenv("RABBIT_IMAGE_TAG", "v1.0.0")
	t.Setenv("PATH", "")
	if err := s.PrepareUpdate(context.Background()); err == nil || !strings.Contains(err.Error(), "not supported for Docker") {
		t.Fatalf("unexpected result: %v", err)
	}
	if _, err := os.Stat(s.updateScriptPath()); !os.IsNotExist(err) {
		t.Fatalf("unexpected script: %v", err)
	}
}

func TestUpdateDownload_ValidatesBytesAndCleansUpFailedAttempt(t *testing.T) {
	payload := strings.Repeat("local fixture", 10000)
	for _, tc := range []struct {
		name               string
		chunked, wrongHash bool
	}{
		{"known size", false, false}, {"unknown size", true, false}, {"checksum mismatch", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := isolatedUpdateService(t, "binary", "1.0.0")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.chunked {
					w.(http.Flusher).Flush()
				} else {
					w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
				}
				io.WriteString(w, payload)
			}))
			defer server.Close()
			output := filepath.Join(s.updateDir, "fixture")
			expected := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
			if tc.wrongHash {
				expected = strings.Repeat("0", 64)
			}
			task := binaryDownload{url: server.URL, path: output, expectedSHA: expected}
			err := s.downloadBinaryWithProgress(context.Background(), task)
			if tc.wrongHash {
				if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
					t.Fatalf("unexpected error: %v", err)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatal("partial file retained")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(output)
			if err != nil || string(got) != payload {
				t.Fatalf("incorrect bytes: %v", err)
			}
			state, ok := s.readRuntimeUpdateState()
			if !ok || state.Stage != "verifying" || !state.ProgressKnown || state.Progress != 100 {
				t.Fatalf("state: %+v", state)
			}
		})
	}
}

func TestUpdateDownload_RetriesOriginalAfterProxyFailure(t *testing.T) {
	s := isolatedUpdateService(t, "binary", "1.0.0")
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path != "/fixture" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		io.WriteString(w, "fixture")
	}))
	defer server.Close()
	t.Setenv("RABBIT_UPDATE_DOWNLOAD_PROXY", server.URL)
	// Rewrite the direct request locally too; neither attempt leaves the test server.
	s.downloadClient.Transport = localDownloadTransport{server: server}
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte("fixture")))
	task := binaryDownload{url: "https://github.com/fixture", path: filepath.Join(s.updateDir, "fixture"), expectedSHA: expected}
	if err := s.downloadBinaryWithProgress(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d", attempts.Load())
	}
}

type localDownloadTransport struct{ server *httptest.Server }

func (tr localDownloadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	local := req.Clone(req.Context())
	local.URL.Scheme = "http"
	local.URL.Host = tr.server.Listener.Addr().String()
	return tr.server.Client().Transport.RoundTrip(local)
}

func TestUpdateRecovery_InterruptedTasksAndMissingArtifacts(t *testing.T) {
	for _, tc := range []struct {
		name, mode, status, want string
		runtime                  runtimeUpdateState
	}{
		{"lost binary worker", "binary", "running", "failed", runtimeUpdateState{}},
		{"docker awaiting version", "docker", "running", "running", runtimeUpdateState{}},
		{"stale docker task", "docker", "running", "failed", runtimeUpdateState{Status: "running", LastUpdateTime: "2001-01-01T00:00:00Z"}},
		{"worker not yet started", "binary", "applying", "applying", runtimeUpdateState{Status: "applying", OwnerPID: os.Getpid(), LastUpdateTime: time.Now().Format(time.RFC3339)}},
		{"missing binary", "binary", "downloaded", "failed", runtimeUpdateState{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := isolatedUpdateService(t, tc.mode, "1.0.0")
			settings := &Settings{LastUpdateStatus: tc.status}
			if tc.status == "downloaded" {
				settings.PreparedVersion = "2.0.0"
				settings.PreparedBinaryPath = filepath.Join(s.updateBinaryDir(), "missing")
				settings.PreparedSHA256 = strings.Repeat("a", 64)
			}
			if err := s.saveSettings(settings); err != nil {
				t.Fatal(err)
			}
			if tc.runtime.Status != "" {
				s.writeRuntimeUpdateState(tc.runtime)
			}
			got, err := s.GetTaskStatus()
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.want || got.Prepared || got.PreparedVersion != "" {
				t.Fatalf("status: %+v", got)
			}
			stored, err := s.loadSettings()
			if err != nil || stored.PreparedSHA256 != "" {
				t.Fatalf("stale settings: %+v %v", stored, err)
			}
		})
	}
}

func TestUpdateStage_UsesLatestRunAndHonorsTerminalStatus(t *testing.T) {
	for _, tc := range []struct {
		status, log, stage string
		percent            int
		known              bool
	}{
		{"running", "binary update started\nPROGRESS:80\ndocker update started", "started", 0, false},
		{"running", "PROGRESS:53\nPROGRESS:bad", "downloading", 53, true},
		{"running", "PROGRESS:110\nsha256 verified\nservice stopped\nbinary replaced\nservice started", "restarting", 100, true},
		{"failed", "PROGRESS:37\nservice stopped", "failed", 37, true},
		{"downloaded", "", "downloaded", 100, true},
		{"applying", "", "applying", 100, true},
		{"success", "PROGRESS:35", "completed", 100, true},
	} {
		stage, progress, known := deriveStage(strings.Split(tc.log, "\n"), tc.status)
		if stage != tc.stage || progress != tc.percent || known != tc.known {
			t.Errorf("%+v: got %s %d %v", tc, stage, progress, known)
		}
	}
}

func TestUpdateDownload_PersistsPreparedBinaryAndRechecksFileBeforeApply(t *testing.T) {
	s := isolatedUpdateService(t, "binary", "1.0.0")
	const payload = "local test package"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, payload)
	}))
	defer server.Close()
	if err := os.MkdirAll(s.updateBinaryDir(), 0700); err != nil {
		t.Fatal(err)
	}
	task := binaryDownload{
		url: server.URL, version: "v2.0.0",
		path:        filepath.Join(s.updateBinaryDir(), "fixture"),
		expectedSHA: fmt.Sprintf("%x", sha256.Sum256([]byte(payload))),
	}
	s.stateMu.Lock()
	err := s.beginDownloadLocked(&task)
	s.stateMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if state, ok := s.readRuntimeUpdateState(); !ok || state.Stage != "downloading" || state.Prepared {
		t.Fatalf("unexpected initial state: %+v", state)
	}
	s.runBinaryDownload(task)
	status, err := s.GetTaskStatus()
	if err != nil || !status.Prepared || status.Status != "downloaded" || status.PreparedVersion != task.version {
		t.Fatalf("download result: %+v, %v", status, err)
	}
	settings, err := s.loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.verifyPreparedBinary(settings)
	if err != nil || got.path != task.path || got.version != task.version || got.sha256 != task.expectedSHA {
		t.Fatalf("prepared package: %+v, %v", got, err)
	}
	if err := os.WriteFile(task.path, []byte("changed after download"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.verifyPreparedBinary(settings); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected recheck to fail, got %v", err)
	}
}

type updateSettingsSaveHook struct {
	stubUpdateFileRepo
	beforeSave func(*filerepo.UpdateSettingsRecord) error
}

func (r *updateSettingsSaveHook) SaveUpdateSettings(settings *filerepo.UpdateSettingsRecord) error {
	if err := r.beforeSave(settings); err != nil {
		return err
	}
	return r.stubUpdateFileRepo.SaveUpdateSettings(settings)
}

func TestBinaryDownloadClearsRuntimeStateWhenCompletionWriteFails(t *testing.T) {
	s := isolatedUpdateService(t, "binary", "1.0.0")
	const payload = "local test package"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(server.Close)
	s.fileRepo = &updateSettingsSaveHook{beforeSave: func(settings *filerepo.UpdateSettingsRecord) error {
		if settings.LastUpdateStatus != "downloaded" {
			return nil
		}
		// Progress updates completed; make only the final atomic replacement fail.
		if err := os.Remove(s.updateStatePath()); err != nil {
			return err
		}
		return os.Mkdir(s.updateStatePath(), 0700)
	}}
	task := binaryDownload{
		url: server.URL, version: "v2.0.0", path: filepath.Join(s.updateDir, "fixture"),
		expectedSHA: fmt.Sprintf("%x", sha256.Sum256([]byte(payload))),
	}
	s.stateMu.Lock()
	err := s.beginDownloadLocked(&task)
	s.stateMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s.runBinaryDownload(task)

	settings, err := s.loadSettings()
	if err != nil || settings.LastUpdateStatus != "failed" || !strings.Contains(settings.LastUpdateError, "update.state") {
		t.Fatalf("completed-state failure not recorded: %+v, %v", settings, err)
	}
	if _, err := os.Stat(s.updateStatePath()); !os.IsNotExist(err) {
		t.Fatalf("runtime artifact still present: %v", err)
	}
	if _, err := s.checkPreparationAllowed(); err != nil {
		t.Fatalf("later update blocked: %v", err)
	}
}

func TestBinaryDownloadContinuesAndLogsWhenProgressWriteFails(t *testing.T) {
	s := isolatedUpdateService(t, "binary", "1.0.0")
	if err := os.Mkdir(s.updateStatePath(), 0700); err != nil {
		t.Fatal(err)
	}
	const payload = "local test package"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(server.Close)
	task := binaryDownload{
		url: server.URL, path: filepath.Join(s.updateDir, "fixture"),
		expectedSHA: fmt.Sprintf("%x", sha256.Sum256([]byte(payload))),
	}
	if err := s.downloadBinaryWithProgress(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(s.updateLogPath())
	if err != nil || !strings.Contains(string(log), "write download progress state failed (downloading, 0%)") ||
		!strings.Contains(string(log), "sha256 verified") {
		t.Fatalf("download log: %s, %v", log, err)
	}
}

func TestRuntimeUpdateRecoversFromStaleProcessState(t *testing.T) {
	now := time.Now()
	for _, test := range []struct {
		name  string
		state runtimeUpdateState
	}{
		{
			name:  "current PID with no active download",
			state: runtimeUpdateState{Status: "running", OwnerPID: os.Getpid()},
		},
		{
			name: "live installer PID with expired task and recent progress",
			state: runtimeUpdateState{Status: "applying", WorkerPID: os.Getpid(),
				StartedAt: now.Add(-applyMaxLifetime - time.Minute).Format(time.RFC3339)},
		},
		{
			name: "reused download PID with expired task and recent progress",
			state: runtimeUpdateState{Status: "running", OwnerPID: os.Getppid(),
				StartedAt: now.Add(-downloadMaxLifetime - time.Minute).Format(time.RFC3339)},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := test.state
			if state.OwnerPID == os.Getppid() && !processExists(state.OwnerPID) {
				t.Skip("external PID checks require Linux /proc")
			}
			state.LastUpdateTime = now.Format(time.RFC3339)
			s := isolatedUpdateService(t, "binary", "1.0.0")
			if err := s.saveSettings(&Settings{LastUpdateStatus: state.Status}); err != nil {
				t.Fatal(err)
			}
			if err := s.writeRuntimeUpdateState(state); err != nil {
				t.Fatal(err)
			}
			if _, err := s.checkPreparationAllowed(); err != nil {
				t.Fatalf("abandoned state blocked next update: %v", err)
			}
			got, err := s.GetTaskStatus()
			if err != nil || got.Status != "failed" {
				t.Fatalf("recovered state = %+v, %v", got, err)
			}
			if _, ok := s.readRuntimeUpdateState(); ok {
				t.Fatal("abandoned state was not removed")
			}
		})
	}
}
