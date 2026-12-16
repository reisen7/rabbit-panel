package docker

import (
	"context"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/volume"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
)

// VolumeService 存储卷服务
type VolumeService struct {
	dockerRepo dockerrepo.Repository
}

// NewVolumeService 创建存储卷服务
func NewVolumeService(dr dockerrepo.Repository) *VolumeService {
	return &VolumeService{dockerRepo: dr}
}

// ListVolumes 列出存储卷
func (s *VolumeService) ListVolumes(ctx context.Context) ([]model.VolumeInfo, error) {
	resp, err := s.dockerRepo.VolumeList(ctx, volume.ListOptions{})
	if err != nil {
		return nil, err
	}

	containers, err := s.dockerRepo.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	usageMap := buildVolumeUsage(containers)

	result := make([]model.VolumeInfo, 0, len(resp.Volumes))
	for _, v := range resp.Volumes {
		usedBy := append([]string(nil), usageMap[v.Name]...)
		result = append(result, model.VolumeInfo{
			PruneKind:      volumePruneKind(v, usedBy),
			Name:           v.Name,
			Driver:         v.Driver,
			Mountpoint:     v.Mountpoint,
			Created:        v.CreatedAt,
			Scope:          v.Scope,
			Labels:         v.Labels,
			Options:        v.Options,
			Containers:     usedBy,
			ContainerCount: len(usedBy),
			InUse:          len(usedBy) > 0,
		})
	}
	return result, nil
}

// CreateVolume 创建存储卷
func (s *VolumeService) CreateVolume(ctx context.Context, req *model.CreateVolumeRequest) error {
	opts := volume.CreateOptions{
		Name:       req.Name,
		Driver:     req.Driver,
		DriverOpts: req.DriverOpts,
		Labels:     req.Labels,
	}
	_, err := s.dockerRepo.VolumeCreate(ctx, opts)
	return err
}

// RemoveVolume 删除存储卷
func (s *VolumeService) RemoveVolume(ctx context.Context, name string) error {
	return s.dockerRepo.VolumeRemove(ctx, name, false)
}

const anonymousVolumeLabel = "com.docker.volume.anonymous"

// Docker 只回收无挂载选项且没有容器引用的 local 卷，匿名标签的值通常为空。
func volumePruneKind(v *volume.Volume, usedBy []string) model.PruneKind {
	if len(usedBy) != 0 || v.Driver != "local" || len(v.Options) != 0 {
		return ""
	}
	if _, anonymous := v.Labels[anonymousVolumeLabel]; anonymous {
		return model.PruneAnonymous
	}
	return model.PruneNamed
}

func (s *VolumeService) PruneVolumes(ctx context.Context, req model.VolumePruneRequest) (*model.VolumePruneResult, error) {
	opts := filters.NewArgs()
	if req.IncludeNamed {
		opts.Add("all", "true")
	} else {
		opts.Add("label", anonymousVolumeLabel)
	}
	report, err := s.dockerRepo.VolumesPrune(ctx, opts)
	if err != nil {
		return nil, err
	}
	if report.VolumesDeleted == nil {
		report.VolumesDeleted = []string{}
	}
	return &model.VolumePruneResult{
		VolumesDeleted: report.VolumesDeleted,
		SpaceReclaimed: report.SpaceReclaimed,
	}, nil
}

func buildVolumeUsage(containers []types.Container) map[string][]string {
	usageMap := make(map[string][]string)
	for _, c := range containers {
		containerName := c.ID
		if len(c.Names) > 0 {
			containerName = strings.TrimPrefix(c.Names[0], "/")
		}
		for _, mount := range c.Mounts {
			if mount.Type == "volume" && mount.Name != "" {
				usageMap[mount.Name] = append(usageMap[mount.Name], containerName)
			}
		}
	}
	return usageMap
}
