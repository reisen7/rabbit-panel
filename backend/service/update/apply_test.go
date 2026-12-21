package update

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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

func TestBinaryApplyScriptStagesReplacementBeforeStop(t *testing.T) {
	s := &Service{updateDir: t.TempDir()}
	script := s.renderBinaryApplyScript("/app/panel", "/update/panel", "rabbit-panel.service", "v2", "")
	copyAt := strings.Index(script, "cp \"$NEW_BIN\" \"$TMP_BIN\"")
	chmodAt := strings.Index(script, "chmod +x \"$TMP_BIN\"")
	stopAt := strings.Index(script, "systemctl stop \"$SERVICE_NAME\"\nSERVICE_STOPPED=1")
	if copyAt < 0 || copyAt >= chmodAt || chmodAt >= stopAt {
		t.Fatal("replacement must be copied and made executable before the service is stopped")
	}
}

func TestBinaryApplyScriptRollsBackOnlyAfterStoppingService(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable; cannot execute the generated systemd helper")
	}
	for _, tc := range []struct {
		name      string
		failure   string
		binary    string
		lastError string
		events    string
	}{
		{
			name: "successful update starts the new binary without rollback", binary: "new",
			events: "stop:old\nreset-failed:new\nstart:new\nis-active:new\n",
		},
		{
			name: "partial staging copy fails before stopping", failure: "copy", binary: "old",
			lastError: "copying replacement binary",
		},
		{
			name: "staging chmod fails before stopping", failure: "chmod", binary: "old",
			lastError: "making replacement binary executable",
		},
		{
			name: "failed stop does not trigger rollback", failure: "stop", binary: "old",
			lastError: "stopping service: rabbit-panel.service", events: "stop:old\n",
		},
		{
			name: "failed install rename restarts without overwriting the untouched binary", failure: "move", binary: "untouched",
			lastError: "replacing binary; previous binary untouched; rollback restart succeeded",
			events:    "stop:old\nreset-failed:untouched\nstart:untouched\n",
		},
		{
			name: "unexpected state write failure restores and restarts the old binary", failure: "state", binary: "old",
			lastError: "recording restart state; previous binary restored; rollback restart succeeded",
			events:    "stop:old\nreset-failed:old\nstart:old\n",
		},
		{
			name: "failed new start restores and restarts the old binary", failure: "start-new", binary: "old",
			lastError: "starting service: rabbit-panel.service; previous binary restored; rollback restart succeeded",
			events:    "stop:old\nreset-failed:new\nstart:new\nstop:new\nreset-failed:old\nstart:old\n",
		},
		{
			name: "log write failure during the exit trap does not interrupt recovery", failure: "log", binary: "old",
			lastError: "starting service: rabbit-panel.service; previous binary restored; rollback restart succeeded",
			events:    "stop:old\nreset-failed:new\nstart:new\nstop:new\nreset-failed:old\nstart:old\n",
		},
		{
			name: "service that fails the active check is rolled back", failure: "inactive", binary: "old",
			lastError: "verifying service is active: rabbit-panel.service; previous binary restored; rollback restart succeeded",
			events:    "stop:old\nreset-failed:new\nstart:new\nis-active:new\nstop:new\nreset-failed:old\nstart:old\n",
		},
		{
			name: "failed rollback restart is explicitly recorded", failure: "start-both", binary: "old",
			lastError: "starting service: rabbit-panel.service; previous binary restored; rollback restart failed",
			events:    "stop:old\nreset-failed:new\nstart:new\nstop:new\nreset-failed:old\nstart:old\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeBinaryApplyFixture(t, dir)
			script := (&Service{updateDir: "."}).renderBinaryApplyScript("./current binary", "./prepared binary", "rabbit-panel.service", "v2", "")
			if tc.failure == "log" {
				if err := exec.Command(sh, "-c", "test -c /dev/full").Run(); err != nil {
					t.Skip("/dev/full is unavailable to simulate log writes failing")
				}
				// Break the updater's own log descriptors as the failing start returns.
				script = strings.Replace(script, "set -eu\n", `set -eu
systemctl() {
  status=0
  command systemctl "$@" || status=$?
  if [ "$1" = start ] && [ "$status" -ne 0 ]; then
    exec >>/dev/full 2>&1
  fi
  return "$status"
}
`, 1)
			}
			writeApplyTestFile(t, filepath.Join(dir, "update.sh"), script)

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, sh, "-c", `PATH="$PWD/mock-bin:$PATH"; export PATH; exec sh ./update.sh`)
			cmd.Dir = dir
			cmd.Env = append(cmd.Environ(), "TEST_FAILURE="+tc.failure, "RABBIT_UPDATE_VERIFY_DELAY=0")
			output, err := cmd.CombinedOutput()
			wantSuccess := tc.lastError == ""
			if ctx.Err() != nil || (err == nil) != wantSuccess {
				log, _ := os.ReadFile(filepath.Join(dir, "update.log"))
				t.Fatalf("script exit: %v; output: %s; log: %s", err, output, log)
			}
			result, err := os.ReadFile(filepath.Join(dir, "update.result"))
			if err != nil {
				log, _ := os.ReadFile(filepath.Join(dir, "update.log"))
				t.Fatalf("read result: %v; script exit: %v; output: %s; log: %s", err, cmd.ProcessState, output, log)
			}
			status, clearPrepared := "failed", "false"
			if wantSuccess {
				status, clearPrepared = "success", "true"
			}
			for _, field := range []string{"status=" + status, "last_error=" + tc.lastError, "clear_prepared=" + clearPrepared} {
				if !strings.Contains("\n"+string(result), "\n"+field+"\n") {
					t.Errorf("missing %q in result:\n%s", field, result)
				}
			}
			if data, err := os.ReadFile(filepath.Join(dir, "systemctl.log")); err != nil || string(data) != tc.events {
				t.Errorf("systemctl events = %q (%v), want %q", data, err, tc.events)
			}
			currentBin := filepath.Join(dir, "current binary")
			if data, err := os.ReadFile(currentBin); err != nil || string(data) != tc.binary {
				t.Errorf("installed binary = %q (%v), want %q", data, err, tc.binary)
			}
			if runtime.GOOS != "windows" {
				if info, err := os.Stat(currentBin); err != nil {
					t.Errorf("stat installed binary: %v", err)
				} else if got := info.Mode().Perm(); got != 0755 {
					t.Errorf("installed binary mode = %04o, want 0755", got)
				}
			}
			if _, err := os.Stat(currentBin + ".new"); !os.IsNotExist(err) {
				t.Errorf("staged binary was not cleaned up: %v", err)
			}
		})
	}
}

func writeBinaryApplyFixture(t *testing.T, dir string) {
	t.Helper()
	binDir := filepath.Join(dir, "mock-bin")
	if err := os.Mkdir(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeApplyTestFile(t, filepath.Join(dir, "current binary"), "old")
	if err := os.Chmod(filepath.Join(dir, "current binary"), 0755); err != nil {
		t.Fatal(err)
	}
	writeApplyTestFile(t, filepath.Join(dir, "prepared binary"), "new")
	writeApplyTestFile(t, filepath.Join(dir, "systemctl.log"), "")
	writeApplyTestFile(t, filepath.Join(binDir, "cp"), `#!/bin/sh
if [ "$TEST_FAILURE" = copy ] && [ "$2" = "./current binary.new" ]; then
  printf partial >"$2"
  exit 1
fi
command -p cp "$@"
`)
	writeApplyTestFile(t, filepath.Join(binDir, "chmod"), `#!/bin/sh
if [ "$TEST_FAILURE" = chmod ] && [ "$2" = "./current binary.new" ]; then
  exit 1
fi
command -p chmod "$@"
`)
	writeApplyTestFile(t, filepath.Join(binDir, "mv"), `#!/bin/sh
if [ "$TEST_FAILURE" = move ] && [ "$2" = "./current binary.new" ]; then
  printf untouched >"$3"
  exit 1
fi
command -p mv "$@"
`)
	writeApplyTestFile(t, filepath.Join(binDir, "systemctl"), `#!/bin/sh
set -eu
if [ "$1" = is-active ]; then
  [ "$2" = --quiet ]
  [ "$3" = rabbit-panel.service ]
else
  [ "$2" = rabbit-panel.service ]
fi
binary=$(cat "./current binary")
printf '%s:%s\n' "$1" "$binary" >>systemctl.log
case "$1:$TEST_FAILURE" in
  stop:stop|start:start-both) exit 1 ;;
  stop:state) rm -f ./update.state; mkdir ./update.state ;;
  start:start-new|start:log|is-active:inactive) [ "$binary" = old ] ;;
esac
`)
}

func writeApplyTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestBinaryApplyScriptRejectsConcurrentHelperWithoutTouchingArtifacts(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	dir := t.TempDir()
	writeBinaryApplyFixture(t, dir)
	systemctl := filepath.Join(dir, "mock-bin", "systemctl")
	original, err := os.ReadFile(systemctl)
	if err != nil {
		t.Fatal(err)
	}
	writeApplyTestFile(t, systemctl, strings.Replace(string(original), "case \"$1:$TEST_FAILURE\" in", `if [ "$1" = stop ]; then
      : > helper-entered
      while [ ! -f helper-release ]; do sleep 0.05; done
    fi
    case "$1:$TEST_FAILURE" in`, 1))
	writeApplyTestFile(t, filepath.Join(dir, "update.sh"), (&Service{updateDir: "."}).renderBinaryApplyScript("./current binary", "./prepared binary", "rabbit-panel.service", "v2", ""))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	run := func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, sh, "-c", `PATH="$PWD/mock-bin:$PATH"; export PATH; exec sh ./update.sh`)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "TEST_FAILURE=", "RABBIT_UPDATE_VERIFY_DELAY=0")
		return cmd
	}
	first := run()
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- first.Wait() }()
	defer func() {
		cancel()
		_ = os.WriteFile(filepath.Join(dir, "helper-release"), nil, 0600)
	}()
	for {
		if _, err := os.Stat(filepath.Join(dir, "helper-entered")); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("first helper exited early: %v", err)
		case <-ctx.Done():
			t.Fatal("first helper did not enter stop")
		case <-time.After(20 * time.Millisecond):
		}
	}
	stateBefore, err := os.ReadFile(filepath.Join(dir, "update.state"))
	if err != nil {
		t.Fatal(err)
	}
	logBefore, err := os.ReadFile(filepath.Join(dir, "update.log"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := run().CombinedOutput()
	if err == nil || !strings.Contains(string(out), "an update task is already running") {
		t.Fatalf("second helper: %v %s", err, out)
	}
	stateAfter, _ := os.ReadFile(filepath.Join(dir, "update.state"))
	logAfter, _ := os.ReadFile(filepath.Join(dir, "update.log"))
	if string(stateBefore) != string(stateAfter) || string(logBefore) != string(logAfter) {
		t.Fatal("competing helper touched active artifacts")
	}
	if err := os.WriteFile(filepath.Join(dir, "helper-release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("first helper failed to exit")
	}
	data, err := os.ReadFile(filepath.Join(dir, "current binary"))
	if err != nil || string(data) != "new" {
		t.Fatalf("installation=%q %v", data, err)
	}
	// The first helper released the lock: a fresh script can now install again.
	writeApplyTestFile(t, filepath.Join(dir, "prepared binary"), "newer")
	if out, err := run().CombinedOutput(); err != nil {
		t.Fatalf("lock not released: %v %s", err, out)
	}
}
