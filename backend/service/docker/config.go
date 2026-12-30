package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"rabbit-panel/internal/atomicfile"
	model "rabbit-panel/model/docker"
)

// DockerConfigService Docker 配置服务
type DockerConfigService struct{}

// NewDockerConfigService 创建 Docker 配置服务
func NewDockerConfigService() *DockerConfigService {
	return &DockerConfigService{}
}

var (
	daemonUpdateMu           sync.Mutex
	dockerConfigPathMu       sync.RWMutex
	dockerConfigPathOverride string
)

// SetDockerConfigPathForTest redirects the daemon config path and returns a restore func.
func SetDockerConfigPathForTest(path string) func() {
	dockerConfigPathMu.Lock()
	previous := dockerConfigPathOverride
	dockerConfigPathOverride = path
	dockerConfigPathMu.Unlock()
	return func() {
		dockerConfigPathMu.Lock()
		dockerConfigPathOverride = previous
		dockerConfigPathMu.Unlock()
	}
}

// GetConfigPath 获取 Docker 配置文件路径
func GetDockerConfigPath() string {
	dockerConfigPathMu.RLock()
	override := dockerConfigPathOverride
	dockerConfigPathMu.RUnlock()
	if override != "" {
		return override
	}
	if runtime.GOOS == "windows" {
		return "C:\\ProgramData\\docker\\config\\daemon.json"
	}
	return "/etc/docker/daemon.json"
}

// DaemonConfig Docker daemon.json 配置
type DaemonConfig struct {
	RegistryMirrors    []string          `json:"registry-mirrors,omitempty"`
	InsecureRegistries []string          `json:"insecure-registries,omitempty"`
	IPv6               bool              `json:"ipv6,omitempty"`
	Iptables           *bool             `json:"iptables,omitempty"`
	LiveRestore        bool              `json:"live-restore,omitempty"`
	LogDriver          string            `json:"log-driver,omitempty"`
	LogOpts            map[string]string `json:"log-opts,omitempty"`
	StorageDriver      string            `json:"storage-driver,omitempty"`
	DataRoot           string            `json:"data-root,omitempty"`
	ExecOpts           []string          `json:"exec-opts,omitempty"`
}

// ToPublicConfig 转换为 API 格式
func (dc *DaemonConfig) ToPublicConfig() *model.DockerConfig {
	cfg := &model.DockerConfig{
		RegistryMirrors:    dc.RegistryMirrors,
		InsecureRegistries: dc.InsecureRegistries,
		IPv6:               dc.IPv6,
		Iptables:           dc.Iptables,
		LiveRestore:        dc.LiveRestore,
		LogDriver:          dc.LogDriver,
		LogOpts:            dc.LogOpts,
		StorageDriver:      dc.StorageDriver,
		DataRoot:           dc.DataRoot,
	}

	// Extract cgroup driver from exec-opts
	for _, opt := range dc.ExecOpts {
		if driver, ok := strings.CutPrefix(opt, "native.cgroupdriver="); ok {
			cfg.CgroupDriver = driver
		}
	}

	if cfg.LogDriver == "" {
		cfg.LogDriver = "json-file"
	}
	if cfg.LogOpts == nil {
		cfg.LogOpts = map[string]string{}
	}

	return cfg
}

// FromPublicConfig 从 API 格式转换
func FromPublicConfig(cfg *model.DockerConfig) *DaemonConfig {
	dc := &DaemonConfig{
		RegistryMirrors:    cfg.RegistryMirrors,
		InsecureRegistries: cfg.InsecureRegistries,
		IPv6:               cfg.IPv6,
		Iptables:           cfg.Iptables,
		LiveRestore:        cfg.LiveRestore,
		LogDriver:          cfg.LogDriver,
		LogOpts:            cfg.LogOpts,
		StorageDriver:      cfg.StorageDriver,
		DataRoot:           cfg.DataRoot,
	}

	if cfg.CgroupDriver != "" {
		dc.ExecOpts = []string{"native.cgroupdriver=" + cfg.CgroupDriver}
	}

	return dc
}

// LoadDaemonConfig 加载 daemon.json
func LoadDaemonConfig() (*DaemonConfig, error) {
	return loadDaemonConfig(GetDockerConfigPath())
}

// Reject symlinks (including dangling ones): rename would replace the link
// itself instead of updating the configuration we read through it.
func readDockerConfig(path string) ([]byte, os.FileMode, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []byte("{}"), 0o644, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("Docker 配置不是普通文件: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	return data, info.Mode().Perm(), nil
}

func loadDaemonConfig(path string) (*DaemonConfig, error) {
	data, _, err := readDockerConfig(path)
	if err != nil {
		return nil, err
	}
	return parseDaemonConfig(data)
}

func parseDaemonConfig(data []byte) (*DaemonConfig, error) {
	var dc *DaemonConfig
	if err := json.Unmarshal(data, &dc); err != nil {
		return nil, err
	}
	if dc == nil {
		return nil, errors.New("daemon.json 必须是 JSON 对象")
	}
	if dc.Iptables == nil {
		defaultIptables := true
		dc.Iptables = &defaultIptables
	}
	return dc, nil
}

// SaveDaemonConfig 保存 daemon.json（临时文件 + fsync + rename 原子落盘）
func SaveDaemonConfig(dc *DaemonConfig) error {
	return saveDaemonConfig(GetDockerConfigPath(), dc)
}

func saveDaemonConfig(path string, dc *DaemonConfig) error {
	daemonUpdateMu.Lock()
	defer daemonUpdateMu.Unlock()

	existing, mode, err := readDockerConfig(path)
	if err != nil {
		return err
	}
	previous, err := parseDaemonConfig(existing)
	if err != nil {
		return fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	// Preserve numbers in unmanaged fields without rounding through float64.
	var base map[string]any
	decoder := json.NewDecoder(bytes.NewReader(existing))
	decoder.UseNumber()
	if err := decoder.Decode(&base); err != nil {
		return err
	}

	setOrDelete := func(key string, value any, keep bool) {
		if keep {
			base[key] = value
		} else {
			delete(base, key)
		}
	}
	setOrDelete("registry-mirrors", dc.RegistryMirrors, len(dc.RegistryMirrors) > 0)
	setOrDelete("insecure-registries", dc.InsecureRegistries, len(dc.InsecureRegistries) > 0)
	setOrDelete("ipv6", dc.IPv6, dc.IPv6)
	if dc.Iptables == nil {
		delete(base, "iptables")
	} else {
		base["iptables"] = *dc.Iptables
	}
	setOrDelete("live-restore", dc.LiveRestore, dc.LiveRestore)
	setOrDelete("log-driver", dc.LogDriver, dc.LogDriver != "")
	setOrDelete("log-opts", dc.LogOpts, len(dc.LogOpts) > 0)
	setOrDelete("storage-driver", dc.StorageDriver, dc.StorageDriver != "")
	setOrDelete("data-root", dc.DataRoot, dc.DataRoot != "")

	// Keep non-native exec options (for example custom.option=true), while the
	// native cgroup driver is the only exec option managed by this API.
	execOpts := make([]string, 0, len(dc.ExecOpts)+1)
	for _, opt := range previous.ExecOpts {
		if !strings.HasPrefix(opt, "native.cgroupdriver=") {
			execOpts = append(execOpts, opt)
		}
	}
	var native string
	for _, opt := range dc.ExecOpts {
		if strings.HasPrefix(opt, "native.cgroupdriver=") {
			native = opt
			break
		}
		// A caller that supplies a complete DaemonConfig without an existing
		// file may still provide unmanaged options explicitly.
		if previous.ExecOpts == nil {
			execOpts = append(execOpts, opt)
		}
	}
	if native != "" {
		execOpts = append(execOpts, native)
	}
	setOrDelete("exec-opts", execOpts, len(execOpts) > 0)

	data, err := json.MarshalIndent(base, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), mode)
}
