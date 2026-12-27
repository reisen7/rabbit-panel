package compose

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/docker/docker/api/types"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
)

// Service Docker Compose 服务
type Service struct {
	filesMu    sync.RWMutex
	dockerRepo dockerrepo.Repository
	fileRepo   filerepo.Repository

	baseCtx    context.Context
	baseCancel context.CancelFunc
	actionWG   sync.WaitGroup
	actionMu   sync.Mutex
	actions    map[string]*actionTask
	closing    bool
	runCommand CommandRunner
	timeouts   actionTimeouts
}

// New 创建 Compose 服务
func New(dr dockerrepo.Repository, fr filerepo.Repository, opts ...Option) *Service {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &Service{
		dockerRepo: dr,
		fileRepo:   fr,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		actions:    make(map[string]*actionTask),
		runCommand: runDockerComposeCommand,
		timeouts:   defaultActionTimeouts(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// ListProjects 列出 Compose 项目
func (s *Service) ListProjects() ([]model.ComposeProject, error) {
	return s.ListProjectsWithContext(context.Background())
}

// ListProjectsWithContext 列出 Compose 项目（单次 ContainerList 后按 label 分组，消除 N+1 Docker API 调用）。
func (s *Service) ListProjectsWithContext(ctx context.Context) ([]model.ComposeProject, error) {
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
func (s *Service) FetchProjectStatus(name string) (*model.ComposeProject, error) {
	return s.FetchProjectStatusWithContext(context.Background(), name)
}

// FetchProjectStatusWithContext 带上下文获取单个 Compose 项目状态。
func (s *Service) FetchProjectStatusWithContext(ctx context.Context, name string) (*model.ComposeProject, error) {
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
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

// ErrProjectExists mirrors the repository sentinel for the compose HTTP layer.
var ErrProjectExists = filerepo.ErrProjectExists

// CreateProject 创建 Compose 项目
func (s *Service) CreateProject(name, content string) error {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	return s.fileRepo.CreateComposeProject(name, content)
}

// CreateProjectExclusive creates a new project, failing if it already exists.
func (s *Service) CreateProjectExclusive(name, content string) error {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	return s.fileRepo.CreateProjectExclusive(name, content)
}

// GetProjectFile 获取项目 Compose 文件
func (s *Service) GetProjectFile(name string) (string, error) {
	s.filesMu.RLock()
	defer s.filesMu.RUnlock()
	return s.fileRepo.GetComposeFile(name)
}

// ProjectExists 检查 Compose 项目目录是否存在。
func (s *Service) ProjectExists(name string) bool {
	return s.fileRepo.ComposeProjectExists(name)
}

// GetProjectEnvFile 获取项目 .env 文件；不存在时返回 exists=false。
func (s *Service) GetProjectEnvFile(name string) (string, bool, error) {
	s.filesMu.RLock()
	defer s.filesMu.RUnlock()
	return s.fileRepo.GetComposeEnvFile(name)
}

// DeleteProject 删除项目
func (s *Service) DeleteProject(name string) error {
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		return err
	}
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	if task := s.actions[name]; task != nil && task.isRunning() {
		return ErrActionRunning
	}
	if err := s.fileRepo.DeleteComposeProject(name); err != nil {
		return err
	}
	delete(s.actions, name)
	return nil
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
		seenPorts := make(map[string]struct{}, len(container.Ports))
		for _, port := range container.Ports {
			if port.PublicPort == 0 {
				continue
			}
			mapping := fmt.Sprintf("%d:%d", port.PublicPort, port.PrivatePort)
			if _, exists := seenPorts[mapping]; exists {
				continue
			}
			seenPorts[mapping] = struct{}{}
			ports = append(ports, mapping)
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
	filePath, err := filerepo.ResolveComposeFile(dir)
	if err == nil {
		data, _ := os.ReadFile(filePath)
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
