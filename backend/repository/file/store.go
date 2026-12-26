package file

import (
	"os"
	"path/filepath"
	"sync"
)

// Repository 文件系统操作接口
type Repository interface {
	// Compose projects
	EnsureComposeDir() error
	ListComposeProjects() ([]string, error)
	GetComposeProjectDir(name string) string
	ComposeProjectExists(name string) bool
	CreateComposeProject(name, content string) error
	CreateProjectExclusive(name, content string) error
	GetComposeFile(name string) (string, error)
	SaveComposeFile(name, content string) error
	GetComposeEnvFile(name string) (content string, exists bool, err error)
	SaveComposeEnvFile(name, content string) error
	DeleteComposeProject(name string) error

	// Registries
	LoadRegistries() (map[string]*RegistryRecord, error)
	SaveRegistries(registries map[string]*RegistryRecord) error

	// System update settings
	LoadUpdateSettings() (*UpdateSettingsRecord, error)
	SaveUpdateSettings(settings *UpdateSettingsRecord) error
}

// Store 文件系统实现
type Store struct {
	composeBaseDir string
	registriesFile string
	updateFile     string
	registries     map[string]*RegistryRecord
	registriesLock sync.RWMutex
	updateSettings *UpdateSettingsRecord
	updateLock     sync.RWMutex
}

// New 创建文件仓库实例
func New() *Store {
	return &Store{
		composeBaseDir: "./compose_projects",
		registriesFile: "./data/registries.json",
		updateFile:     "./data/system_update.json",
	}
}

// writePrivateFileAtomic 以指定受限权限原子写入文件，避免敏感配置短时暴露或半写损坏。
func writePrivateFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
