package update

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	dockerUpdateTimeout     = 10 * time.Minute
	applyWorkerStartupGrace = 30 * time.Second
	downloadMaxLifetime     = binaryDownloadTimeout + 2*time.Minute
	applyMaxLifetime        = 15 * time.Minute
	missingPreparedMessage  = "prepared update package is missing; please download it again"
)

// Reconcile in order: an external installer can supersede both prepared and in-flight state.
// Callers must hold stateMu.
func (s *Service) reconcileUpdateArtifacts() error {
	if err := s.reconcileExternalUpdateResult(); err != nil {
		return err
	}
	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	if err := s.reconcilePreparedBinaryState(settings); err != nil {
		return err
	}
	return s.reconcileRuntimeUpdateState(settings)
}

func (s *Service) reconcileExternalUpdateResult() error {
	result, ok := s.readExternalUpdateResult()
	if !ok {
		return nil
	}

	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	settings.LastUpdateStatus = strings.TrimSpace(result.Status)
	settings.LastUpdateError = strings.TrimSpace(result.LastError)
	settings.LastUpdateTime = strings.TrimSpace(result.LastUpdateTime)
	if settings.LastUpdateTime == "" {
		settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	}
	// 安全策略：绝不从外部结果文件导入 prepared_binary_path 或 prepared_version，
	// 仅允许清空已准备状态，防止外部篡改结果文件劫持待替换二进制路径。
	if result.ClearPrepared {
		settings.clearPreparedBinary()
	}
	if err := s.saveSettings(settings); err != nil {
		return err
	}

	if result.Status == "success" {
		_ = os.Remove(s.updateLogPath())
	}
	s.clearRuntimeUpdateState()
	_ = os.Remove(s.updateResultPath())
	return nil
}

func (s *Service) reconcilePreparedBinaryState(settings *Settings) error {
	preparedPath := strings.TrimSpace(settings.PreparedBinaryPath)
	if preparedPath == "" {
		return nil
	}
	if isPathWithinDir(preparedPath, s.updateBinaryDir()) {
		if info, err := os.Lstat(preparedPath); err == nil && info.Mode().IsRegular() {
			return nil
		}
	}
	settings.clearPreparedBinary()
	if settings.LastUpdateStatus == "downloaded" || settings.LastUpdateStatus == "applying" {
		settings.LastUpdateStatus = "failed"
		settings.LastUpdateError = missingPreparedMessage
		settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	}
	s.clearRuntimeUpdateState()
	return s.saveSettings(settings)
}

func (s *Service) reconcileRuntimeUpdateState(settings *Settings) error {
	state, ok := s.readRuntimeUpdateState()
	if !ok {
		if settings.LastUpdateStatus == "running" || settings.LastUpdateStatus == "applying" {
			if s.DetectDeployConfig().Mode == "docker" && settings.LastUpdateStatus == "running" {
				return nil
			}
			settings.LastUpdateStatus = "failed"
			if strings.TrimSpace(settings.LastUpdateError) == "" {
				settings.LastUpdateError = "previous update task was interrupted"
			}
			settings.LastUpdateTime = time.Now().Format(time.RFC3339)
			return s.saveSettings(settings)
		}
		return nil
	}

	switch state.Status {
	case "running":
		if !s.updateTaskStillActiveLocked(state) {
			if s.DetectDeployConfig().Mode == "docker" {
				return s.markInterruptedUpdate(settings, "previous docker update task did not complete")
			}
			return s.markInterruptedUpdate(settings, "previous download task was interrupted")
		}
	case "applying":
		if !s.updateTaskStillActiveLocked(state) {
			return s.markInterruptedUpdate(settings, "previous apply task was interrupted")
		}
	case "downloaded":
		if preparedPath := strings.TrimSpace(state.PreparedBinaryPath); preparedPath != "" {
			if _, err := os.Stat(preparedPath); err != nil {
				return s.markMissingPreparedUpdate(settings)
			}
		}
	}

	return nil
}

func (s *Service) markInterruptedUpdate(settings *Settings, message string) error {
	settings.LastUpdateStatus = "failed"
	settings.LastUpdateError = message
	settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	s.clearRuntimeUpdateState()
	return s.saveSettings(settings)
}

func (s *Service) markMissingPreparedUpdate(settings *Settings) error {
	settings.clearPreparedBinary()
	settings.LastUpdateStatus = "failed"
	settings.LastUpdateError = missingPreparedMessage
	settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	s.clearRuntimeUpdateState()
	return s.saveSettings(settings)
}

func (state runtimeUpdateState) taskStartTime() string {
	if state.StartedAt != "" {
		return state.StartedAt
	}
	// Existing state files predate the separate task start timestamp.
	return state.LastUpdateTime
}

// updateTaskStillActiveLocked requires stateMu to read the in-process activity marker.
func (s *Service) updateTaskStillActiveLocked(state runtimeUpdateState) bool {
	switch state.Status {
	case "running":
		if s.DetectDeployConfig().Mode == "docker" {
			return !timestampOlderThan(state.LastUpdateTime, dockerUpdateTimeout)
		}
		if timestampOlderThan(state.taskStartTime(), downloadMaxLifetime) {
			return false
		}
		if state.OwnerPID == os.Getpid() {
			return s.binaryDownloadActive
		}
		return processExists(state.OwnerPID)
	case "applying":
		if timestampOlderThan(state.taskStartTime(), applyMaxLifetime) {
			return false
		}
		if state.WorkerPID != 0 {
			return processExists(state.WorkerPID)
		}
		return (state.OwnerPID == os.Getpid() || processExists(state.OwnerPID)) && !timestampOlderThan(state.taskStartTime(), applyWorkerStartupGrace)
	default:
		return false
	}
}

func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	if pid == os.Getpid() {
		return true
	}
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
	return err == nil
}

func (s *Service) reconcileDockerUpdateStatus(settings *Settings, currentVersion, latestVersion string) (bool, error) {
	if settings.LastUpdateStatus != "running" {
		return false, nil
	}

	if currentVersion != "" && currentVersion != "dev" && latestVersion != "" {
		cmp, err := compareVersions(currentVersion, latestVersion)
		if err == nil && cmp >= 0 {
			settings.LastUpdateStatus = "success"
			settings.LastUpdateError = ""
			settings.LastUpdateTime = time.Now().Format(time.RFC3339)
			if err := s.saveSettings(settings); err != nil {
				return false, err
			}
			_ = os.Remove(s.updateLogPath())
			s.clearRuntimeUpdateState()
			return true, nil
		}
	}

	if timestampOlderThan(settings.LastUpdateTime, dockerUpdateTimeout) {
		settings.LastUpdateStatus = "failed"
		if strings.TrimSpace(settings.LastUpdateError) == "" {
			settings.LastUpdateError = "previous docker update task did not complete"
		}
		settings.LastUpdateTime = time.Now().Format(time.RFC3339)
		if err := s.saveSettings(settings); err != nil {
			return false, err
		}
		s.clearRuntimeUpdateState()
		return true, nil
	}

	return false, nil
}

func timestampOlderThan(value string, duration time.Duration) bool {
	if strings.TrimSpace(value) == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return true
	}
	return time.Since(t) > duration
}
