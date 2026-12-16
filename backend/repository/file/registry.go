package file

import (
	"encoding/json"
	"os"
	"path/filepath"
)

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
func (r *Store) LoadRegistries() (map[string]*RegistryRecord, error) {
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
func (r *Store) SaveRegistries(registries map[string]*RegistryRecord) error {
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
