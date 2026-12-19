package container

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	model "rabbit-panel/model/container"
)

const (
	recreationTimeout = 2 * time.Minute
	recoveryTimeout   = time.Minute
	startupProbeDelay = 500 * time.Millisecond
)

func (s *Service) recreateContainer(ctx context.Context, plan *configPlan, markExpectedStop func(string)) (model.ConfigResult, error) {
	if err := validateRecreation(plan.original, plan.confirmed); err != nil {
		return model.ConfigResult{}, err
	}
	replacement, err := s.prepareReplacement(ctx, plan)
	if err != nil {
		return model.ConfigResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return model.ConfigResult{}, err
	}

	// A disconnected browser must not strand a stopped backup.
	operation, cancel := context.WithTimeout(context.WithoutCancel(ctx), recreationTimeout)
	defer cancel()
	backup := containerBackup{
		id:           plan.original.ID,
		originalName: strings.TrimPrefix(plan.original.Name, "/"),
		wasRunning:   plan.original.State.Running,
	}
	if err := s.backupOriginal(operation, &backup, markExpectedStop); err != nil {
		return model.ConfigResult{}, err
	}

	networks := networkConfig(plan.original, &plan.host)
	created, err := s.dockerRepo.ContainerCreate(operation, replacement, &plan.host, networks, nil, plan.name)
	if err == nil && backup.wasRunning {
		err = s.startAndVerifyReplacement(operation, created.ID)
	}
	if err != nil {
		return model.ConfigResult{}, s.rollbackRecreation(operation, backup, created.ID, err)
	}

	result := model.ConfigResult{Status: "success", ContainerID: created.ID, Recreated: true}
	if err := s.dockerRepo.ContainerRemove(operation, backup.id, container.RemoveOptions{}); err != nil {
		result.Warning = fmt.Sprintf("重建成功，但备份 %s 清理失败: %v", backup.backupName, err)
	}
	if s.replaceScheduledContainerID != nil {
		migration, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := s.replaceScheduledContainerID(migration, backup.id, created.ID); err != nil {
			warning := fmt.Sprintf("重建成功，但定时任务目标迁移失败: %v", err)
			if result.Warning != "" {
				result.Warning += "；"
			}
			result.Warning += warning
		}
	}
	return result, nil
}

func validateRecreation(original types.ContainerJSON, confirmed bool) error {
	switch {
	case IsPanel(original):
		return errors.New("禁止在面板内重建 Rabbit Panel 自身")
	case original.HostConfig.AutoRemove || len(original.HostConfig.VolumesFrom) > 0:
		return errors.New("自动删除或继承其他容器卷的容器不支持重建")
	case !confirmed:
		return errors.New("请先确认重建容器")
	}
	return nil
}

func (s *Service) prepareReplacement(ctx context.Context, plan *configPlan) (*container.Config, error) {
	original := plan.original
	changes := plan.changes
	config := *original.Config
	if plan.mode == LegacyRecreate {
		preserveLegacyBindings(original, &changes)
	}
	if err := applyReplacementChanges(original, &config, &plan.host, changes); err != nil {
		return nil, err
	}

	image, _, err := s.dockerRepo.ImageInspectWithRaw(ctx, config.Image)
	if err != nil {
		return nil, fmt.Errorf("请先在目标节点确认本地镜像: %w", err)
	}
	if config.Image == original.Config.Image && original.Image != "" && image.ID != original.Image {
		return nil, errors.New("镜像标签已指向其他版本，请明确指定镜像 ID 或其他标签")
	}
	return &config, nil
}

type containerBackup struct {
	id           string
	originalName string
	backupName   string // Set only after a successful rename.
	wasRunning   bool
}

func (s *Service) backupOriginal(ctx context.Context, backup *containerBackup, markExpectedStop func(string)) error {
	if backup.wasRunning {
		if markExpectedStop != nil {
			markExpectedStop(backup.id)
		}
		if err := s.dockerRepo.ContainerStop(ctx, backup.id, nil); err != nil {
			return fmt.Errorf("停止原容器失败: %w", err)
		}
	}
	name := fmt.Sprintf("%s-backup-%d", backup.originalName, time.Now().UnixNano())
	if err := s.dockerRepo.ContainerRename(ctx, backup.id, name); err != nil {
		return s.rollbackRecreation(ctx, *backup, "", err)
	}
	backup.backupName = name
	return nil
}

func (s *Service) startAndVerifyReplacement(ctx context.Context, id string) error {
	if err := s.dockerRepo.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return err
	}
	// Start can succeed even if the entrypoint exits immediately.
	time.Sleep(startupProbeDelay)
	replacement, err := s.dockerRepo.ContainerInspect(ctx, id)
	if err != nil {
		return err
	}
	if replacement.ContainerJSONBase == nil || replacement.State == nil || !replacement.State.Running || replacement.State.Restarting {
		return errors.New("新容器启动后退出")
	}
	return nil
}

func (s *Service) rollbackRecreation(ctx context.Context, backup containerBackup, replacementID string, cause error) error {
	// Even when the operation has timed out, try every recovery step in order.
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoveryTimeout)
	defer cancel()
	var failures error
	if replacementID != "" {
		failures = errors.Join(failures, s.dockerRepo.ContainerRemove(recovery, replacementID, container.RemoveOptions{Force: true}))
	}
	if backup.backupName != "" {
		failures = errors.Join(failures, s.dockerRepo.ContainerRename(recovery, backup.id, backup.originalName))
	}
	if backup.wasRunning {
		failures = errors.Join(failures, s.dockerRepo.ContainerStart(recovery, backup.id, container.StartOptions{}))
	}
	if failures != nil {
		return fmt.Errorf("重建失败: %w；回滚未完成，请检查原容器 %s: %v", cause, backup.id, failures)
	}
	return fmt.Errorf("重建失败，已恢复原容器: %w", cause)
}
