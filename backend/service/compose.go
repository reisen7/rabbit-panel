package service

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/docker/docker/api/types"

	"rabbit-panel/model"
	"rabbit-panel/repository"
)

// ComposeService Docker Compose 服务
type ComposeService struct {
	dockerRepo repository.IDockerRepository
	fileRepo   repository.IFileRepository
}

// NewComposeService 创建 Compose 服务
func NewComposeService(dr repository.IDockerRepository, fr repository.IFileRepository) *ComposeService {
	return &ComposeService{
		dockerRepo: dr,
		fileRepo:   fr,
	}
}

// ListProjects 列出 Compose 项目
func (s *ComposeService) ListProjects() ([]model.ComposeProject, error) {
	return s.ListProjectsWithContext(context.Background())
}

// ListProjectsWithContext 列出 Compose 项目（单次 ContainerList 后按 label 分组，消除 N+1 Docker API 调用）。
func (s *ComposeService) ListProjectsWithContext(ctx context.Context) ([]model.ComposeProject, error) {
	projects, err := s.fileRepo.ListComposeProjects()
	if err != nil {
		return nil, err
	}

	result := make([]model.ComposeProject, 0, len(projects))
	if len(projects) == 0 {
		return result, nil
	}

	containers, listErr := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{All: true})
	var grouped map[string][]types.Container
	if listErr == nil {
		grouped = groupComposeContainers(containers)
	}

	for _, name := range projects {
		if listErr != nil {
			result = append(result, model.ComposeProject{
				Name:   name,
				Status: "unknown",
			})
			continue
		}
		effectiveName := effectiveComposeName(s.fileRepo.GetComposeProjectDir(name))
		proj := buildComposeProject(name, grouped[effectiveName])
		result = append(result, model.ComposeProject{
			Name:   proj.Name,
			Status: proj.Status,
		})
	}
	return result, nil
}

// FetchProjectStatus 获取单个 Compose 项目状态
func (s *ComposeService) FetchProjectStatus(name string) (*model.ComposeProject, error) {
	return s.FetchProjectStatusWithContext(context.Background(), name)
}

// FetchProjectStatusWithContext 带上下文获取单个 Compose 项目状态。
func (s *ComposeService) FetchProjectStatusWithContext(ctx context.Context, name string) (*model.ComposeProject, error) {
	if err := repository.ValidateComposeProjectName(name); err != nil {
		return nil, err
	}
	containers, err := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{All: true})
	if err != nil {
		return &model.ComposeProject{
			Name:   name,
			Status: "unknown",
		}, nil
	}
	effectiveName := effectiveComposeName(s.fileRepo.GetComposeProjectDir(name))
	grouped := groupComposeContainers(containers)
	return buildComposeProject(name, grouped[effectiveName]), nil
}

// CreateProject 创建 Compose 项目
func (s *ComposeService) CreateProject(name, content string) error {
	return s.fileRepo.CreateComposeProject(name, content)
}

// GetProjectFile 获取项目 Compose 文件
func (s *ComposeService) GetProjectFile(name string) (string, error) {
	return s.fileRepo.GetComposeFile(name)
}

// SaveProjectFile 保存项目 Compose 文件
func (s *ComposeService) SaveProjectFile(name, content string) error {
	return s.fileRepo.SaveComposeFile(name, content)
}

// DeleteProject 删除项目
func (s *ComposeService) DeleteProject(name string) error {
	return s.fileRepo.DeleteComposeProject(name)
}

// ExecuteAction 执行 Compose 操作（up, down, restart, pull, logs）
// ctx 取消时终止命令；writer 实时接收 stdout/stderr 输出
func (s *ComposeService) ExecuteAction(ctx context.Context, name, action string, writer io.Writer) error {
	if err := repository.ValidateComposeProjectName(name); err != nil {
		return err
	}
	dir := s.fileRepo.GetComposeProjectDir(name)
	composeFile := filepath.Base(resolveComposeFile(dir))
	var cmd *exec.Cmd

	switch action {
	case "up":
		cmd = exec.CommandContext(ctx, "docker", "compose", "-f", composeFile, "up", "-d")
	case "down":
		cmd = exec.CommandContext(ctx, "docker", "compose", "-f", composeFile, "down")
	case "restart":
		cmd = exec.CommandContext(ctx, "docker", "compose", "-f", composeFile, "restart")
	case "pull":
		cmd = exec.CommandContext(ctx, "docker", "compose", "-f", composeFile, "pull")
	case "logs":
		cmd = exec.CommandContext(ctx, "docker", "compose", "-f", composeFile, "logs", "--tail=50")
	default:
		return fmt.Errorf("unknown action: %s", action)
	}

	cmd.Dir = dir
	cmd.Stdout = writer
	cmd.Stderr = writer
	return cmd.Run()
}

func groupComposeContainers(containers []types.Container) map[string][]types.Container {
	grouped := make(map[string][]types.Container)
	for _, container := range containers {
		if project := container.Labels["com.docker.compose.project"]; project != "" {
			grouped[project] = append(grouped[project], container)
		}
	}
	return grouped
}

func buildComposeProject(name string, matched []types.Container) *model.ComposeProject {
	project := &model.ComposeProject{
		Name:   name,
		Status: "stopped",
	}

	running := 0
	for _, container := range matched {
		if container.State == "running" {
			running++
		}
		containerName := ""
		if len(container.Names) > 0 {
			containerName = strings.TrimPrefix(container.Names[0], "/")
		}
		ports := make([]string, 0, len(container.Ports))
		for _, port := range container.Ports {
			if port.PublicPort != 0 {
				ports = append(ports, fmt.Sprintf("%d:%d", port.PublicPort, port.PrivatePort))
			}
		}
		id := container.ID
		if len(id) > 12 {
			id = id[:12]
		}
		project.Containers = append(project.Containers, model.ComposeContainer{
			ID:      id,
			Name:    containerName,
			Service: container.Labels["com.docker.compose.service"],
			State:   container.State,
			Status:  container.Status,
			Ports:   strings.Join(ports, ", "),
		})
	}

	total := len(project.Containers)
	switch {
	case total == 0:
		project.Status = "stopped"
	case running == total:
		project.Status = "running"
	case running > 0:
		project.Status = "partial"
	default:
		project.Status = "stopped"
	}
	return project
}

// effectiveComposeName 解析 compose 命令实际使用的项目名：
// 优先取 compose 文件顶层 name: 字段（docker compose 的同名规则），
// 否则回退为规范化后的目录名（docker compose 对项目名的默认推导）。
func effectiveComposeName(dir string) string {
	if data, err := os.ReadFile(resolveComposeFile(dir)); err == nil {
		if n := parseComposeNameField(string(data)); n != "" {
			return n
		}
	}
	return normalizeComposeName(filepath.Base(dir))
}

// parseComposeNameField 提取 compose 文件顶层 name: 字段值（仅匹配行首无缩进的写法）。
func parseComposeNameField(content string) string {
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, "name:") {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(line, "name:"))
		return strings.Trim(v, `"'`)
	}
	return ""
}

// normalizeComposeName 将任意目录名规范化为合法的 compose 项目名
// （小写字母/数字/-/_，且以字母或数字开头），与 docker compose 的行为一致。
func normalizeComposeName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	n := strings.TrimLeft(b.String(), "-_")
	if n == "" {
		n = "project"
	}
	return n
}

func resolveComposeFile(dir string) string {
	yml := filepath.Join(dir, "docker-compose.yml")
	if _, err := os.Stat(yml); err == nil {
		return yml
	}
	yaml := filepath.Join(dir, "docker-compose.yaml")
	if _, err := os.Stat(yaml); err == nil {
		return yaml
	}
	return yml
}
