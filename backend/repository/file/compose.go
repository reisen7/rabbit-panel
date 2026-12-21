package file

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"rabbit-panel/internal/atomicfile"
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
