package service

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"rabbit-panel/repository"
)

const (
	updateManifestURL         = "https://reisen7.github.io/rabbit-panel/latest.json"
	updateManifestFallbackURL = "https://raw.githubusercontent.com/reisen7/rabbit-panel/gh-pages/latest.json"
	updateManifestMirrorURL   = "https://cdn.jsdelivr.net/gh/reisen7/rabbit-panel@gh-pages/latest.json"

	// When set to true, the update check (manifest fetch) is skipped entirely.
	updateCheckDisabledEnv = "RABBIT_UPDATE_CHECK_DISABLED"
)

// UpdateManifestPublicKey 为 Ed25519 公钥（hex 或 base64），可通过 -ldflags 注入或
// RABBIT_UPDATE_PUBLIC_KEY 环境变量提供。配置后，二进制在线更新强制校验 manifest 签名。
var UpdateManifestPublicKey = ""

type BuildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
}

type DeployConfig struct {
	Mode           string `json:"mode"`
	Image          string `json:"image"`
	ImageTag       string `json:"image_tag"`
	HostProjectDir string `json:"host_project_dir"`
	ComposeFile    string `json:"compose_file"`
	ServiceName    string `json:"service_name"`
}

type UpdateManifest struct {
	Version      string            `json:"version"`
	VersionNoV   string            `json:"version_number"`
	ReleaseURL   string            `json:"release_url"`
	ReleaseName  string            `json:"release_name"`
	ReleaseNotes string            `json:"release_notes"`
	PublishedAt  string            `json:"published_at"`
	DockerImage  string            `json:"docker_image"`
	DockerTag    string            `json:"docker_tag"`
	DockerTags   []string          `json:"docker_tags"`
	Assets       map[string]string `json:"assets"`
	SHA256       map[string]string `json:"sha256"`
	Signature    string            `json:"signature,omitempty"`
}

type UpdateCheckResult struct {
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

type UpdateTaskStatus struct {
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

type runtimeUpdateState struct {
	Status             string
	Stage              string
	Progress           int
	ProgressKnown      bool
	LastUpdateTime     string
	LastError          string
	Prepared           bool
	PreparedVersion    string
	PreparedBinaryPath string
	OwnerPID           int
	WorkerPID          int
}

type UpdateSettings struct {
	IgnoredVersion     string `json:"ignored_version"`
	LastCheckTime      string `json:"last_check_time"`
	LastUpdateTime     string `json:"last_update_time"`
	LastUpdateStatus   string `json:"last_update_status"`
	LastUpdateError    string `json:"last_update_error"`
	PreparedBinaryPath string `json:"prepared_binary_path"`
	PreparedVersion    string `json:"prepared_version"`
	PreparedSHA256     string `json:"prepared_sha256,omitempty"`
}

type externalUpdateResult struct {
	Status         string
	LastUpdateTime string
	LastError      string
	ClearPrepared  bool
}

type UpdateService struct {
	fileRepo       repository.IFileRepository
	buildInfo      BuildInfo
	httpClient     *http.Client
	downloadClient *http.Client
	updateDir      string
	mu             sync.Mutex // 外层操作锁：串行化 PrepareUpdate / ApplyPreparedUpdate
	stateMu        sync.Mutex // 内层状态锁：串行化所有 settings/state/result 读写（锁序严格为 mu -> stateMu）

	manifestMu           sync.Mutex
	manifestCache        *manifestCacheEntry
	manifestInflight     *manifestFetch
	manifestFetchTimeout time.Duration
	manifestSuccessTTL   time.Duration
	manifestFailureTTL   time.Duration
}

type manifestCacheEntry struct {
	manifest  *UpdateManifest
	err       error
	expiresAt time.Time
}

type manifestFetch struct {
	done     chan struct{}
	manifest *UpdateManifest
	err      error
}

func NewUpdateService(fileRepo repository.IFileRepository, buildInfo BuildInfo) *UpdateService {
	updateDir := resolveUpdateDir()
	return &UpdateService{
		fileRepo:  fileRepo,
		buildInfo: buildInfo,
		updateDir: updateDir,
		httpClient: &http.Client{
			Timeout: 20 * time.Second,
		},
		// Binary downloads can take much longer than manifest checks.
		// We rely on request contexts to bound download duration and forbid HTTPS -> HTTP downgrades on redirects.
		downloadClient: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
					return fmt.Errorf("refusing redirect downgrade from https to %s", req.URL.Scheme)
				}
				return nil
			},
		},
		manifestFetchTimeout: 10 * time.Second,
		manifestSuccessTTL:   10 * time.Minute,
		manifestFailureTTL:   time.Minute,
	}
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

func (s *UpdateService) ensureUpdateDir() error {
	if s.updateDir == "" {
		s.updateDir = resolveUpdateDir()
	}
	if err := os.MkdirAll(s.updateDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(s.updateDir, 0700)
	return nil
}

func (s *UpdateService) updateLogPath() string {
	return filepath.Join(s.updateDir, "update.log")
}

func (s *UpdateService) updateScriptPath() string {
	return filepath.Join(s.updateDir, "update.sh")
}

func (s *UpdateService) updateBinaryDir() string {
	return filepath.Join(s.updateDir, "bin")
}

func (s *UpdateService) updateStatePath() string {
	return filepath.Join(s.updateDir, "update.state")
}

func (s *UpdateService) updateResultPath() string {
	return filepath.Join(s.updateDir, "update.result")
}

func (s *UpdateService) GetBuildInfo() BuildInfo {
	return s.buildInfo
}

func (s *UpdateService) DetectDeployConfig() DeployConfig {
	mode := strings.TrimSpace(os.Getenv("RABBIT_DEPLOY_MODE"))
	if mode == "" {
		mode = detectContainerMode()
	}
	if mode != "docker" && mode != "binary" {
		mode = "binary"
	}

	return DeployConfig{
		Mode:           mode,
		Image:          getEnv("RABBIT_IMAGE", "reisen7/rabbit-panel"),
		ImageTag:       getEnv("RABBIT_IMAGE_TAG", "latest"),
		HostProjectDir: getEnv("RABBIT_HOST_PROJECT_DIR", "/opt/rabbit-panel"),
		ComposeFile:    getEnv("RABBIT_COMPOSE_FILE", "docker-compose.deploy.yml"),
		ServiceName:    getEnv("RABBIT_SERVICE_NAME", "rabbit-panel"),
	}
}

func (s *UpdateService) Check(ctx context.Context, force bool) (*UpdateCheckResult, error) {
	s.stateMu.Lock()
	if err := s.reconcileUpdateArtifacts(); err != nil {
		s.stateMu.Unlock()
		return nil, err
	}
	settings, err := s.loadSettings()
	s.stateMu.Unlock()
	if err != nil {
		return nil, err
	}

	if updateCheckDisabled() {
		deploy := s.DetectDeployConfig()
		return &UpdateCheckResult{
			CurrentVersion:   s.buildInfo.Version,
			CurrentCommit:    s.buildInfo.Commit,
			CurrentBuildTime: s.buildInfo.BuildTime,
			LatestVersion:    "",
			HasUpdate:        false,
			DeployMode:       deploy.Mode,
			Image:            deploy.Image,
			ImageTag:         deploy.ImageTag,
			CanUpdate:        false,
			Message:          "update check is disabled",
			LastCheckTime:    settings.LastCheckTime,
			LastUpdateTime:   settings.LastUpdateTime,
			LastUpdateStatus: settings.LastUpdateStatus,
			LastUpdateError:  settings.LastUpdateError,
		}, nil
	}

	manifest, err := s.getManifest(ctx, force)
	if err != nil {
		return nil, err
	}

	deploy := s.DetectDeployConfig()
	currentVersion := normalizeVersion(s.buildInfo.Version)
	latestVersion := normalizeVersion(manifest.Version)

	s.stateMu.Lock()
	// 重新加载最新配置，避免覆盖 getManifest 期间并发发生的更新状态变更
	settings, err = s.loadSettings()
	if err != nil {
		s.stateMu.Unlock()
		return nil, err
	}
	if deploy.Mode == "docker" {
		if updated, err := s.reconcileDockerUpdateStatus(settings, currentVersion, latestVersion); err != nil {
			s.stateMu.Unlock()
			return nil, err
		} else if updated {
			settings, err = s.loadSettings()
			if err != nil {
				s.stateMu.Unlock()
				return nil, err
			}
		}
	}

	hasUpdate := false
	if currentVersion != "" && currentVersion != "dev" && latestVersion != "" {
		cmp, cmpErr := compareVersions(currentVersion, latestVersion)
		hasUpdate = cmpErr == nil && cmp < 0
	}

	ignored := settings.IgnoredVersion != "" && normalizeVersion(settings.IgnoredVersion) == latestVersion
	if ignored || currentVersion == "dev" {
		hasUpdate = false
	}

	settings.LastCheckTime = time.Now().Format(time.RFC3339)
	if err := s.saveSettings(settings); err != nil {
		log.Printf("save update settings failed: %v", err)
	}
	result := &UpdateCheckResult{
		CurrentVersion:   s.buildInfo.Version,
		CurrentCommit:    s.buildInfo.Commit,
		CurrentBuildTime: s.buildInfo.BuildTime,
		LatestVersion:    manifest.Version,
		HasUpdate:        hasUpdate,
		DeployMode:       deploy.Mode,
		Image:            deploy.Image,
		ImageTag:         deploy.ImageTag,
		CanUpdate:        canUpdate(deploy),
		IgnoredVersion:   settings.IgnoredVersion,
		Ignored:          ignored,
		ReleaseURL:       manifest.ReleaseURL,
		ReleaseNotes:     manifest.ReleaseNotes,
		Message:          buildUpdateMessage(s.buildInfo.Version, manifest.Version, hasUpdate, ignored),
		LastCheckTime:    settings.LastCheckTime,
		LastUpdateTime:   settings.LastUpdateTime,
		LastUpdateStatus: settings.LastUpdateStatus,
		LastUpdateError:  settings.LastUpdateError,
	}
	s.stateMu.Unlock()

	return result, nil
}

func (s *UpdateService) IgnoreVersion(version string) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	settings.IgnoredVersion = strings.TrimSpace(version)
	return s.saveSettings(settings)
}

func (s *UpdateService) ClearIgnoredVersion() error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	settings.IgnoredVersion = ""
	return s.saveSettings(settings)
}

func (s *UpdateService) ClearUpdateState() error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if err := s.reconcileExternalUpdateResult(); err != nil {
		return err
	}
	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	if state, ok := s.readRuntimeUpdateState(); ok && updateTaskStillActive(state) {
		return errors.New("cannot clear update state while an update task is still running")
	}

	_ = os.RemoveAll(s.updateBinaryDir())
	_ = os.Remove(s.updateLogPath())
	_ = os.Remove(s.updateStatePath())
	_ = os.Remove(s.updateResultPath())
	settings.LastUpdateTime = ""
	settings.LastUpdateStatus = ""
	settings.LastUpdateError = ""
	settings.PreparedBinaryPath = ""
	settings.PreparedVersion = ""
	settings.PreparedSHA256 = ""
	return s.saveSettings(settings)
}

func (s *UpdateService) StartUpdate(ctx context.Context) error {
	return s.PrepareUpdate(ctx)
}

func (s *UpdateService) PrepareUpdate(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.stateMu.Lock()
	if err := s.ensureUpdateDir(); err != nil {
		s.stateMu.Unlock()
		return err
	}
	if err := s.reconcileUpdateArtifacts(); err != nil {
		s.stateMu.Unlock()
		return err
	}

	deploy := s.DetectDeployConfig()
	if deploy.Mode == "docker" && !canUpdate(deploy) {
		s.stateMu.Unlock()
		return errors.New("current Docker deployment uses a fixed image tag; switch to latest or update manually")
	}
	if deploy.Mode != "docker" && deploy.Mode != "binary" {
		s.stateMu.Unlock()
		return errors.New("unsupported deploy mode for update")
	}
	activeState, active := s.readRuntimeUpdateState()
	if active && (activeState.Status == "running" || activeState.Status == "applying") {
		s.stateMu.Unlock()
		return errors.New("an update task is already running")
	}
	s.stateMu.Unlock()

	if deploy.Mode == "binary" {
		manifest, err := s.fetchManifestForUpdate(ctx)
		if err != nil {
			return err
		}
		s.stateMu.Lock()
		defer s.stateMu.Unlock()
		return s.prepareBinaryUpdate(ctx, manifest, deploy)
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.startDockerUpdate(deploy)
}

func (s *UpdateService) ApplyPreparedUpdate() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	if err := s.reconcileUpdateArtifacts(); err != nil {
		return err
	}

	deploy := s.DetectDeployConfig()
	if deploy.Mode != "binary" {
		return errors.New("apply update is only supported for binary deployment")
	}
	if err := ensureSystemctlAvailable(); err != nil {
		return err
	}
	deploy.ServiceName = normalizeSystemdServiceName(deploy.ServiceName)

	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	preparedPath := strings.TrimSpace(settings.PreparedBinaryPath)
	if preparedPath == "" {
		return errors.New("no prepared update package available")
	}
	if !isPathWithinDir(preparedPath, s.updateBinaryDir()) {
		return errors.New("prepared update package path is outside trusted update directory")
	}
	if err := validateUpdateVersion(settings.PreparedVersion); err != nil {
		return err
	}
	info, err := os.Lstat(preparedPath)
	if err != nil {
		settings.PreparedBinaryPath = ""
		settings.PreparedVersion = ""
		settings.PreparedSHA256 = ""
		settings.LastUpdateStatus = "failed"
		settings.LastUpdateError = "prepared update package is missing; please download it again"
		settings.LastUpdateTime = time.Now().Format(time.RFC3339)
		_ = s.saveSettings(settings)
		s.clearRuntimeUpdateState()
		return errors.New("prepared update package is missing; please download it again")
	}
	if !info.Mode().IsRegular() {
		return errors.New("prepared update package must be a regular file")
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(settings.PreparedSHA256))
	if !isValidSHA256Hex(expectedSHA) {
		return errors.New("prepared update package missing valid sha256; please download it again")
	}
	actualSHA, err := fileSHA256(preparedPath)
	if err != nil {
		return fmt.Errorf("verify prepared binary failed: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
		return errors.New("prepared update package sha256 mismatch; refusing to apply")
	}

	return s.applyBinaryUpdate(preparedPath, deploy, settings.PreparedVersion, expectedSHA)
}

func (s *UpdateService) GetTaskStatus() (*UpdateTaskStatus, error) {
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
		return &UpdateTaskStatus{
			Status:          runtimeState.Status,
			Stage:           runtimeState.Stage,
			Progress:        runtimeState.Progress,
			ProgressKnown:   runtimeState.ProgressKnown,
			LastUpdateTime:  runtimeState.LastUpdateTime,
			LastError:       runtimeState.LastError,
			LogLines:        readLastLogLines(s.updateLogPath(), 80),
			Prepared:        runtimeState.Prepared || strings.TrimSpace(settings.PreparedBinaryPath) != "",
			PreparedVersion: runtimeState.PreparedVersion,
		}, nil
	}

	logLines := readLastLogLines(s.updateLogPath(), 80)
	stage, progress, progressKnown := deriveStage(logLines, settings.LastUpdateStatus)

	return &UpdateTaskStatus{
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

func (s *UpdateService) loadSettings() (*UpdateSettings, error) {
	record, err := s.fileRepo.LoadUpdateSettings()
	if err != nil {
		return nil, err
	}
	return &UpdateSettings{
		IgnoredVersion:     record.IgnoredVersion,
		LastCheckTime:      record.LastCheckTime,
		LastUpdateTime:     record.LastUpdateTime,
		LastUpdateStatus:   record.LastUpdateStatus,
		LastUpdateError:    record.LastUpdateError,
		PreparedBinaryPath: record.PreparedBinaryPath,
		PreparedVersion:    record.PreparedVersion,
		PreparedSHA256:     record.PreparedSHA256,
	}, nil
}

func (s *UpdateService) saveSettings(settings *UpdateSettings) error {
	return s.fileRepo.SaveUpdateSettings(&repository.UpdateSettingsRecord{
		IgnoredVersion:     settings.IgnoredVersion,
		LastCheckTime:      settings.LastCheckTime,
		LastUpdateTime:     settings.LastUpdateTime,
		LastUpdateStatus:   settings.LastUpdateStatus,
		LastUpdateError:    settings.LastUpdateError,
		PreparedBinaryPath: settings.PreparedBinaryPath,
		PreparedVersion:    settings.PreparedVersion,
		PreparedSHA256:     settings.PreparedSHA256,
	})
}

func (s *UpdateService) updateStatus(status, errMsg string) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.updateStatusLocked(status, errMsg)
}

func (s *UpdateService) updateStatusLocked(status, errMsg string) {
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

func (s *UpdateService) getManifest(ctx context.Context, force bool) (*UpdateManifest, error) {
	s.manifestMu.Lock()
	if !force && s.manifestCache != nil && time.Now().Before(s.manifestCache.expiresAt) {
		cached := s.manifestCache
		s.manifestMu.Unlock()
		return cached.manifest, cached.err
	}
	if s.manifestInflight != nil {
		fetch := s.manifestInflight
		s.manifestMu.Unlock()
		select {
		case <-fetch.done:
			return fetch.manifest, fetch.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	fetch := &manifestFetch{done: make(chan struct{})}
	s.manifestInflight = fetch
	s.manifestMu.Unlock()

	var (
		manifest *UpdateManifest
		err      error
		finished bool
	)
	defer func() {
		if !finished {
			fetch.err = errors.New("manifest fetch aborted unexpectedly")
		}
		// 先在锁内清理 manifestInflight 并写入缓存，再 close(fetch.done) 唤醒等待者，
		// 避免 panic 或竞态导致等待者永久阻塞或二次命中陈旧 inflight。
		s.manifestMu.Lock()
		if s.manifestInflight == fetch {
			s.manifestInflight = nil
		}
		if finished {
			ttl := s.manifestFailureTTL
			if err == nil {
				ttl = s.manifestSuccessTTL
			}
			s.manifestCache = &manifestCacheEntry{manifest: manifest, err: err, expiresAt: time.Now().Add(ttl)}
		}
		s.manifestMu.Unlock()
		close(fetch.done)
	}()

	fetchCtx, cancel := context.WithTimeout(context.Background(), s.manifestFetchTimeout)
	manifest, err = s.fetchManifest(fetchCtx)
	cancel()
	fetch.manifest, fetch.err = manifest, err
	finished = true

	return manifest, err
}

func (s *UpdateService) fetchManifest(ctx context.Context) (*UpdateManifest, error) {
	return s.fetchManifestWithOptions(ctx, true)
}

// fetchManifestForUpdate 拉取用于实际二进制更新的 manifest：
// 若配置了 Ed25519 公钥，则允许所有镜像源（随后强制验签）；
// 若尚未配置公钥，则仅向官方主/备源拉取，不信任第三方 CDN 镜像。
func (s *UpdateService) fetchManifestForUpdate(ctx context.Context) (*UpdateManifest, error) {
	_, hasKey, err := resolveUpdatePublicKey()
	if err != nil {
		return nil, err
	}
	return s.fetchManifestWithOptions(ctx, hasKey)
}

func (s *UpdateService) fetchManifestWithOptions(ctx context.Context, allowMirror bool) (*UpdateManifest, error) {
	primaryURL := getEnv("RABBIT_UPDATE_MANIFEST_URL", updateManifestURL)
	fallbackURL := getEnv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", updateManifestFallbackURL)
	mirrorURL := ""
	if allowMirror {
		mirrorURL = getEnv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", updateManifestMirrorURL)
		if lower := strings.ToLower(strings.TrimSpace(mirrorURL)); lower == "off" || lower == "-" {
			mirrorURL = ""
		}
	}

	var urls []string
	seen := make(map[string]bool)
	for _, manifestURL := range []string{primaryURL, fallbackURL, mirrorURL} {
		manifestURL = strings.TrimSpace(manifestURL)
		if manifestURL == "" || seen[manifestURL] {
			continue
		}
		seen[manifestURL] = true
		urls = append(urls, manifestURL)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type fetchResult struct {
		manifest *UpdateManifest
		err      error
	}
	results := make(chan fetchResult, len(urls))
	for _, manifestURL := range urls {
		go func(url string) {
			manifest, err := s.fetchManifestFromURL(ctx, url)
			select {
			case results <- fetchResult{manifest: manifest, err: err}:
			case <-ctx.Done():
			}
		}(manifestURL)
	}

	var errs []string
	for range urls {
		select {
		case res := <-results:
			if res.err == nil {
				cancel()
				return res.manifest, nil
			}
			errs = append(errs, res.err.Error())
		case <-ctx.Done():
			return nil, fmt.Errorf("failed to fetch update manifest: %s", ctx.Err())
		}
	}

	return nil, fmt.Errorf("failed to fetch update manifest: %s", strings.Join(errs, "; "))
}

func (s *UpdateService) fetchManifestFromURL(ctx context.Context, manifestURL string) (*UpdateManifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "rabbit-panel")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request manifest from %s failed: %w", manifestURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("request manifest from %s failed: %s %s", manifestURL, resp.Status, strings.TrimSpace(string(body)))
	}

	var manifest UpdateManifest
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return nil, fmt.Errorf("decode manifest from %s failed: %w", manifestURL, err)
	}
	if manifest.Version == "" {
		return nil, fmt.Errorf("manifest from %s missing version", manifestURL)
	}
	return &manifest, nil
}

func (s *UpdateService) prepareBinaryUpdate(ctx context.Context, manifest *UpdateManifest, deploy DeployConfig) error {
	if err := validateUpdateVersion(manifest.Version); err != nil {
		return err
	}
	if err := verifyManifestForUpdate(manifest); err != nil {
		return err
	}
	assetURL, assetName, archKey, err := findBinaryAsset(manifest.Assets)
	if err != nil {
		return err
	}
	expectedSHA, err := requireManifestSHA(manifest, archKey)
	if err != nil {
		return err
	}

	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	binDir := s.updateBinaryDir()
	if err := os.MkdirAll(binDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(binDir, 0700)
	downloadPath := filepath.Join(binDir, assetName)
	if !isPathWithinDir(downloadPath, binDir) {
		return fmt.Errorf("invalid release asset filename: %s", assetName)
	}
	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	if previousPath := strings.TrimSpace(settings.PreparedBinaryPath); previousPath != "" && previousPath != downloadPath && isPathWithinDir(previousPath, binDir) {
		_ = os.Remove(previousPath)
	}
	_ = os.Remove(s.updateResultPath())
	settings.PreparedBinaryPath = ""
	settings.PreparedVersion = ""
	settings.PreparedSHA256 = ""
	settings.LastUpdateStatus = "running"
	settings.LastUpdateError = ""
	settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	if err := s.saveSettings(settings); err != nil {
		return err
	}
	s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:         "running",
		Stage:          "downloading",
		Progress:       0,
		ProgressKnown:  false,
		LastUpdateTime: settings.LastUpdateTime,
		OwnerPID:       os.Getpid(),
	})

	go func() {
		downloadCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()

		if err := s.downloadBinaryWithProgress(downloadCtx, assetURL, downloadPath, expectedSHA); err != nil {
			s.stateMu.Lock()
			s.updateStatusLocked("failed", err.Error())
			s.clearRuntimeUpdateState()
			s.stateMu.Unlock()
			return
		}

		s.stateMu.Lock()
		defer s.stateMu.Unlock()
		nextSettings, err := s.loadSettings()
		if err != nil {
			s.updateStatusLocked("failed", err.Error())
			return
		}
		nextSettings.PreparedBinaryPath = downloadPath
		nextSettings.PreparedVersion = manifest.Version
		nextSettings.PreparedSHA256 = expectedSHA
		nextSettings.LastUpdateStatus = "downloaded"
		nextSettings.LastUpdateError = ""
		nextSettings.LastUpdateTime = time.Now().Format(time.RFC3339)
		if err := s.saveSettings(nextSettings); err != nil {
			s.updateStatusLocked("failed", err.Error())
			s.clearRuntimeUpdateState()
			return
		}
		s.writeRuntimeUpdateState(runtimeUpdateState{
			Status:             "downloaded",
			Stage:              "downloaded",
			Progress:           100,
			ProgressKnown:      true,
			LastUpdateTime:     nextSettings.LastUpdateTime,
			Prepared:           true,
			PreparedVersion:    nextSettings.PreparedVersion,
			PreparedBinaryPath: nextSettings.PreparedBinaryPath,
			OwnerPID:           os.Getpid(),
		})
	}()

	return nil
}

func (s *UpdateService) startDockerUpdate(deploy DeployConfig) error {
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
  echo "using docker:cli helper container"
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "$PROJECT_DIR":"$PROJECT_DIR" -w "$PROJECT_DIR" docker:cli sh -c 'docker compose -f "$1" pull && docker compose -f "$1" up -d' _ "$COMPOSE_FILE"
fi
echo "docker update completed"
`, shellQuote(s.updateLogPath()), time.Now().Format(time.RFC3339), shellQuote(deploy.HostProjectDir), shellQuote(deploy.ComposeFile))

	scriptPath := s.updateScriptPath()
	if err := atomicWriteFile(scriptPath, []byte(script), 0700); err != nil {
		return err
	}

	s.updateStatusLocked("running", "")
	s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:         "running",
		Stage:          "recreating",
		Progress:       0,
		ProgressKnown:  false,
		LastUpdateTime: time.Now().Format(time.RFC3339),
		OwnerPID:       os.Getpid(),
	})
	cmd := exec.Command("nohup", "sh", scriptPath)
	if err := cmd.Start(); err != nil {
		s.updateStatusLocked("failed", err.Error())
		s.clearRuntimeUpdateState()
		return err
	}
	go s.watchProcess(cmd)
	return nil
}

func (s *UpdateService) applyBinaryUpdate(preparedPath string, deploy DeployConfig, preparedVersion, expectedSHA string) error {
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

	script := s.renderBinaryApplyScript(execPath, preparedPath, deploy.ServiceName, preparedVersion, expectedSHA)
	scriptPath := s.updateScriptPath()
	if err := atomicWriteFile(scriptPath, []byte(script), 0700); err != nil {
		return err
	}

	s.updateStatusLocked("applying", "")
	s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:             "applying",
		Stage:              "applying",
		Progress:           100,
		ProgressKnown:      true,
		LastUpdateTime:     time.Now().Format(time.RFC3339),
		Prepared:           true,
		PreparedVersion:    preparedVersion,
		PreparedBinaryPath: preparedPath,
		OwnerPID:           os.Getpid(),
	})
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
func (s *UpdateService) renderBinaryApplyScript(execPath, preparedPath, serviceName, preparedVersion, expectedSHA string) string {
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
mkdir -p "$(dirname "$LOG_FILE")"
: >"$LOG_FILE"
exec >>"$LOG_FILE" 2>&1
now() {
  date --iso-8601=seconds 2>/dev/null || date "+%%Y-%%m-%%dT%%H:%%M:%%S%%z"
}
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
    printf 'last_update_time=%%s\n' "$(now)"
    printf 'last_error=%%s\n' "$(sanitize "$error_message")"
    printf 'prepared=true\n'
    printf 'prepared_version=%%s\n' "$PREPARED_VERSION"
    printf 'prepared_binary_path=%%s\n' "$PREPARED_BIN"
    printf 'worker_pid=%%s\n' "$$"
  } >"$STATE_FILE"
}
write_result() {
  status="$1"
  error_message="${2:-}"
  clear_prepared="${3:-false}"
  {
    printf 'status=%%s\n' "$status"
    printf 'last_update_time=%%s\n' "$(now)"
    printf 'last_error=%%s\n' "$(sanitize "$error_message")"
    printf 'clear_prepared=%%s\n' "$clear_prepared"
  } >"$RESULT_FILE"
}
fail() {
  message="${1:-update apply failed}"
  write_result failed "$message" false
  rm -f "$STATE_FILE"
  printf '%%s\n' "$message"
  exit 1
}
trap 'code=$?; if [ "$code" -ne 0 ] && [ ! -f "$RESULT_FILE" ]; then write_result failed "$CURRENT_STAGE" false; rm -f "$STATE_FILE"; printf "%%s\n" "$CURRENT_STAGE"; fi' EXIT
printf '[%%s] applying downloaded update\n' %s
CURRENT_BIN=%s
BACKUP_BIN="${CURRENT_BIN}.bak"
TMP_BIN="${CURRENT_BIN}.new"
NEW_BIN="$PREPARED_BIN"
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
cp "$CURRENT_BIN" "$BACKUP_BIN"
echo "backup created"
CURRENT_STAGE="stopping service: $SERVICE_NAME"
write_state applying stopping 100
printf 'stopping service: %%s\n' "$SERVICE_NAME"
systemctl stop "$SERVICE_NAME"
echo "service stopped"
CURRENT_STAGE="replacing binary"
echo "preparing replacement binary"
cp "$NEW_BIN" "$TMP_BIN"
chmod +x "$TMP_BIN"
mv -f "$TMP_BIN" "$CURRENT_BIN"
echo "binary replaced"
CURRENT_STAGE="starting service: $SERVICE_NAME"
write_state applying restarting 100
printf 'starting service: %%s\n' "$SERVICE_NAME"
systemctl reset-failed "$SERVICE_NAME" || true
if ! systemctl start "$SERVICE_NAME"; then
  echo "service start failed, rolling back"
  cp "$BACKUP_BIN" "$CURRENT_BIN"
  chmod +x "$CURRENT_BIN"
  systemctl reset-failed "$SERVICE_NAME" || true
  systemctl start "$SERVICE_NAME" || true
  fail "service start failed after replacement, rollback attempted"
fi
echo "service started"
CURRENT_STAGE="completed"
write_result success "" true
rm -f "$STATE_FILE" "$NEW_BIN" "$LOG_FILE"
echo "update apply completed"
`,
		shellQuote(s.updateLogPath()),
		shellQuote(s.updateStatePath()),
		shellQuote(s.updateResultPath()),
		shellQuote(preparedVersion),
		shellQuote(preparedPath),
		shellQuote(expectedSHA),
		shellQuote(serviceName),
		shellQuote(time.Now().Format(time.RFC3339)),
		shellQuote(execPath),
	)
}

func (s *UpdateService) downloadBinaryWithProgress(ctx context.Context, downloadURL, outputPath, expectedSHA string) error {
	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	logFile, err := os.OpenFile(s.updateLogPath(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer logFile.Close()

	writeLog := func(format string, args ...interface{}) {
		fmt.Fprintf(logFile, format+"\n", args...)
	}
	cleanupOutput := true
	defer func() {
		if cleanupOutput {
			_ = os.Remove(outputPath)
		}
	}()

	writeLog("[%s] binary update started", time.Now().Format(time.RFC3339))

	urls := []string{downloadURL}
	if proxied := applyDownloadProxy(downloadURL, os.Getenv("RABBIT_UPDATE_DOWNLOAD_PROXY")); proxied != downloadURL {
		urls = []string{proxied, downloadURL}
	}

	var lastErr error
	for _, url := range urls {
		writeLog("download url: %s", url)
		if err := s.downloadBinaryAttempt(ctx, url, outputPath, expectedSHA, writeLog); err != nil {
			writeLog("download via %s failed: %v", url, err)
			lastErr = err
			_ = os.Remove(outputPath)
			continue
		}
		cleanupOutput = false
		return nil
	}
	return lastErr
}

func (s *UpdateService) downloadBinaryAttempt(ctx context.Context, downloadURL, outputPath, expectedSHA string, writeLog func(string, ...interface{})) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "rabbit-panel")

	resp, err := s.downloadClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("download failed: %s %s", resp.Status, strings.TrimSpace(string(body)))
	}

	totalSize := resp.ContentLength
	writeLog("content length: %d", totalSize)
	writeLog("PROGRESS:0")
	s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:         "running",
		Stage:          "downloading",
		Progress:       0,
		ProgressKnown:  totalSize > 0,
		LastUpdateTime: time.Now().Format(time.RFC3339),
		OwnerPID:       os.Getpid(),
	})

	out, err := os.OpenFile(outputPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	defer out.Close()

	hasher := newSHA256Writer()
	reader := io.TeeReader(resp.Body, hasher)
	buf := make([]byte, 64*1024)
	var downloaded int64
	lastPercent := -1

	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			downloaded += int64(n)
			if totalSize > 0 {
				percent := int(downloaded * 100 / totalSize)
				if percent > 100 {
					percent = 100
				}
				if percent != lastPercent {
					writeLog("PROGRESS:%d", percent)
					s.writeRuntimeUpdateState(runtimeUpdateState{
						Status:         "running",
						Stage:          "downloading",
						Progress:       percent,
						ProgressKnown:  true,
						LastUpdateTime: time.Now().Format(time.RFC3339),
						OwnerPID:       os.Getpid(),
					})
					lastPercent = percent
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}

	writeLog("PROGRESS:100")
	s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:         "running",
		Stage:          "verifying",
		Progress:       100,
		ProgressKnown:  true,
		LastUpdateTime: time.Now().Format(time.RFC3339),
		OwnerPID:       os.Getpid(),
	})
	if err := out.Chmod(0755); err != nil {
		return err
	}
	writeLog("download completed")
	writeLog("binary chmod +x completed")

	if !isValidSHA256Hex(expectedSHA) {
		return errors.New("missing valid expected sha256")
	}
	writeLog("verifying sha256")
	actualSHA := hasher.Sum()
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(strings.ToLower(strings.TrimSpace(expectedSHA)))) != 1 {
		return fmt.Errorf("sha256 mismatch: expected %s got %s", expectedSHA, actualSHA)
	}
	writeLog("sha256 verified")

	return nil
}

func isValidSHA256Hex(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for _, c := range sha {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func requireManifestSHA(manifest *UpdateManifest, archKey string) (string, error) {
	sha := strings.ToLower(strings.TrimSpace(manifest.SHA256[archKey]))
	if !isValidSHA256Hex(sha) {
		return "", fmt.Errorf("manifest missing valid sha256 for %s, refusing to update", archKey)
	}
	return sha, nil
}

func applyDownloadProxy(rawURL, proxy string) string {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		return rawURL
	}
	lowerProxy := strings.ToLower(proxy)
	if !strings.HasPrefix(lowerProxy, "https://") && !strings.HasPrefix(lowerProxy, "http://") {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Hostname(), "github.com") {
		return rawURL
	}
	return strings.TrimRight(proxy, "/") + "/" + rawURL
}

func (s *UpdateService) watchProcess(cmd *exec.Cmd) {
	if err := cmd.Wait(); err != nil {
		s.stateMu.Lock()
		s.updateStatusLocked("failed", err.Error())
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

func detectContainerMode() string {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "docker"
	}
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		content := strings.ToLower(string(data))
		for _, keyword := range []string{"docker", "containerd", "kubepods", "podman", "lxc"} {
			if strings.Contains(content, keyword) {
				return "docker"
			}
		}
	}
	return "binary"
}

func canUpdate(deploy DeployConfig) bool {
	if deploy.Mode == "binary" {
		return runtime.GOOS == "linux"
	}
	if deploy.Mode == "docker" && strings.EqualFold(strings.TrimSpace(deploy.ImageTag), "latest") {
		return true
	}
	return false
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

func findBinaryAsset(assets map[string]string) (string, string, string, error) {
	arch, err := currentReleaseArch()
	if err != nil {
		return "", "", "", err
	}
	downloadURL, ok := assets[arch]
	downloadURL = sanitizeManifestValue(downloadURL)
	if !ok || downloadURL == "" {
		return "", "", "", fmt.Errorf("no release asset found for %s", arch)
	}
	assetName, err := validateAssetDownloadURL(downloadURL)
	if err != nil {
		return "", "", "", err
	}
	return downloadURL, assetName, arch, nil
}

// validateAssetDownloadURL 强制二进制下载地址为 HTTPS 且位于受信的官方发布域名白名单内，
// 同时校验提取出的文件名不含路径穿越字符。
func validateAssetDownloadURL(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid release asset url: %w", err)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("release asset url must use https: %s", rawURL)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("release asset url must not contain userinfo")
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if !isAllowedAssetHost(host) {
		return "", fmt.Errorf("release asset host %q is not in trusted allowlist", host)
	}
	assetName := path.Base(parsed.Path)
	if assetName == "" || assetName == "." || assetName == ".." || assetName == "/" ||
		strings.ContainsAny(assetName, `/\`) || strings.Contains(assetName, "..") {
		return "", fmt.Errorf("invalid release asset filename: %q", assetName)
	}
	return assetName, nil
}

func isAllowedAssetHost(host string) bool {
	if host == "" {
		return false
	}
	switch host {
	case "github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"github-releases.githubusercontent.com":
		return true
	}
	if extra := strings.TrimSpace(os.Getenv("RABBIT_UPDATE_ALLOWED_HOSTS")); extra != "" {
		for _, item := range strings.Split(extra, ",") {
			if h := strings.ToLower(strings.TrimSpace(item)); h != "" && h == host {
				return true
			}
		}
	}
	return false
}

// validateUpdateVersion 校验版本号字符串不含换行或 shell 特殊字符。
func validateUpdateVersion(version string) error {
	v := strings.TrimSpace(version)
	if v == "" || len(v) > 64 {
		return fmt.Errorf("invalid update version: %q", version)
	}
	for _, r := range v {
		isOK := (r >= '0' && r <= '9') ||
			(r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			r == '.' || r == '-' || r == '_' || r == '+'
		if !isOK {
			return fmt.Errorf("invalid character in update version: %q", version)
		}
	}
	return nil
}

// isPathWithinDir 确认 targetPath 严格位于 baseDir 内部（拒绝穿越到外部路径）。
func isPathWithinDir(targetPath, baseDir string) bool {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func fileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// manifestSigningPayload 构造规范、确定性的 manifest 签名原文，供 Ed25519 签发与验签共用。
func manifestSigningPayload(m *UpdateManifest) []byte {
	keys := make([]string, 0, len(m.SHA256))
	for k := range m.SHA256 {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("rabbit-panel-manifest-v1\n")
	b.WriteString("version=")
	b.WriteString(strings.TrimSpace(m.Version))
	b.WriteByte('\n')
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(strings.ToLower(strings.TrimSpace(m.SHA256[k])))
		b.WriteByte('=')
		b.WriteString(sanitizeManifestValue(m.Assets[k]))
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// SignManifest 使用 Ed25519 私钥为 manifest 生成 base64 签名。
func SignManifest(m *UpdateManifest, privKey ed25519.PrivateKey) string {
	sig := ed25519.Sign(privKey, manifestSigningPayload(m))
	return base64.StdEncoding.EncodeToString(sig)
}

// VerifyManifestSignature 使用 Ed25519 公钥校验 manifest 签名。
func VerifyManifestSignature(m *UpdateManifest, pubKey ed25519.PublicKey) error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	if len(pubKey) != ed25519.PublicKeySize {
		return errors.New("invalid ed25519 public key size")
	}
	rawSig := strings.TrimSpace(m.Signature)
	if rawSig == "" {
		return errors.New("manifest missing cryptographic signature, refusing to update")
	}
	sig, err := base64.StdEncoding.DecodeString(rawSig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("manifest signature format invalid, refusing to update")
	}
	if !ed25519.Verify(pubKey, manifestSigningPayload(m), sig) {
		return errors.New("manifest signature verification failed, refusing to update")
	}
	return nil
}

func resolveUpdatePublicKey() (ed25519.PublicKey, bool, error) {
	raw := strings.TrimSpace(os.Getenv("RABBIT_UPDATE_PUBLIC_KEY"))
	if raw == "" {
		raw = strings.TrimSpace(UpdateManifestPublicKey)
	}
	if raw == "" {
		return nil, false, nil
	}
	if len(raw) == ed25519.PublicKeySize*2 {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == ed25519.PublicKeySize {
			return ed25519.PublicKey(decoded), true, nil
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, false, errors.New("invalid update manifest public key configuration")
	}
	return ed25519.PublicKey(decoded), true, nil
}

func verifyManifestForUpdate(m *UpdateManifest) error {
	pubKey, configured, err := resolveUpdatePublicKey()
	if err != nil {
		return err
	}
	if !configured {
		return nil
	}
	return VerifyManifestSignature(m, pubKey)
}

func currentReleaseArch() (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("binary auto update only supports linux, current os is %s", runtime.GOOS)
	}
	switch runtime.GOARCH {
	case "amd64":
		return "linux-amd64", nil
	case "arm64":
		return "linux-arm64", nil
	case "arm":
		return "linux-armv7", nil
	default:
		return "", fmt.Errorf("unsupported architecture: %s", runtime.GOARCH)
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func getEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func updateCheckDisabled() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(updateCheckDisabledEnv)))
	return value == "true" || value == "1" || value == "yes" || value == "on"
}

func ensureSystemctlAvailable() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("binary auto update only supports linux, current os is %s", runtime.GOOS)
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
	stage := "pending"
	progress := 0
	progressKnown := false
	joined := strings.ToLower(strings.Join(lines, "\n"))
	if p, ok := extractProgress(lines); ok {
		progress = p
		progressKnown = true
		stage = "downloading"
	}

	switch {
	case stage == "pending" && (strings.Contains(joined, "binary update started") || strings.Contains(joined, "docker update started")):
		stage = "started"
	}
	switch {
	case progressKnown || strings.Contains(joined, "download url:"):
		stage = "downloading"
	case strings.Contains(joined, "wget -o") || strings.Contains(joined, "curl ") || strings.Contains(joined, "fallback to wget"):
		stage = "downloading"
	}
	switch {
	case strings.Contains(joined, "sha256 verified"):
		stage = "verifying"
	}
	switch {
	case strings.Contains(joined, "service stopped"):
		stage = "stopping"
	case strings.Contains(joined, "docker compose -f"):
		stage = "recreating"
	}
	switch {
	case strings.Contains(joined, "binary replaced"):
		stage = "replacing"
	}
	switch {
	case strings.Contains(joined, "service started"):
		stage = "restarting"
	}

	if status == "success" {
		return "completed", 100, true
	}
	if status == "downloaded" {
		return "downloaded", 100, true
	}
	if status == "applying" {
		if stage == "pending" {
			stage = "applying"
		}
		return stage, 100, true
	}
	if status == "failed" {
		if !progressKnown {
			progress = 0
		}
		return "failed", progress, progressKnown
	}
	if status == "running" && !progressKnown {
		if stage == "pending" {
			stage = "running"
		}
		return stage, 0, false
	}
	return stage, progress, progressKnown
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

func (s *UpdateService) writeRuntimeUpdateState(state runtimeUpdateState) {
	if err := s.ensureUpdateDir(); err != nil {
		return
	}
	content := fmt.Sprintf(
		"status=%s\nstage=%s\nprogress=%d\nprogress_known=%t\nlast_update_time=%s\nlast_error=%s\nprepared=%t\nprepared_version=%s\nprepared_binary_path=%s\nowner_pid=%d\nworker_pid=%d\n",
		state.Status,
		state.Stage,
		state.Progress,
		state.ProgressKnown,
		state.LastUpdateTime,
		state.LastError,
		state.Prepared,
		state.PreparedVersion,
		state.PreparedBinaryPath,
		state.OwnerPID,
		state.WorkerPID,
	)
	_ = atomicWriteFile(s.updateStatePath(), []byte(content), 0600)
}

func (s *UpdateService) readRuntimeUpdateState() (runtimeUpdateState, bool) {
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

func (s *UpdateService) clearRuntimeUpdateState() {
	_ = os.Remove(s.updateStatePath())
}

func (s *UpdateService) reconcileUpdateArtifacts() error {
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

func (s *UpdateService) reconcileExternalUpdateResult() error {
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
		settings.PreparedBinaryPath = ""
		settings.PreparedVersion = ""
		settings.PreparedSHA256 = ""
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

func (s *UpdateService) reconcilePreparedBinaryState(settings *UpdateSettings) error {
	preparedPath := strings.TrimSpace(settings.PreparedBinaryPath)
	if preparedPath == "" {
		return nil
	}
	if isPathWithinDir(preparedPath, s.updateBinaryDir()) {
		if info, err := os.Lstat(preparedPath); err == nil && info.Mode().IsRegular() {
			return nil
		}
	}
	settings.PreparedBinaryPath = ""
	settings.PreparedVersion = ""
	settings.PreparedSHA256 = ""
	if settings.LastUpdateStatus == "downloaded" || settings.LastUpdateStatus == "applying" {
		settings.LastUpdateStatus = "failed"
		settings.LastUpdateError = "prepared update package is missing; please download it again"
		settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	}
	s.clearRuntimeUpdateState()
	return s.saveSettings(settings)
}

func (s *UpdateService) reconcileRuntimeUpdateState(settings *UpdateSettings) error {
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

	deploy := s.DetectDeployConfig()
	switch state.Status {
	case "running":
		if deploy.Mode == "docker" {
			if timestampOlderThan(state.LastUpdateTime, 10*time.Minute) {
				return s.markInterruptedUpdate(settings, "previous docker update task did not complete")
			}
			return nil
		}
		if state.OwnerPID == 0 || state.OwnerPID != os.Getpid() {
			return s.markInterruptedUpdate(settings, "previous download task was interrupted")
		}
	case "applying":
		if state.WorkerPID == 0 {
			if state.OwnerPID == os.Getpid() && !timestampOlderThan(state.LastUpdateTime, 30*time.Second) {
				return nil
			}
			return s.markInterruptedUpdate(settings, "previous apply task was interrupted")
		}
		if !processExists(state.WorkerPID) {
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

func (s *UpdateService) markInterruptedUpdate(settings *UpdateSettings, message string) error {
	settings.LastUpdateStatus = "failed"
	settings.LastUpdateError = message
	settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	s.clearRuntimeUpdateState()
	return s.saveSettings(settings)
}

func (s *UpdateService) markMissingPreparedUpdate(settings *UpdateSettings) error {
	settings.PreparedBinaryPath = ""
	settings.PreparedVersion = ""
	settings.PreparedSHA256 = ""
	settings.LastUpdateStatus = "failed"
	settings.LastUpdateError = "prepared update package is missing; please download it again"
	settings.LastUpdateTime = time.Now().Format(time.RFC3339)
	s.clearRuntimeUpdateState()
	return s.saveSettings(settings)
}

func startDetachedUpdateScript(scriptPath string) error {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return errors.New("systemd-run is required for binary update apply")
	}

	unitName := fmt.Sprintf("rabbit-panel-updater-%d", time.Now().UnixNano())
	cmd := exec.Command("systemd-run", "--unit", unitName, "/bin/sh", scriptPath)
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

func (s *UpdateService) readExternalUpdateResult() (externalUpdateResult, bool) {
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

func updateTaskStillActive(state runtimeUpdateState) bool {
	switch state.Status {
	case "running":
		return state.OwnerPID != 0 && state.OwnerPID == os.Getpid()
	case "applying":
		if state.WorkerPID != 0 {
			return processExists(state.WorkerPID)
		}
		return state.OwnerPID != 0 && state.OwnerPID == os.Getpid() && !timestampOlderThan(state.LastUpdateTime, 30*time.Second)
	default:
		return false
	}
}

func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
	return err == nil
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmpFile, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	if err := tmpFile.Chmod(mode); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func sanitizeManifestValue(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"'`)
	return value
}

func (s *UpdateService) reconcileDockerUpdateStatus(settings *UpdateSettings, currentVersion, latestVersion string) (bool, error) {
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

	if timestampOlderThan(settings.LastUpdateTime, 10*time.Minute) {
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

type sha256Writer struct {
	hash hashWriter
}

type hashWriter interface {
	Write(p []byte) (n int, err error)
	Sum(b []byte) []byte
}

func newSHA256Writer() *sha256Writer {
	return &sha256Writer{hash: sha256.New()}
}

func (w *sha256Writer) Write(p []byte) (n int, err error) {
	return w.hash.Write(p)
}

func (w *sha256Writer) Sum() string {
	return fmt.Sprintf("%x", w.hash.Sum(nil))
}
