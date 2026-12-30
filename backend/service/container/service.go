package container

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"

	model "rabbit-panel/model/container"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

// Service 容器服务
type Service struct {
	configLockOnce              sync.Once
	configLock                  chan struct{}
	replaceScheduledContainerID func(context.Context, string, string) (int, error)
	dockerRepo                  dockerrepo.Repository
	cacheRepo                   cacherepo.Repository
	recreationProbeInterval     time.Duration
	mutationGate                sync.RWMutex
	activeConfig                atomic.Pointer[recreationGuard]
	recreateMu                  sync.Mutex
	recreateClosing             bool
	recreateWG                  sync.WaitGroup
	topCache                    topStatsCache
	updateCacheMu               sync.Mutex
	updateCache                 map[string]imageUpdateCacheEntry
	platformDigestResolver      func(context.Context, registryImageRef, string, string, string, string) (string, error)
	dockerHubMirrorMu           sync.Mutex
	dockerHubMirrorCheckedAt    time.Time
	dockerHubMirrorHasMirrors   bool
	dockerHubMirrorInfoErr      error
}

// New 创建容器服务
func New(dr dockerrepo.Repository, cr cacherepo.Repository) *Service {
	return &Service{
		dockerRepo:              dr,
		cacheRepo:               cr,
		recreationProbeInterval: 500 * time.Millisecond,
	}
}

func (s *Service) configOperationLock() chan struct{} {
	s.configLockOnce.Do(func() { s.configLock = make(chan struct{}, 1) })
	return s.configLock
}

// Close stops accepting new container recreations and waits for in-flight
// recreations to finish before the caller tears down repositories and Docker.
func (s *Service) Close(ctx context.Context) {
	s.recreateMu.Lock()
	s.recreateClosing = true
	s.recreateMu.Unlock()
	done := make(chan struct{})
	go func() {
		s.recreateWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

var ErrContainerRecreating = errors.New("容器正在重建中，请稍后再操作")

// configOperationLock serializes configuration writers. Publish immutable
// snapshots so unrelated mutations can continue throughout health checks.
type recreationGuard struct {
	originalID  string
	replacement replacementAttempt
}

func (s *Service) inspectForConfig(ctx context.Context, ref string) (types.ContainerJSON, error) {
	// Exclude mutations already past their guard until their Docker call returns.
	// While resolving a name or short ID, no alias can safely bypass the gate.
	if !s.mutationGate.TryLock() {
		return types.ContainerJSON{}, errors.New("容器操作正在进行，请稍后重试")
	}
	defer s.mutationGate.Unlock()
	info, err := s.dockerRepo.ContainerInspect(ctx, ref)
	if err != nil {
		return types.ContainerJSON{}, err
	}
	if info.ContainerJSONBase == nil || info.ID == "" {
		return types.ContainerJSON{}, errors.New("容器配置不完整")
	}
	s.activeConfig.Store(&recreationGuard{originalID: info.ID})
	return info, nil
}

func (g *recreationGuard) protects(ref string) bool {
	return ref != "" && (strings.HasPrefix(g.originalID, ref) || strings.HasPrefix(g.replacement.id, ref))
}

func (s *Service) mutationTarget(ctx context.Context, ref string) (string, error) {
	guard := s.activeConfig.Load()
	if guard == nil {
		return ref, nil
	}
	if guard.protects(ref) {
		return "", ErrContainerRecreating
	}
	// Resolve names once and mutate by immutable ID, even if the name is reused.
	info, err := s.dockerRepo.ContainerInspect(ctx, ref)
	if err != nil {
		return "", err
	}
	if info.ContainerJSONBase == nil || info.ID == "" {
		return "", ErrContainerIdentityMismatch
	}
	// Docker may expose the replacement before ContainerCreate returns its ID.
	if guard = s.activeConfig.Load(); guard != nil {
		opID := guard.replacement.opID
		if guard.protects(info.ID) || (opID != "" && (info.Config == nil || info.Config.Labels[recreationLabel] == opID)) {
			return "", ErrContainerRecreating
		}
	}
	return info.ID, nil
}

func (s *Service) mutateContainer(ctx context.Context, ref string, mutate func(string) error) error {
	if !s.mutationGate.TryRLock() {
		return ErrContainerRecreating
	}
	defer s.mutationGate.RUnlock()
	id, err := s.mutationTarget(ctx, ref)
	if err != nil {
		return err
	}
	if s.cacheRepo != nil {
		defer s.cacheRepo.InvalidateContainers()
	}
	return mutate(id)
}

// SetScheduleMigration wires the node-local scheduler before serving requests.
func (s *Service) SetScheduleMigration(replace func(context.Context, string, string) (int, error)) {
	s.replaceScheduledContainerID = replace
}

// ListContainers 列出容器
func (s *Service) ListContainers(ctx context.Context) ([]model.ContainerInfo, error) {
	// Check cache
	if cached, _, ok := s.cacheRepo.GetContainers(); ok {
		return cached, nil
	}

	containers, err := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}

	result := s.convertContainers(containers)
	s.cacheRepo.SetContainers(result)
	return result, nil
}

// ListContainersForce 强制刷新容器列表（不使用缓存）
func (s *Service) ListContainersForce(ctx context.Context) ([]model.ContainerInfo, error) {
	containers, err := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}

	result := s.convertContainers(containers)
	s.cacheRepo.SetContainers(result)
	return result, nil
}

// GetContainer 获取单个容器详情
func (s *Service) GetContainer(ctx context.Context, id string) (*model.ContainerInfo, error) {
	containers, err := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	for _, c := range containers {
		if strings.HasPrefix(c.ID, id) || c.ID == id || strings.Contains(c.ID, id) {
			result := s.convertContainers([]types.Container{c})
			return &result[0], nil
		}
	}
	return nil, fmt.Errorf("容器不存在")
}

// InspectContainer 获取容器完整配置
func (s *Service) InspectContainer(ctx context.Context, id string) (types.ContainerJSON, error) {
	return s.dockerRepo.ContainerInspect(ctx, id)
}

// StartContainer 启动容器
func (s *Service) StartContainer(ctx context.Context, id string) error {
	return s.mutateContainer(ctx, id, func(target string) error {
		return s.dockerRepo.ContainerStart(ctx, target, container.StartOptions{})
	})
}

// StopContainer 停止容器
func (s *Service) StopContainer(ctx context.Context, id string) error {
	return s.mutateContainer(ctx, id, func(target string) error {
		return s.dockerRepo.ContainerStop(ctx, target, nil)
	})
}

// RestartContainer 重启容器
func (s *Service) RestartContainer(ctx context.Context, id string) error {
	return s.mutateContainer(ctx, id, func(target string) error {
		return s.dockerRepo.ContainerRestart(ctx, target, nil)
	})
}

// RemoveContainer 删除容器
func (s *Service) RemoveContainer(ctx context.Context, id string, force bool) error {
	return s.mutateContainer(ctx, id, func(target string) error {
		return s.dockerRepo.ContainerRemove(ctx, target, container.RemoveOptions{Force: force})
	})
}

// RenameContainer 重命名容器
func (s *Service) RenameContainer(ctx context.Context, id, newName string) error {
	return s.mutateContainer(ctx, id, func(target string) error {
		return s.dockerRepo.ContainerRename(ctx, target, newName)
	})
}

// UpdateContainer preserves the legacy endpoint's sparse updates and CPU period.
func (s *Service) UpdateContainer(ctx context.Context, id string, memoryMiB int64, cpus float64, restart string) error {
	var update container.UpdateConfig
	if memoryMiB > 0 {
		update.Memory = memoryMiB * bytesPerMiB
		update.MemorySwap = update.Memory * 2
	}
	if cpus > 0 {
		update.CPUPeriod = defaultCPUPeriodMicros
		update.CPUQuota = int64(cpus * defaultCPUPeriodMicros)
	}
	update.RestartPolicy.Name = container.RestartPolicyMode(restart)
	return s.mutateContainer(ctx, id, func(target string) error {
		_, err := s.dockerRepo.ContainerUpdate(ctx, target, update)
		return err
	})
}

// PruneContainers 清理所有已停止容器。
func (s *Service) PruneContainers(ctx context.Context) (*model.PruneResult, error) {
	// Do not let Docker remove a stopped backup while SaveConfig is recreating a container.
	lock := s.configOperationLock()
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.cacheRepo != nil {
		defer s.cacheRepo.InvalidateContainers()
	}
	report, err := s.dockerRepo.ContainersPrune(ctx, filters.NewArgs())
	if err != nil {
		return nil, err
	}
	if report.ContainersDeleted == nil {
		report.ContainersDeleted = []string{}
	}
	return &model.PruneResult{
		ContainersDeleted: report.ContainersDeleted,
		SpaceReclaimed:    report.SpaceReclaimed,
	}, nil
}

// LogOptions 控制容器日志读取选项。
type LogOptions struct {
	Tail       string
	Follow     bool
	Timestamps bool
}

// GetContainerLogs 获取容器日志
func (s *Service) GetContainerLogs(ctx context.Context, id string, opts LogOptions) (io.ReadCloser, error) {
	tailValue := "100"
	if strings.EqualFold(strings.TrimSpace(opts.Tail), "all") {
		tailValue = "all"
	} else if strings.TrimSpace(opts.Tail) != "" {
		var tailOpt int64 = 100
		fmt.Sscanf(opts.Tail, "%d", &tailOpt)
		tailValue = fmt.Sprintf("%d", tailOpt)
	}
	return s.dockerRepo.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       tailValue,
		Timestamps: opts.Timestamps,
		Follow:     opts.Follow,
	})
}

// PullImage 拉取镜像
func (s *Service) PullImage(ctx context.Context, image string) error {
	return dockerrepo.PullImage(ctx, s.dockerRepo, dockerrepo.PullRequest{Name: image})
}

// convertContainers 转换 Docker 容器类型到模型
func (s *Service) convertContainers(containers []types.Container) []model.ContainerInfo {
	result := make([]model.ContainerInfo, 0, len(containers))
	for _, c := range containers {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}

		ports := ""
		var portMappings []string
		seenPorts := make(map[string]struct{}, len(c.Ports))
		for _, p := range c.Ports {
			if p.PublicPort != 0 {
				mapping := fmt.Sprintf("%d:%d", p.PublicPort, p.PrivatePort)
				if _, seen := seenPorts[mapping]; seen {
					continue
				}
				seenPorts[mapping] = struct{}{}
				portMappings = append(portMappings, mapping)
			}
		}
		if len(portMappings) > 0 {
			ports = strings.Join(portMappings, ", ")
		}

		result = append(result, model.ContainerInfo{
			ID:      c.ID[:12],
			Name:    name,
			Image:   c.Image,
			Status:  c.Status,
			Ports:   ports,
			Created: time.Unix(c.Created, 0).Format("2006-01-02 15:04:05"),
			State:   c.State,
		})
	}
	return result
}
