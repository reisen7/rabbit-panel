package update

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

type CheckResult struct {
	CurrentVersion   string `json:"current_version"`
	CurrentCommit    string `json:"current_commit"`
	CurrentBuildTime string `json:"current_build_time"`
	LatestVersion    string `json:"latest_version"`
	HasUpdate        bool   `json:"has_update"`
	DeployMode       string `json:"deploy_mode"`
	Image            string `json:"image"`
	ImageTag         string `json:"image_tag"`
	CanUpdate        bool   `json:"can_update"`
	IgnoredVersion   string `json:"ignored_version"`
	Ignored          bool   `json:"ignored"`
	ReleaseURL       string `json:"release_url"`
	ReleaseNotes     string `json:"release_notes"`
	Message          string `json:"message"`
	LastCheckTime    string `json:"last_check_time"`
	LastUpdateTime   string `json:"last_update_time"`
	LastUpdateStatus string `json:"last_update_status"`
	LastUpdateError  string `json:"last_update_error"`
}

const updateCheckDisabledEnv = "RABBIT_UPDATE_CHECK_DISABLED"

func (s *Service) Check(ctx context.Context, force bool) (*CheckResult, error) {
	settings, err := s.reconciledSettings()
	if err != nil {
		return nil, err
	}
	if updateCheckDisabled() {
		result := s.checkSnapshot(s.DetectDeployConfig(), settings)
		result.Message = "update check is disabled"
		return result, nil
	}

	manifest, err := s.getManifest(ctx, force)
	if err != nil {
		return nil, err
	}
	deploy := s.DetectDeployConfig()
	current, latest := normalizeVersion(s.buildInfo.Version), normalizeVersion(manifest.Version)
	settings, err = s.recordVersionCheck(deploy, current, latest)
	if err != nil {
		return nil, err
	}

	result := s.checkSnapshot(deploy, settings)
	result.LatestVersion = manifest.Version
	result.CanUpdate = canUpdate(deploy)
	result.IgnoredVersion = settings.IgnoredVersion
	result.Ignored = settings.IgnoredVersion != "" && normalizeVersion(settings.IgnoredVersion) == latest
	result.HasUpdate = !result.Ignored && newerReleaseAvailable(current, latest)
	result.ReleaseURL = manifest.ReleaseURL
	result.ReleaseNotes = manifest.ReleaseNotes
	result.Message = buildUpdateMessage(result.CurrentVersion, result.LatestVersion, result.HasUpdate, result.Ignored)
	return result, nil
}

func (s *Service) reconciledSettings() (*Settings, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if err := s.reconcileUpdateArtifacts(); err != nil {
		return nil, err
	}
	return s.loadSettings()
}

func (s *Service) recordVersionCheck(deploy DeployConfig, current, latest string) (*Settings, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	// A download or ignore request may have completed while Check waited for the manifest.
	settings, err := s.loadSettings()
	if err != nil {
		return nil, err
	}
	if deploy.Mode == "docker" {
		updated, err := s.reconcileDockerUpdateStatus(settings, current, latest)
		if err != nil {
			return nil, err
		}
		if updated {
			settings, err = s.loadSettings()
			if err != nil {
				return nil, err
			}
		}
	}
	settings.LastCheckTime = time.Now().Format(time.RFC3339)
	if err := s.saveSettings(settings); err != nil {
		log.Printf("save update settings failed: %v", err)
	}
	return settings, nil
}

func (s *Service) checkSnapshot(deploy DeployConfig, settings *Settings) *CheckResult {
	return &CheckResult{
		CurrentVersion:   s.buildInfo.Version,
		CurrentCommit:    s.buildInfo.Commit,
		CurrentBuildTime: s.buildInfo.BuildTime,
		DeployMode:       deploy.Mode,
		Image:            deploy.Image,
		ImageTag:         deploy.ImageTag,
		LastCheckTime:    settings.LastCheckTime,
		LastUpdateTime:   settings.LastUpdateTime,
		LastUpdateStatus: settings.LastUpdateStatus,
		LastUpdateError:  settings.LastUpdateError,
	}
}

func newerReleaseAvailable(current, latest string) bool {
	if current == "" || current == "dev" || latest == "" {
		return false
	}
	comparison, err := compareVersions(current, latest)
	return err == nil && comparison < 0
}

func updateCheckDisabled() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(updateCheckDisabledEnv)))
	return value == "true" || value == "1" || value == "yes" || value == "on"
}

func buildUpdateMessage(currentVersion, latestVersion string, hasUpdate, ignored bool) string {
	if normalizeVersion(currentVersion) == "dev" {
		return fmt.Sprintf("Current version is dev, latest release is %s", latestVersion)
	}
	if ignored {
		return fmt.Sprintf("Latest version %s is ignored", latestVersion)
	}
	if hasUpdate {
		return fmt.Sprintf("Found new version %s", latestVersion)
	}
	return "Already on the latest version"
}

func normalizeVersion(version string) string {
	version = strings.TrimSpace(version)
	return strings.TrimPrefix(version, "v")
}

func compareVersions(current, latest string) (int, error) {
	curParts, err := parseVersion(normalizeVersion(current))
	if err != nil {
		return 0, err
	}
	latestParts, err := parseVersion(normalizeVersion(latest))
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if curParts[i] < latestParts[i] {
			return -1, nil
		}
		if curParts[i] > latestParts[i] {
			return 1, nil
		}
	}
	return 0, nil
}

func parseVersion(version string) ([3]int, error) {
	var result [3]int
	parts := strings.Split(version, ".")
	for i := 0; i < len(parts) && i < 3; i++ {
		part := parts[i]
		for idx, ch := range part {
			if ch < '0' || ch > '9' {
				part = part[:idx]
				break
			}
		}
		if part == "" {
			return result, fmt.Errorf("invalid version: %s", version)
		}
		value, err := strconv.Atoi(part)
		if err != nil {
			return result, err
		}
		result[i] = value
	}
	return result, nil
}
