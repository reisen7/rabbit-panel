package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"rabbit-panel/model"
)

func ConfigRevision(i types.ContainerJSON) string {
	// Docker may return mount points in a different order on each inspect.
	mounts := slices.Clone(i.Mounts)
	slices.SortFunc(mounts, func(a, b types.MountPoint) int { return strings.Compare(a.Destination, b.Destination) })
	data, _ := json.Marshal([]any{i.ID, i.Name, i.Config, i.HostConfig, i.State.Running, mounts, networkConfig(i, i.HostConfig)})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func IsPanel(i types.ContainerJSON) bool {
	host, _ := os.Hostname()
	if len(host) >= 12 && strings.HasPrefix(i.ID, host) || i.Name == "/rabbit-panel" {
		return true
	}
	image, _, _ := strings.Cut(i.Config.Image, "@")
	if idx := strings.LastIndex(image, ":"); idx > strings.LastIndex(image, "/") {
		image = image[:idx]
	}
	if image == "reisen7/rabbit-panel" || strings.HasSuffix(image, "/reisen7/rabbit-panel") || image != "" && image == os.Getenv("RABBIT_IMAGE") {
		return true
	}
	// Docker bind mounts for /etc/hostname also identify containers with a custom hostname.
	if len(i.ID) == 64 {
		mounts, _ := os.ReadFile("/proc/self/mountinfo")
		return strings.Contains(string(mounts), "/"+i.ID+"/hostname ")
	}
	return false
}

func ConfigCPUs(h *container.HostConfig) float64 {
	if h.NanoCPUs > 0 {
		return float64(h.NanoCPUs) / 1e9
	}
	if h.CPUQuota <= 0 {
		return 0
	}
	period := h.CPUPeriod
	if period <= 0 {
		period = 100000
	}
	return float64(h.CPUQuota) / float64(period)
}

var configName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// Build a sparse update and apply the same values to the copy used by create.
func resourceChanges(h *container.HostConfig, p model.ContainerChanges) (container.UpdateConfig, error) {
	var u container.UpdateConfig
	if p.Memory != nil {
		if *p.Memory < 0 || *p.Memory > math.MaxInt64/(1<<21) || *p.Memory > 0 && *p.Memory < 6 {
			return u, errors.New("内存应为 0 或至少 6 MiB")
		}
		mem := *p.Memory << 20
		if mem > 0 && mem < h.MemoryReservation {
			return u, errors.New("内存限制低于预留内存")
		}
		oldMem := h.Memory
		h.Memory = mem
		u.Memory = mem
		if mem == 0 {
			h.MemorySwap = 0
		} else if h.MemorySwap > 0 && h.MemorySwap == oldMem {
			h.MemorySwap = mem // swap explicitly disabled
			u.MemorySwap = mem
		} else if h.MemorySwap >= 0 && h.MemorySwap < mem {
			h.MemorySwap = 2 * mem
			u.MemorySwap = h.MemorySwap
		}
	}
	if p.CPUs != nil {
		cpu := *p.CPUs
		if cpu < 0 || cpu > 1e6 {
			return u, errors.New("CPU 限制无效")
		}
		switch {
		case cpu == 0:
			h.NanoCPUs, h.CPUQuota, h.CPUPeriod = 0, 0, 0
		case h.NanoCPUs == 0 && (h.CPUQuota != 0 || h.CPUPeriod > 0):
			if h.CPUPeriod <= 0 {
				h.CPUPeriod = 100000
			}
			h.CPUQuota = int64(math.Round(cpu * float64(h.CPUPeriod)))
			if h.CPUQuota < 1000 {
				return u, errors.New("CPU 配额至少为 1000 微秒")
			}
			u.CPUPeriod, u.CPUQuota = h.CPUPeriod, h.CPUQuota
		default:
			if cpu < 0.01 {
				return u, errors.New("CPU 限制至少为 0.01 核")
			}
			h.NanoCPUs = int64(math.Round(cpu * 1e9))
			u.NanoCPUs = h.NanoCPUs
		}
	}
	if p.Restart != nil {
		switch *p.Restart {
		case "always", "unless-stopped", "no", "on-failure":
		default:
			return u, errors.New("重启策略无效")
		}
		if string(h.RestartPolicy.Name) != *p.Restart {
			h.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyMode(*p.Restart)}
		}
		u.RestartPolicy = h.RestartPolicy
	}
	return u, nil
}

func (s *ContainerService) SaveConfig(ctx context.Context, req model.ContainerConfigRequest, legacy bool, expectedStop func(string)) (model.ConfigResult, error) {
	var result model.ConfigResult
	// Keep the revision check and mutations together, including requests by short ID.
	if !s.configMu.TryLock() {
		return result, errors.New("另一个容器配置正在保存，请稍后重试")
	}
	defer s.configMu.Unlock()
	i, err := s.dockerRepo.ContainerInspect(ctx, req.ContainerID)
	if err != nil {
		return result, err
	}
	if i.ContainerJSONBase == nil || i.Config == nil || i.HostConfig == nil || i.State == nil {
		return result, errors.New("容器配置不完整")
	}
	if !legacy && (req.ContainerID != i.ID || req.Revision != ConfigRevision(i)) {
		return result, errors.New("容器已变化，请重新打开配置")
	}
	if i.State.Paused || i.State.Restarting || i.State.Dead || i.State.Status == "removing" {
		return result, errors.New("当前容器状态不支持修改")
	}
	p := req.Changes
	name := strings.TrimPrefix(i.Name, "/")
	if p.Name != nil {
		if !configName.MatchString(*p.Name) {
			return result, errors.New("容器名称无效")
		}
		name = *p.Name
	}
	h := *i.HostConfig
	update, err := resourceChanges(&h, p)
	if err != nil {
		return result, err
	}
	if s.cacheRepo != nil {
		defer s.cacheRepo.InvalidateContainers()
	}
	result = model.ConfigResult{Status: "success", ContainerID: i.ID}
	if !legacy && !p.NeedsRecreate() {
		if p.Name == nil && p.Memory == nil && p.CPUs == nil && p.Restart == nil {
			return result, errors.New("没有配置变更")
		}
		return result, s.applyLive(ctx, i, name, p, update)
	}
	if IsPanel(i) {
		return result, errors.New("禁止在面板内重建 Rabbit Panel 自身")
	}
	if h.AutoRemove || len(h.VolumesFrom) > 0 {
		return result, errors.New("自动删除或继承其他容器卷的容器不支持重建")
	}
	if !req.ConfirmRecreate {
		return result, errors.New("请先确认重建容器")
	}
	c := *i.Config
	if legacy {
		preserveLegacyBindings(i, &p)
	}
	if err := prepareConfig(i, &c, &h, p); err != nil {
		return result, err
	}
	image, _, err := s.dockerRepo.ImageInspectWithRaw(ctx, c.Image)
	if err != nil {
		return result, fmt.Errorf("请先在目标节点确认本地镜像: %w", err)
	}
	if c.Image == i.Config.Image && i.Image != "" && image.ID != i.Image {
		return result, errors.New("镜像标签已指向其他版本，请明确指定镜像 ID 或其他标签")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	return s.replaceContainer(ctx, i, name, &c, &h, expectedStop)
}

func (s *ContainerService) applyLive(ctx context.Context, i types.ContainerJSON, name string, p model.ContainerChanges, u container.UpdateConfig) error {
	old := strings.TrimPrefix(i.Name, "/")
	if name != old {
		if err := s.dockerRepo.ContainerRename(ctx, i.ID, name); err != nil {
			return err
		}
	}
	if p.Memory == nil && p.CPUs == nil && p.Restart == nil {
		return nil
	}
	_, err := s.dockerRepo.ContainerUpdate(ctx, i.ID, u)
	if err != nil && name != old {
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if undo := s.dockerRepo.ContainerRename(rollback, i.ID, old); undo != nil {
			return fmt.Errorf("更新失败: %w；恢复名称失败: %v", err, undo)
		}
	}
	return err
}

func (s *ContainerService) replaceContainer(parent context.Context, i types.ContainerJSON, name string, c *container.Config, h *container.HostConfig, expectedStop func(string)) (model.ConfigResult, error) {
	var result model.ConfigResult
	// After the first mutation, a browser disconnect must not strand a stopped backup.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Minute)
	defer cancel()
	repo := s.dockerRepo
	orig := strings.TrimPrefix(i.Name, "/")
	backup := fmt.Sprintf("%s-backup-%d", orig, time.Now().UnixNano())
	if i.State.Running {
		if expectedStop != nil {
			expectedStop(i.ID)
		}
		if err := repo.ContainerStop(ctx, i.ID, nil); err != nil {
			return result, fmt.Errorf("停止原容器失败: %w", err)
		}
	}
	renamed := false
	rollback := func(id string, cause error) error {
		undo, done := context.WithTimeout(context.WithoutCancel(parent), time.Minute)
		defer done()
		var failures error
		if id != "" {
			failures = errors.Join(failures, repo.ContainerRemove(undo, id, container.RemoveOptions{Force: true}))
		}
		if renamed {
			failures = errors.Join(failures, repo.ContainerRename(undo, i.ID, orig))
		}
		if i.State.Running {
			failures = errors.Join(failures, repo.ContainerStart(undo, i.ID, container.StartOptions{}))
		}
		if failures != nil {
			return fmt.Errorf("重建失败: %w；回滚未完成，请检查原容器 %s: %v", cause, i.ID, failures)
		}
		return fmt.Errorf("重建失败，已恢复原容器: %w", cause)
	}
	if err := repo.ContainerRename(ctx, i.ID, backup); err != nil {
		return result, rollback("", err)
	}
	renamed = true
	created, err := repo.ContainerCreate(ctx, c, h, networkConfig(i, h), nil, name)
	if err != nil {
		return result, rollback(created.ID, err)
	}
	if i.State.Running {
		if err := repo.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
			return result, rollback(created.ID, err)
		}
		// Start can succeed even when the process immediately exits.
		time.Sleep(500 * time.Millisecond)
		next, err := repo.ContainerInspect(ctx, created.ID)
		if err != nil {
			return result, rollback(created.ID, err)
		}
		if next.ContainerJSONBase == nil || next.State == nil || !next.State.Running || next.State.Restarting {
			return result, rollback(created.ID, errors.New("新容器启动后退出"))
		}
	}
	result = model.ConfigResult{ContainerID: created.ID, Status: "success", Recreated: true}
	if err := repo.ContainerRemove(ctx, i.ID, container.RemoveOptions{}); err != nil {
		result.Warning = fmt.Sprintf("重建成功，但备份 %s 清理失败: %v", backup, err)
	}
	return result, nil
}
