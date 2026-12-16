package update

import (
	"os"
	"strconv"
	"strings"
)

type TaskStatus struct {
	Status          string   `json:"status"`
	Stage           string   `json:"stage"`
	Progress        int      `json:"progress"`
	ProgressKnown   bool     `json:"progress_known"`
	LastUpdateTime  string   `json:"last_update_time"`
	LastError       string   `json:"last_error"`
	LogLines        []string `json:"log_lines"`
	Prepared        bool     `json:"prepared"`
	PreparedVersion string   `json:"prepared_version"`
}

const updateLogTailLines = 80

func (s *Service) GetTaskStatus() (*TaskStatus, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if err := s.reconcileUpdateArtifacts(); err != nil {
		return nil, err
	}
	settings, err := s.loadSettings()
	if err != nil {
		return nil, err
	}

	if runtimeState, ok := s.readRuntimeUpdateState(); ok {
		return &TaskStatus{
			Status:          runtimeState.Status,
			Stage:           runtimeState.Stage,
			Progress:        runtimeState.Progress,
			ProgressKnown:   runtimeState.ProgressKnown,
			LastUpdateTime:  runtimeState.LastUpdateTime,
			LastError:       runtimeState.LastError,
			LogLines:        readLastLogLines(s.updateLogPath(), updateLogTailLines),
			Prepared:        runtimeState.Prepared || strings.TrimSpace(settings.PreparedBinaryPath) != "",
			PreparedVersion: runtimeState.PreparedVersion,
		}, nil
	}

	logLines := readLastLogLines(s.updateLogPath(), updateLogTailLines)
	stage, progress, progressKnown := deriveStage(logLines, settings.LastUpdateStatus)

	return &TaskStatus{
		Status:          settings.LastUpdateStatus,
		Stage:           stage,
		Progress:        progress,
		ProgressKnown:   progressKnown,
		LastUpdateTime:  settings.LastUpdateTime,
		LastError:       settings.LastUpdateError,
		LogLines:        logLines,
		Prepared:        strings.TrimSpace(settings.PreparedBinaryPath) != "",
		PreparedVersion: settings.PreparedVersion,
	}, nil
}

func readLastLogLines(path string, limit int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return []string{}
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			filtered = append(filtered, line)
		}
	}
	if len(filtered) <= limit {
		return filtered
	}
	return filtered[len(filtered)-limit:]
}

func deriveStage(lines []string, status string) (string, int, bool) {
	lines = extractCurrentRunLines(lines)
	progress, known := extractProgress(lines)
	stage := stageFromLog(lines, known)
	switch status {
	case "success":
		return "completed", 100, true
	case "downloaded":
		return "downloaded", 100, true
	case "failed":
		return "failed", progress, known
	case "applying":
		if stage == "pending" {
			stage = "applying"
		}
		return stage, 100, true
	case "running":
		if stage == "pending" {
			stage = "running"
		}
	}
	return stage, progress, known
}

// Later milestones outrank earlier ones, even when progress lines remain in the log.
func stageFromLog(lines []string, hasProgress bool) string {
	logText := strings.ToLower(strings.Join(lines, "\n"))
	contains := func(marker string) bool { return strings.Contains(logText, marker) }
	switch {
	case contains("service started"):
		return "restarting"
	case contains("binary replaced"):
		return "replacing"
	case contains("service stopped"):
		return "stopping"
	case contains("docker compose -f"):
		return "recreating"
	case contains("sha256 verified"):
		return "verifying"
	case hasProgress || contains("download url:") || contains("wget -o") || contains("curl ") || contains("fallback to wget"):
		return "downloading"
	case contains("binary update started") || contains("docker update started"):
		return "started"
	default:
		return "pending"
	}
}

func extractCurrentRunLines(lines []string) []string {
	lastStart := -1
	for i, line := range lines {
		if strings.Contains(line, "binary update started") || strings.Contains(line, "docker update started") {
			lastStart = i
		}
	}
	if lastStart >= 0 {
		return lines[lastStart:]
	}
	return lines
}

func extractProgress(lines []string) (int, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "PROGRESS:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "PROGRESS:"))
		n, err := strconv.Atoi(value)
		if err != nil {
			continue
		}
		if n < 0 {
			n = 0
		}
		if n > 100 {
			n = 100
		}
		return n, true
	}
	return 0, false
}
