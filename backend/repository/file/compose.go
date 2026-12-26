package file

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"rabbit-panel/internal/atomicfile"
)

// ErrProjectExists is returned when an exclusive project create finds the project directory already present.
var ErrProjectExists = errors.New("compose project already exists")

// writeNewComposeFile is replaceable in tests to exercise write-failure cleanup.
var writeNewComposeFile = func(filePath, content string) error {
	file, err := os.OpenFile(filePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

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

// EnsureComposeDir 确保 Compose 目录存在
func (r *Store) EnsureComposeDir() error {
	return os.MkdirAll(r.composeBaseDir, 0755)
}

// ListComposeProjects 列出 Compose 项目
func (r *Store) ListComposeProjects() ([]string, error) {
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
func (r *Store) GetComposeProjectDir(name string) string {
	return filepath.Join(r.composeBaseDir, name)
}

// ComposeProjectExists 检查项目是否存在
func (r *Store) ComposeProjectExists(name string) bool {
	if ValidateComposeProjectName(name) != nil {
		return false
	}
	path := r.GetComposeProjectDir(name)
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// CreateComposeProject 创建 Compose 项目
func (r *Store) CreateComposeProject(name, content string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	filePath, err := ResolveComposeFile(dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filePath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return atomicfile.Write(filePath, []byte(content), 0644)
}

// CreateProjectExclusive creates a project directory only when it does not
// already exist and writes docker-compose.yml exactly once with restricted permissions.
func (r *Store) CreateProjectExclusive(name, content string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	if err := os.MkdirAll(r.composeBaseDir, 0755); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	if err := os.Mkdir(dir, 0755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrProjectExists
		}
		return err
	}

	filePath := filepath.Join(dir, "docker-compose.yml")
	if err := writeNewComposeFile(filePath, content); err != nil {
		// Remove only artifacts from this call; never RemoveAll a pre-existing directory.
		if fileErr := os.Remove(filePath); fileErr != nil && !errors.Is(fileErr, os.ErrNotExist) {
			err = fmt.Errorf("%w；清理 Compose 文件失败: %v", err, fileErr)
		}
		if dirErr := os.Remove(dir); dirErr != nil {
			err = fmt.Errorf("%w；清理项目目录失败: %v", err, dirErr)
		}
		return err
	}
	return nil
}

// GetComposeFile 获取 Compose 文件内容
func (r *Store) GetComposeFile(name string) (string, error) {
	if err := ValidateComposeProjectName(name); err != nil {
		return "", err
	}
	dir := r.GetComposeProjectDir(name)

	filePath, err := ResolveComposeFile(dir)
	if err != nil {
		return "", err
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// SaveComposeFile 保存 Compose 文件
func (r *Store) SaveComposeFile(name, content string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	filePath, err := ResolveComposeFile(dir)
	if err != nil {
		return err
	}
	mode := os.FileMode(0644)
	if info, err := os.Stat(filePath); err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	return atomicfile.Write(filePath, []byte(content), mode)
}

// GetComposeEnvFile 读取项目的 .env 文件内容；文件尚不存在时返回 ("", false, nil)。
func (r *Store) GetComposeEnvFile(name string) (string, bool, error) {
	if err := ValidateComposeProjectName(name); err != nil {
		return "", false, err
	}
	envPath := filepath.Join(r.GetComposeProjectDir(name), ".env")
	info, err := os.Lstat(envPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf(".env 不是普通文件: %s", envPath)
	}
	data, err := os.ReadFile(envPath)
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// SaveComposeEnvFile 原子保存项目 .env；权限固定为 0600，因为 .env 常含密钥。
func (r *Store) SaveComposeEnvFile(name, content string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("Compose 项目不存在: %s", name)
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("Compose 项目路径不是目录: %s", dir)
	}
	envPath := filepath.Join(dir, ".env")
	if envInfo, err := os.Lstat(envPath); err == nil {
		if !envInfo.Mode().IsRegular() {
			return fmt.Errorf(".env 不是普通文件: %s", envPath)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return atomicfile.Write(envPath, []byte(content), 0600)
}

// DeleteComposeProject 删除 Compose 项目
func (r *Store) DeleteComposeProject(name string) error {
	if err := ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := r.GetComposeProjectDir(name)
	return os.RemoveAll(dir)
}

// ResolveComposeFile uses the same precedence for reading, writing and execution.
func ResolveComposeFile(dir string) (string, error) {
	for _, name := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil {
			if !info.Mode().IsRegular() {
				return "", fmt.Errorf("Compose 文件不是普通文件: %s", candidate)
			}
			return candidate, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
	}
	return filepath.Join(dir, "docker-compose.yml"), nil
}
