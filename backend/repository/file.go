package repository

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ValidateComposeProjectName 校验 compose 项目名，防止路径穿越。
// 项目名会成为 compose_projects 下的目录名，因此拒绝路径分隔符、
// ".." 片段与 NUL；允许字母数字、点、横线、下划线等常规字符以兼容存量项目。
func ValidateComposeProjectName(name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return fmt.Errorf("项目名不能为空或首尾含空白")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("项目名非法: %q", name)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("项目名不能包含 \"..\": %q", name)
	}
	if strings.ContainsAny(name, "/\\") || strings.ContainsRune(name, 0) {
		return fmt.Errorf("项目名不能包含路径分隔符: %q", name)
	}
	return nil
}

// IFileRepository 文件系统操作接口
type IFileRepository interface {
	// Compose projects
	EnsureComposeDir() error
	ListComposeProjects() ([]string, error)
	GetComposeProjectDir(name string) string
	ComposeProjectExists(name string) bool
	CreateComposeProject(name, content string) error
	GetComposeFile(name string) (string, error)
	SaveComposeFile(name, content string) error
	DeleteComposeProject(name string) error

	// Registries
	LoadRegistries() (map[string]*RegistryRecord, error)
	SaveRegistries(registries map[string]*RegistryRecord) error

	// System update settings
	LoadUpdateSettings() (*UpdateSettingsRecord, error)
	SaveUpdateSettings(settings *UpdateSettingsRecord) error
}

// RegistryRecord 仓库记录
type RegistryRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Username  string `json:"username"`
	Password  string `json:"password,omitempty"`
	IsDefault bool   `json:"isDefault"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// UpdateSettingsRecord stores persisted update state.
type UpdateSettingsRecord struct {
	IgnoredVersion     string `json:"ignored_version"`
	LastCheckTime      string `json:"last_check_time"`
	LastUpdateTime     string `json:"last_update_time"`
	LastUpdateStatus   string `json:"last_update_status"`
	LastUpdateError    string `json:"last_update_error"`
	PreparedBinaryPath string `json:"prepared_binary_path"`
	PreparedVersion    string `json:"prepared_version"`
	PreparedSHA256     string `json:"prepared_sha256,omitempty"`
}

// FileRepository 文件系统实现
type FileRepository struct {
	composeBaseDir string
	registriesFile string
	updateFile     string
	registries     map[string]*RegistryRecord
	registriesLock sync.RWMutex
	updateSettings *UpdateSettingsRecord
	updateLock     sync.RWMutex
}

// NewFileRepository 创建文件仓库实例
func NewFileRepository() *FileRepository {
	return &FileRepository{
		composeBaseDir: "./compose_projects",
		registriesFile: "./data/registries.json",
		updateFile:     "./data/system_update.json",
	}
}

// === Compose Project Operations ===

// EnsureComposeDir 确保 Compose 目录存在
func (r *FileRepository) EnsureComposeDir() error {
	return os.MkdirAll(r.composeBaseDir, 0755)
}

// ListComposeProjects 列出 Compose 项目
func (r *FileRepository) ListComposeProjects() ([]string, error) {
	entries, err := os.ReadDir(r.composeBaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}

	var projects []string
	for _, entry := range entries {
		if entry.IsDir() {
			projects = append(projects, entry.Name())
		}
	}
	return projects, nil
}

// GetComposeProjectDir 获取项目目录路径
func (r *FileRepository) GetComposeProjectDir(name string) string {
	return filepath.Join(r.composeBaseDir, name)
}

// ComposeProjectExists 检查项目是否存在
func (r *FileRepository) ComposeProjectExists(name string) bool {
	if ValidateComposeProjectName(name) != nil {
		return false
	}
	path := r.GetComposeProjectDir(name)
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// CreateComposeProject 创建 Compose 项目
func (r *FileRepository) CreateComposeProject(name, content string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	ymlPath := filepath.Join(dir, "docker-compose.yml")
	yamlPath := filepath.Join(dir, "docker-compose.yaml")
	if _, err := os.Stat(ymlPath); err == nil {
		return nil
	}
	if _, err := os.Stat(yamlPath); err == nil {
		return nil
	}

	return os.WriteFile(ymlPath, []byte(content), 0644)
}

// GetComposeFile 获取 Compose 文件内容
func (r *FileRepository) GetComposeFile(name string) (string, error) {
	if err := ValidateComposeProjectName(name); err != nil {
		return "", err
	}
	dir := r.GetComposeProjectDir(name)

	// 尝试 .yml 或 .yaml
	filePath := filepath.Join(dir, "docker-compose.yml")
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		filePath = filepath.Join(dir, "docker-compose.yaml")
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// SaveComposeFile 保存 Compose 文件
func (r *FileRepository) SaveComposeFile(name, content string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	filePath := filepath.Join(dir, "docker-compose.yml")
	return os.WriteFile(filePath, []byte(content), 0644)
}

// DeleteComposeProject 删除 Compose 项目
func (r *FileRepository) DeleteComposeProject(name string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	return os.RemoveAll(dir)
}

// === Registry Operations ===

func cloneRegistriesMap(src map[string]*RegistryRecord) map[string]*RegistryRecord {
	cloned := make(map[string]*RegistryRecord, len(src))
	for k, v := range src {
		if v == nil {
			continue
		}
		cp := *v
		cloned[k] = &cp
	}
	return cloned
}

// LoadRegistries 加载仓库列表（返回深拷贝，避免调用方并发读写内部缓存 map 触发 runtime panic）
func (r *FileRepository) LoadRegistries() (map[string]*RegistryRecord, error) {
	r.registriesLock.RLock()
	if r.registries != nil {
		snapshot := cloneRegistriesMap(r.registries)
		r.registriesLock.RUnlock()
		return snapshot, nil
	}
	r.registriesLock.RUnlock()

	r.registriesLock.Lock()
	defer r.registriesLock.Unlock()
	if r.registries != nil {
		return cloneRegistriesMap(r.registries), nil
	}

	// Ensure data directory exists
	dir := filepath.Dir(r.registriesFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	data, err := os.ReadFile(r.registriesFile)
	if err != nil {
		if os.IsNotExist(err) {
			r.registries = make(map[string]*RegistryRecord)
			return make(map[string]*RegistryRecord), nil
		}
		return nil, err
	}
	// 升级兼容：收紧存量明文仓库凭证文件的权限
	_ = os.Chmod(r.registriesFile, 0600)

	var registries map[string]*RegistryRecord
	if err := json.Unmarshal(data, &registries); err != nil {
		return nil, err
	}
	if registries == nil {
		registries = make(map[string]*RegistryRecord)
	}

	r.registries = registries
	return cloneRegistriesMap(r.registries), nil
}

// SaveRegistries 保存仓库列表（含仓库密码，加锁串行化落盘与缓存更新，原子写入并限制 0600 权限）
func (r *FileRepository) SaveRegistries(registries map[string]*RegistryRecord) error {
	snapshot := cloneRegistriesMap(registries)

	r.registriesLock.Lock()
	defer r.registriesLock.Unlock()

	// Ensure data directory exists
	dir := filepath.Dir(r.registriesFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}

	if err := writePrivateFileAtomic(r.registriesFile, data, 0600); err != nil {
		return err
	}

	r.registries = snapshot
	return nil
}

// LoadUpdateSettings loads persisted update settings (always returns a copy).
func (r *FileRepository) LoadUpdateSettings() (*UpdateSettingsRecord, error) {
	r.updateLock.RLock()
	if r.updateSettings != nil {
		copied := *r.updateSettings
		r.updateLock.RUnlock()
		return &copied, nil
	}
	r.updateLock.RUnlock()

	r.updateLock.Lock()
	defer r.updateLock.Unlock()
	if r.updateSettings != nil {
		copied := *r.updateSettings
		return &copied, nil
	}

	dir := filepath.Dir(r.updateFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	data, err := os.ReadFile(r.updateFile)
	if err != nil {
		if os.IsNotExist(err) {
			r.updateSettings = &UpdateSettingsRecord{}
			return &UpdateSettingsRecord{}, nil
		}
		return nil, err
	}

	var settings UpdateSettingsRecord
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, err
	}

	stored := settings
	r.updateSettings = &stored
	copied := settings
	return &copied, nil
}

// SaveUpdateSettings persists update settings (serialized under lock).
func (r *FileRepository) SaveUpdateSettings(settings *UpdateSettingsRecord) error {
	var copied UpdateSettingsRecord
	if settings != nil {
		copied = *settings
	}

	r.updateLock.Lock()
	defer r.updateLock.Unlock()

	dir := filepath.Dir(r.updateFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	data, err := json.MarshalIndent(&copied, "", "  ")
	if err != nil {
		return err
	}

	if err := writePrivateFileAtomic(r.updateFile, data, 0600); err != nil {
		return err
	}

	stored := copied
	r.updateSettings = &stored
	return nil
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
