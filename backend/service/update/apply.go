package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"rabbit-panel/internal/atomicfile"
)

func (s *Service) startDockerUpdate(deploy DeployConfig) error {
	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	script := fmt.Sprintf(`#!/bin/sh
set -eu
LOG_FILE=%s
mkdir -p "$(dirname "$LOG_FILE")"
: >"$LOG_FILE"
exec >>"$LOG_FILE" 2>&1
echo "[%s] docker update started"
PROJECT_DIR=%s
COMPOSE_FILE=%s
echo "project dir: $PROJECT_DIR"
echo "compose file: $COMPOSE_FILE"
if command -v docker >/dev/null 2>&1; then
  echo "using local docker cli"
  cd "$PROJECT_DIR"
  echo "docker compose pull"
  docker compose -f "$COMPOSE_FILE" pull
  echo "docker compose up -d"
  docker compose -f "$COMPOSE_FILE" up -d
else
  echo "Docker CLI is unavailable; install Docker with the Compose plugin before updating." >&2
  exit 1
fi
echo "docker update completed"
`, shellQuote(s.updateLogPath()), time.Now().Format(time.RFC3339), shellQuote(deploy.HostProjectDir), shellQuote(deploy.ComposeFile))

	scriptPath := s.updateScriptPath()
	if err := atomicfile.Write(scriptPath, []byte(script), 0700); err != nil {
		return err
	}

	s.updateStatusLocked("running", "")
	if err := s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:         "running",
		Stage:          "recreating",
		Progress:       0,
		ProgressKnown:  false,
		LastUpdateTime: time.Now().Format(time.RFC3339),
		OwnerPID:       os.Getpid(),
	}); err != nil {
		s.updateStatusLocked("failed", err.Error())
		return err
	}

	cmd := exec.Command("nohup", "sh", scriptPath)
	if err := cmd.Start(); err != nil {
		s.updateStatusLocked("failed", err.Error())
		s.clearRuntimeUpdateState()
		return err
	}
	go s.watchProcess(cmd)
	return nil
}

func (s *Service) applyBinaryUpdate(prepared *verifiedBinary, deploy DeployConfig) error {
	if err := s.checkApplyIdleLocked(); err != nil {
		return err
	}
	execPath, err := os.Executable()
	if err != nil {
		return err
	}
	execPath, err = filepath.Abs(execPath)
	if err != nil {
		return err
	}

	if err := os.Remove(s.updateResultPath()); err != nil && !os.IsNotExist(err) {
		return err
	}

	script := s.renderBinaryApplyScript(execPath, prepared.path, deploy.ServiceName, prepared.version, prepared.sha256)
	scriptPath := s.updateScriptPath()
	if err := atomicfile.Write(scriptPath, []byte(script), 0700); err != nil {
		return err
	}

	s.updateStatusLocked("applying", "")
	if err := s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:             "applying",
		Stage:              "applying",
		Progress:           100,
		ProgressKnown:      true,
		LastUpdateTime:     time.Now().Format(time.RFC3339),
		Prepared:           true,
		PreparedVersion:    prepared.version,
		PreparedBinaryPath: prepared.path,
		OwnerPID:           os.Getpid(),
	}); err != nil {
		s.updateStatusLocked("failed", err.Error())
		return err
	}

	if err := startDetachedUpdateScript(scriptPath); err != nil {
		s.updateStatusLocked("failed", err.Error())
		s.clearRuntimeUpdateState()
		return err
	}
	return nil
}

// renderBinaryApplyScript 生成无未引号 heredoc 展开风险的二进制替换脚本。
// 所有动态参数均通过单引号 shellQuote 传入变量，并用 printf '%s' 写入状态/结果文件；
// 替换前在脚本内再次校验 SHA-256 防止 TOCTOU 篡改。
func (s *Service) renderBinaryApplyScript(execPath, preparedPath, serviceName, preparedVersion, expectedSHA string) string {
	return fmt.Sprintf(`#!/bin/sh
set -eu
umask 077
LOG_FILE=%s
STATE_FILE=%s
RESULT_FILE=%s
PREPARED_VERSION=%s
PREPARED_BIN=%s
EXPECTED_SHA=%s
SERVICE_NAME=%s
CURRENT_BIN=%s
BACKUP_BIN="${CURRENT_BIN}.bak"
TMP_BIN="${CURRENT_BIN}.new"
NEW_BIN="$PREPARED_BIN"
SERVICE_STOPPED=0
BINARY_REPLACED=0
SERVICE_START_ATTEMPTED=0
mkdir -p "$(dirname "$LOG_FILE")"
LOCK_FILE="$(dirname "$STATE_FILE")/apply.lock"
LOCK_DIR=""
# flock releases automatically on exit (including a killed helper). Keep the
# inode instead of deleting a lock file while another process might open it.
if command -v flock >/dev/null 2>&1; then
  exec 9>"$LOCK_FILE"
  if ! flock -n 9; then echo "an update task is already running" >&2; exit 1; fi
else
  # Portable test/helper fallback: fail closed if a previous lock remains.
  LOCK_DIR="$LOCK_FILE.d"
  if ! mkdir "$LOCK_DIR"; then echo "an update task is already running (or stale lock)" >&2; exit 1; fi
  trap 'rmdir "$LOCK_DIR"' EXIT
fi
: >"$LOG_FILE"
exec >>"$LOG_FILE" 2>&1
now() {
  date --iso-8601=seconds 2>/dev/null || date -u "+%%Y-%%m-%%dT%%H:%%M:%%SZ"
}
STARTED_AT="$(now)"
sanitize() {
  printf '%%s' "$1" | tr '\n' ' ' | tr '\r' ' '
}
CURRENT_STAGE="initializing"
write_state() {
  status="$1"
  stage="$2"
  progress="$3"
  error_message="${4:-}"
  {
    printf 'status=%%s\n' "$status"
    printf 'stage=%%s\n' "$stage"
    printf 'progress=%%s\n' "$progress"
    printf 'progress_known=true\n'
    printf 'started_at=%%s\n' "$STARTED_AT"
    printf 'last_update_time=%%s\n' "$(now)"
    printf 'last_error=%%s\n' "$(sanitize "$error_message")"
    printf 'prepared=true\n'
    printf 'prepared_version=%%s\n' "$PREPARED_VERSION"
    printf 'prepared_binary_path=%%s\n' "$PREPARED_BIN"
    printf 'worker_pid=%%s\n' "$$"
  } >"$STATE_FILE.tmp" && [ ! -d "$STATE_FILE" ] && mv -f "$STATE_FILE.tmp" "$STATE_FILE"
}
write_result() {
  status="$1"
  error_message="${2:-}"
  clear_prepared="${3:-false}"
  printf 'status=%%s\nlast_update_time=%%s\nlast_error=%%s\nclear_prepared=%%s\n' \
    "$status" "$(now)" "$(sanitize "$error_message")" "$clear_prepared" >"$RESULT_FILE.tmp" &&
    mv -f "$RESULT_FILE.tmp" "$RESULT_FILE"
}
fail() {
  CURRENT_STAGE="$1"
  exit 1
}
rollback_service() {
  echo "rolling back update and restarting service"
  # Cancel any automatic restart of the replacement before restoring the binary.
  if [ "$SERVICE_START_ATTEMPTED" -eq 1 ] && ! systemctl stop "$SERVICE_NAME"; then
    CURRENT_STAGE="$CURRENT_STAGE; stopping replacement service failed"
  fi
  # The backup is in the same directory; rename avoids copying data on a full disk.
  if [ "$BINARY_REPLACED" -eq 0 ]; then
    restore_status="previous binary untouched"
  elif [ ! -f "$BACKUP_BIN" ]; then
    restore_status="backup missing"
  elif mv -f "$BACKUP_BIN" "$CURRENT_BIN"; then
    restore_status="previous binary restored"
  else
    restore_status="previous binary restore failed"
  fi

  systemctl reset-failed "$SERVICE_NAME" || true
  if systemctl start "$SERVICE_NAME"; then
    SERVICE_STOPPED=0
    restart_status="rollback restart succeeded"
  else
    restart_status="rollback restart failed"
  fi
  CURRENT_STAGE="$CURRENT_STAGE; $restore_status; $restart_status"
}
on_exit() {
  set +e
  code="$1"
  trap - EXIT
  if [ "$code" -ne 0 ]; then
    if [ "$SERVICE_STOPPED" -eq 1 ]; then
      rollback_service
    fi
    rm -f "$TMP_BIN" "$STATE_FILE.tmp" || echo "could not remove staged files"
    write_result failed "$CURRENT_STAGE" false || echo "could not record update failure"
    rm -f "$STATE_FILE" || echo "could not remove update state"
    printf '%%s\n' "$CURRENT_STAGE"
  fi
  if [ -n "$LOCK_DIR" ]; then rmdir "$LOCK_DIR" || true; fi
  exit "$code"
}
trap 'on_exit "$?"' EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
trap 'exit 129' HUP
printf '[%%s] applying downloaded update\n' %s
if [ ! -f "$NEW_BIN" ] || [ -L "$NEW_BIN" ]; then
  fail "prepared binary not found or invalid: $NEW_BIN"
fi
if [ -n "$EXPECTED_SHA" ] && command -v sha256sum >/dev/null 2>&1; then
  ACTUAL_SHA=$(sha256sum "$NEW_BIN" | awk '{print $1}')
  if [ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]; then
    fail "prepared binary sha256 mismatch before apply"
  fi
fi
write_state applying applying 100
printf 'current binary: %%s\n' "$CURRENT_BIN"
printf 'prepared binary: %%s\n' "$NEW_BIN"
CURRENT_STAGE="creating backup"
printf 'creating backup: %%s\n' "$BACKUP_BIN"
cp -p "$CURRENT_BIN" "$BACKUP_BIN"
echo "backup created"
CURRENT_STAGE="copying replacement binary"
cp "$NEW_BIN" "$TMP_BIN"
CURRENT_STAGE="preserving replacement binary ownership"
chown --reference="$CURRENT_BIN" "$TMP_BIN"
CURRENT_STAGE="making replacement binary executable"
chmod --reference="$CURRENT_BIN" "$TMP_BIN" 2>/dev/null || chmod +x "$TMP_BIN"
CURRENT_STAGE="stopping service: $SERVICE_NAME"
write_state applying stopping 100
printf 'stopping service: %%s\n' "$SERVICE_NAME"
systemctl stop "$SERVICE_NAME"
SERVICE_STOPPED=1
echo "service stopped"
CURRENT_STAGE="replacing binary"
mv -f "$TMP_BIN" "$CURRENT_BIN"
BINARY_REPLACED=1
echo "binary replaced"
CURRENT_STAGE="recording restart state"
write_state applying restarting 100
CURRENT_STAGE="starting service: $SERVICE_NAME"
printf 'starting service: %%s\n' "$SERVICE_NAME"
systemctl reset-failed "$SERVICE_NAME" || true
SERVICE_START_ATTEMPTED=1
systemctl start "$SERVICE_NAME"
CURRENT_STAGE="verifying service is active: $SERVICE_NAME"
sleep "${RABBIT_UPDATE_VERIFY_DELAY:-1}"
systemctl is-active --quiet "$SERVICE_NAME"
CURRENT_STAGE="recording update success"
write_result success "" true
SERVICE_STOPPED=0
echo "service started" || true
rm -f "$STATE_FILE" "$NEW_BIN" "$LOG_FILE" || echo "could not clean up update files" || true
echo "update apply completed" || true
`,
		shellQuote(s.updateLogPath()),
		shellQuote(s.updateStatePath()),
		shellQuote(s.updateResultPath()),
		shellQuote(preparedVersion),
		shellQuote(preparedPath),
		shellQuote(expectedSHA),
		shellQuote(serviceName),
		shellQuote(execPath),
		shellQuote(time.Now().Format(time.RFC3339)),
	)
}

func (s *Service) watchProcess(cmd *exec.Cmd) {
	if err := cmd.Wait(); err != nil {
		message := lastUpdateLogError(s.updateLogPath())
		if message == "" {
			message = err.Error()
		}
		s.stateMu.Lock()
		s.updateStatusLocked("failed", message)
		s.clearRuntimeUpdateState()
		s.stateMu.Unlock()
		return
	}
	s.stateMu.Lock()
	s.updateStatusLocked("success", "")
	_ = os.Remove(s.updateLogPath())
	s.clearRuntimeUpdateState()
	s.stateMu.Unlock()
}

func lastUpdateLogError(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func ensureSystemctlAvailable() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("binary auto update only supports linux, current os is %s", runtime.GOOS)
	}
	if _, err := exec.LookPath("flock"); err != nil {
		return errors.New("flock is required for binary update apply")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemctl not found; binary auto update requires running Rabbit Panel as a systemd service")
	}
	return nil
}

func normalizeSystemdServiceName(serviceName string) string {
	serviceName = strings.TrimSpace(serviceName)
	if serviceName == "" {
		return "rabbit-panel.service"
	}
	if strings.Contains(serviceName, ".") {
		return serviceName
	}
	return serviceName + ".service"
}

func startDetachedUpdateScript(scriptPath string) error {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return errors.New("systemd-run is required for binary update apply")
	}

	unitName := fmt.Sprintf("rabbit-panel-updater-%d", time.Now().UnixNano())
	args := []string{"--unit", unitName}
	if delay := os.Getenv("RABBIT_UPDATE_VERIFY_DELAY"); delay != "" {
		args = append(args, "--setenv=RABBIT_UPDATE_VERIFY_DELAY="+delay)
	}
	cmd := exec.Command("systemd-run", append(args, "/bin/sh", scriptPath)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("failed to start updater helper: %s", message)
	}
	return nil
}
