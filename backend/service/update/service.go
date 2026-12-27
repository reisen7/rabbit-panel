package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	filerepo "rabbit-panel/repository/file"
)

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

type Service struct {
	fileRepo             filerepo.Repository
	buildInfo            BuildInfo
	manifestPublicKey    string
	httpClient           *http.Client
	downloadClient       *http.Client
	updateDir            string
	mu                   sync.Mutex // 外层操作锁：串行化 PrepareUpdate / ApplyPreparedUpdate
	stateMu              sync.Mutex // 内层状态锁：串行化状态变更；下载进度独立原子写入。锁序为 mu -> stateMu
	binaryDownloadActive bool       // protected by stateMu

	manifestMu           sync.Mutex
	manifestCache        *manifestCacheEntry
	manifestInflight     *manifestFetch
	manifestFetchTimeout time.Duration
	manifestSuccessTTL   time.Duration
	manifestFailureTTL   time.Duration
	mirrorGraceTimeout   time.Duration
}

func New(fileRepo filerepo.Repository, buildInfo BuildInfo, manifestPublicKey string) *Service {
	updateDir := resolveUpdateDir()
	return &Service{
		fileRepo:          fileRepo,
		buildInfo:         buildInfo,
		manifestPublicKey: manifestPublicKey,
		updateDir:         updateDir,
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
		mirrorGraceTimeout:   3 * time.Second,
	}
}

func (s *Service) GetBuildInfo() BuildInfo {
	return s.buildInfo
}

func (s *Service) DetectDeployConfig() DeployConfig {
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

func (s *Service) StartUpdate(ctx context.Context) error {
	return s.PrepareUpdate(ctx)
}

func (s *Service) PrepareUpdate(ctx context.Context) error {
	if !s.mu.TryLock() {
		return errUpdateTaskActive
	}
	defer s.mu.Unlock()

	s.stateMu.Lock()
	err := s.ensureUpdateDir()
	s.stateMu.Unlock()
	if err != nil {
		return err
	}
	release, err := lockUpdateFile(filepath.Join(s.updateDir, "apply-launch.lock"))
	if err != nil {
		return err
	}
	defer release()
	deploy, err := s.checkPreparationAllowed()
	if err != nil {
		return err
	}

	// The operation stays serialized, but status requests must not wait for a network round trip.
	if deploy.Mode == "binary" {
		manifest, err := s.fetchManifestForUpdate(ctx)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		s.stateMu.Lock()
		defer s.stateMu.Unlock()
		return s.prepareBinaryUpdate(manifest)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.startDockerUpdate(deploy)
}

func (s *Service) checkPreparationAllowed() (DeployConfig, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if err := s.ensureUpdateDir(); err != nil {
		return DeployConfig{}, err
	}
	if err := s.checkApplyIdleLocked(); err != nil {
		return DeployConfig{}, err
	}

	deploy := s.DetectDeployConfig()
	if deploy.Mode == "docker" && !canUpdate(deploy) {
		return DeployConfig{}, errors.New("in-panel self-update is not supported for Docker / Docker Compose deployments; pull the new image and recreate the container on the host")
	}
	if deploy.Mode != "docker" && deploy.Mode != "binary" {
		return DeployConfig{}, errors.New("unsupported deploy mode for update")
	}
	return deploy, nil
}

var errUpdateTaskActive = errors.New("an update task is already running")

func (s *Service) ApplyPreparedUpdate() error {
	if !s.mu.TryLock() {
		return errUpdateTaskActive
	}
	defer s.mu.Unlock()
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	release, err := lockUpdateFile(filepath.Join(s.updateDir, "apply-launch.lock"))
	if err != nil {
		return err
	}
	defer release()
	if err := s.checkApplyIdleLocked(); err != nil {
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
	prepared, err := s.verifyPreparedBinary(settings)
	if err != nil {
		return err
	}
	return s.applyBinaryUpdate(prepared, deploy)
}

// checkApplyIdleLocked runs under the operation and state locks (and the
// process-wide launch lock). A helper owns apply.lock until its exit trap ends.
func (s *Service) checkApplyIdleLocked() error {
	release, err := lockUpdateFile(filepath.Join(s.updateDir, "apply.lock"))
	if err != nil {
		return err
	}
	release()
	if s.binaryDownloadActive {
		return errUpdateTaskActive
	}
	if state, ok := s.readRuntimeUpdateState(); ok {
		// The launch marker covers the transition before the installer takes its lock.
		installerStarting := state.Status == "applying" && state.WorkerPID == 0 &&
			!timestampOlderThan(state.taskStartTime(), applyWorkerStartupGrace)
		if installerStarting || s.updateTaskStillActiveLocked(state) {
			return errUpdateTaskActive
		}
	}
	if err := s.reconcileUpdateArtifacts(); err != nil {
		return err
	}
	if state, ok := s.readRuntimeUpdateState(); ok && (state.Status == "running" || state.Status == "applying") {
		return errUpdateTaskActive
	}
	return nil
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
	// Docker / Docker Compose deployments cannot reliably self-update from inside the container
	// (host compose directories are not mounted and self-recreation aborts the script).
	return false
}

func getEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
