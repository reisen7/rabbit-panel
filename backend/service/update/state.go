package update

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"rabbit-panel/internal/atomicfile"
	filerepo "rabbit-panel/repository/file"
)

type runtimeUpdateState struct {
	Status             string
	Stage              string
	Progress           int
	ProgressKnown      bool
	StartedAt          string
	LastUpdateTime     string
	LastError          string
	Prepared           bool
	PreparedVersion    string
	PreparedBinaryPath string
	OwnerPID           int
	WorkerPID          int
}

type Settings filerepo.UpdateSettingsRecord

type externalUpdateResult struct {
	Status         string
	LastUpdateTime string
	LastError      string
	ClearPrepared  bool
}

func resolveUpdateDir() string {
	dir := strings.TrimSpace(os.Getenv("RABBIT_UPDATE_DIR"))
	if dir == "" {
		dir = "./data/update"
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

func (s *Service) ensureUpdateDir() error {
	if s.updateDir == "" {
		s.updateDir = resolveUpdateDir()
	}
	if err := os.MkdirAll(s.updateDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(s.updateDir, 0700)
	return nil
}

func (s *Service) updateLogPath() string {
	return filepath.Join(s.updateDir, "update.log")
}

func (s *Service) updateScriptPath() string {
	return filepath.Join(s.updateDir, "update.sh")
}

func (s *Service) updateBinaryDir() string {
	return filepath.Join(s.updateDir, "bin")
}

func (s *Service) updateStatePath() string {
	return filepath.Join(s.updateDir, "update.state")
}

func (s *Service) updateResultPath() string {
	return filepath.Join(s.updateDir, "update.result")
}

func (s *Service) IgnoreVersion(version string) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	settings.IgnoredVersion = strings.TrimSpace(version)
	clearFailure := settings.IgnoredVersion != "" && settings.LastUpdateStatus == "failed" && !s.hasPendingUpdateTask()
	if clearFailure {
		settings.LastUpdateStatus = ""
		settings.LastUpdateError = ""
		settings.LastUpdateTime = ""
	}
	if err := s.saveSettings(settings); err != nil {
		return err
	}
	if clearFailure {
		for _, path := range []string{s.updateLogPath(), s.updateStatePath(), s.updateResultPath()} {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("remove stale update artifact %q: %v", path, err)
			}
		}
	}
	return nil
}

func (s *Service) hasPendingUpdateTask() bool {
	state, ok := s.readRuntimeUpdateState()
	return s.binaryDownloadActive || ok && (state.Status == "downloaded" || s.updateTaskStillActiveLocked(state))
}

func (s *Service) ClearIgnoredVersion() error {
	return s.IgnoreVersion("")
}

func (s *Service) ClearUpdateState() error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if err := s.reconcileExternalUpdateResult(); err != nil {
		return err
	}
	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	if state, ok := s.readRuntimeUpdateState(); s.binaryDownloadActive || ok && s.updateTaskStillActiveLocked(state) {
		return errors.New("cannot clear update state while an update task is still running")
	}

	_ = os.RemoveAll(s.updateBinaryDir())
	_ = os.Remove(s.updateLogPath())
	_ = os.Remove(s.updateStatePath())
	_ = os.Remove(s.updateResultPath())
	settings.LastUpdateTime = ""
	settings.LastUpdateStatus = ""
	settings.LastUpdateError = ""
	settings.clearPreparedBinary()
	return s.saveSettings(settings)
}

func (s *Service) loadSettings() (*Settings, error) {
	record, err := s.fileRepo.LoadUpdateSettings()
	if err != nil {
		return nil, err
	}
	settings := Settings(*record)
	return &settings, nil
}

func (s *Service) saveSettings(settings *Settings) error {
	record := filerepo.UpdateSettingsRecord(*settings)
	return s.fileRepo.SaveUpdateSettings(&record)
}

func (settings *Settings) clearPreparedBinary() {
	settings.PreparedBinaryPath = ""
	settings.PreparedVersion = ""
	settings.PreparedSHA256 = ""
}

func (s *Service) updateStatus(status, errMsg string) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.updateStatusLocked(status, errMsg)
}

func (s *Service) updateStatusLocked(status, errMsg string) {
	settings, err := s.loadSettings()
	if err != nil {
		log.Printf("load update settings failed: %v", err)
		return
	}
	settings.LastUpdateStatus = status
	settings.LastUpdateError = errMsg
	settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	if err := s.saveSettings(settings); err != nil {
		log.Printf("save update status failed: %v", err)
	}
}

func (s *Service) writeRuntimeUpdateState(state runtimeUpdateState) error {
	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	content := fmt.Sprintf(
		"status=%s\nstage=%s\nprogress=%d\nprogress_known=%t\nstarted_at=%s\nlast_update_time=%s\nlast_error=%s\nprepared=%t\nprepared_version=%s\nprepared_binary_path=%s\nowner_pid=%d\nworker_pid=%d\n",
		state.Status,
		state.Stage,
		state.Progress,
		state.ProgressKnown,
		state.StartedAt,
		state.LastUpdateTime,
		state.LastError,
		state.Prepared,
		state.PreparedVersion,
		state.PreparedBinaryPath,
		state.OwnerPID,
		state.WorkerPID,
	)
	return atomicfile.Write(s.updateStatePath(), []byte(content), 0600)
}

func (s *Service) readRuntimeUpdateState() (runtimeUpdateState, bool) {
	data, err := os.ReadFile(s.updateStatePath())
	if err != nil {
		return runtimeUpdateState{}, false
	}
	state := runtimeUpdateState{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "=") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		key, value := parts[0], parts[1]
		switch key {
		case "status":
			state.Status = value
		case "stage":
			state.Stage = value
		case "progress":
			if n, err := strconv.Atoi(value); err == nil {
				state.Progress = n
			}
		case "progress_known":
			state.ProgressKnown = value == "true"
		case "last_update_time":
			state.LastUpdateTime = value
		case "started_at":
			state.StartedAt = value
		case "last_error":
			state.LastError = value
		case "prepared":
			state.Prepared = value == "true"
		case "prepared_version":
			state.PreparedVersion = value
		case "prepared_binary_path":
			state.PreparedBinaryPath = value
		case "owner_pid":
			if n, err := strconv.Atoi(value); err == nil {
				state.OwnerPID = n
			}
		case "worker_pid":
			if n, err := strconv.Atoi(value); err == nil {
				state.WorkerPID = n
			}
		}
	}
	if state.Status == "" {
		return runtimeUpdateState{}, false
	}
	return state, true
}

func (s *Service) clearRuntimeUpdateState() {
	_ = os.Remove(s.updateStatePath())
}

func (s *Service) readExternalUpdateResult() (externalUpdateResult, bool) {
	data, err := os.ReadFile(s.updateResultPath())
	if err != nil {
		return externalUpdateResult{}, false
	}
	result := externalUpdateResult{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "=") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		key, value := parts[0], parts[1]
		switch key {
		case "status":
			result.Status = value
		case "last_update_time":
			result.LastUpdateTime = value
		case "last_error":
			result.LastError = value
		case "clear_prepared":
			result.ClearPrepared = value == "true"
		}
	}
	if result.Status == "" {
		return externalUpdateResult{}, false
	}
	return result, true
}
