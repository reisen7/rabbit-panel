package container

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	model "rabbit-panel/model/container"
)

type ConfigSaveMode uint8

const (
	SaveChanges ConfigSaveMode = iota
	// The old /recreate endpoint accepts short IDs, has no revision and always rebuilds.
	LegacyRecreate
	// UpgradeImage adopts a freshly pulled image tag and pins it to an immutable image ID.
	UpgradeImage
)

type configPlan struct {
	mode            ConfigSaveMode
	changes         model.ContainerChanges
	confirmed       bool
	checks          model.RecreationChecks
	original        types.ContainerJSON
	name            string
	host            container.HostConfig
	liveUpdate      container.UpdateConfig
	needsLiveUpdate bool
	ExpectedImageID string
}

func (s *Service) SaveConfig(ctx context.Context, req model.ContainerConfigRequest, mode ConfigSaveMode, markExpectedStop func(string)) (model.ConfigResult, error) {
	if err := req.RecreationChecks.Validate(); err != nil {
		return model.ConfigResult{}, err
	}
	// Short and full IDs may refer to the same container. Lock before inspect.
	lock := s.configOperationLock()
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	default:
		return model.ConfigResult{}, errors.New("另一个容器配置保存或清理操作正在进行，请稍后重试")
	}

	original, err := s.inspectForConfig(ctx, req.ContainerID)
	if err != nil {
		return model.ConfigResult{}, err
	}
	defer s.activeConfig.Store(nil)
	if err := validateConfigRequest(original, req, mode); err != nil {
		return model.ConfigResult{}, err
	}
	plan, err := prepareConfigChanges(original, req, mode)
	if err != nil {
		return model.ConfigResult{}, err
	}
	if s.cacheRepo != nil {
		defer s.cacheRepo.InvalidateContainers()
	}

	if plan.mode == LegacyRecreate || plan.changes.NeedsRecreate() {
		return s.recreateContainer(ctx, &plan, markExpectedStop)
	}
	if plan.changes.Name == nil && !plan.needsLiveUpdate {
		return model.ConfigResult{}, errors.New("没有配置变更")
	}
	return s.applyLiveChanges(ctx, &plan)
}

func validateConfigRequest(original types.ContainerJSON, req model.ContainerConfigRequest, mode ConfigSaveMode) error {
	if err := validateContainerModificationState(original); err != nil {
		return err
	}
	if mode != LegacyRecreate && (req.ContainerID != original.ID || req.Revision != ConfigRevision(original)) {
		return errors.New("容器已变化，请重新打开配置")
	}
	if name := req.Changes.Name; name != nil && !dockerNamePattern.MatchString(*name) {
		return errors.New("容器名称无效")
	}
	return nil
}

func validateContainerModificationState(original types.ContainerJSON) error {
	if original.ContainerJSONBase == nil || original.Config == nil || original.HostConfig == nil || original.State == nil {
		return errors.New("容器配置不完整")
	}
	state := original.State
	if state.Paused || state.Restarting || state.Dead || state.Status == "removing" {
		return errors.New("当前容器状态不支持修改")
	}
	return nil
}

// UpgradeContainer recreates a container with a freshly pulled image while
// requiring the target image ID to stay immutable throughout the recreation.
func (s *Service) UpgradeContainer(ctx context.Context, containerID, imageRef, expectedImageID string, checks model.RecreationChecks, markExpectedStop func(string)) (model.ConfigResult, error) {
	if err := checks.Validate(); err != nil {
		return model.ConfigResult{}, err
	}
	if err := ValidateUpgradeImageRef(imageRef); err != nil {
		return model.ConfigResult{}, err
	}
	lock := s.configOperationLock()
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	default:
		return model.ConfigResult{}, errors.New("另一个容器配置保存或清理操作正在进行，请稍后重试")
	}

	original, err := s.inspectForConfig(ctx, strings.TrimSpace(containerID))
	if err != nil {
		return model.ConfigResult{}, err
	}
	defer s.activeConfig.Store(nil)
	if err := validateContainerModificationState(original); err != nil {
		return model.ConfigResult{}, err
	}
	if IsPanel(original) {
		return model.ConfigResult{}, errors.New("禁止在面板内重建 Rabbit Panel 自身")
	}
	plan := configPlan{
		mode:            UpgradeImage,
		changes:         model.ContainerChanges{Image: &imageRef},
		confirmed:       true,
		checks:          checks,
		original:        original,
		name:            strings.TrimPrefix(original.Name, "/"),
		host:            *original.HostConfig,
		ExpectedImageID: expectedImageID,
	}
	if s.cacheRepo != nil {
		defer s.cacheRepo.InvalidateContainers()
	}
	return s.recreateContainer(ctx, &plan, markExpectedStop)
}

var dockerNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

func prepareConfigChanges(original types.ContainerJSON, req model.ContainerConfigRequest, mode ConfigSaveMode) (configPlan, error) {
	changes := req.Changes
	plan := configPlan{
		original:        original,
		mode:            mode,
		changes:         changes,
		confirmed:       req.ConfirmRecreate,
		checks:          req.RecreationChecks,
		name:            strings.TrimPrefix(original.Name, "/"),
		host:            *original.HostConfig,
		needsLiveUpdate: changes.Memory != nil || changes.CPUs != nil || changes.Restart != nil,
	}
	if changes.Name != nil {
		plan.name = *changes.Name
	}
	err := plan.prepareResourceLimits()
	return plan, err
}

const renameRollbackTimeout = 30 * time.Second

func (s *Service) applyLiveChanges(ctx context.Context, plan *configPlan) (model.ConfigResult, error) {
	originalName := strings.TrimPrefix(plan.original.Name, "/")
	id := plan.original.ID
	rename := plan.name != originalName
	if rename {
		if err := s.dockerRepo.ContainerRename(ctx, id, plan.name); err != nil {
			return model.ConfigResult{}, err
		}
	}
	result := model.ConfigResult{Status: "success", ContainerID: id}
	if !plan.needsLiveUpdate {
		return result, nil
	}
	_, err := s.dockerRepo.ContainerUpdate(ctx, id, plan.liveUpdate)
	if err == nil {
		return result, nil
	}
	if !rename {
		return model.ConfigResult{}, err
	}

	undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), renameRollbackTimeout)
	defer cancel()
	if restoreErr := s.dockerRepo.ContainerRename(undo, id, originalName); restoreErr != nil {
		return model.ConfigResult{}, fmt.Errorf("更新失败: %w；恢复名称失败: %v", err, restoreErr)
	}
	return model.ConfigResult{}, err
}

// ConfigLabels excludes the internal operation marker from inspect and exports.
func ConfigLabels(labels map[string]string) map[string]string {
	visible := maps.Clone(labels)
	delete(visible, recreationLabel)
	return visible
}

func ConfigRevision(original types.ContainerJSON) string {
	// Docker may return mount points in a different order on each inspect.
	mounts := slices.Clone(original.Mounts)
	slices.SortFunc(mounts, func(a, b types.MountPoint) int { return strings.Compare(a.Destination, b.Destination) })
	data, _ := json.Marshal([]any{original.ID, original.Name, original.Config, original.HostConfig, original.State.Running, mounts, networkConfig(original, original.HostConfig)})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func IsPanel(original types.ContainerJSON) bool {
	if original.ContainerJSONBase == nil {
		return false
	}
	host, _ := os.Hostname()
	if len(host) >= 12 && strings.HasPrefix(original.ID, host) || original.Name == "/rabbit-panel" {
		return true
	}
	if original.Config != nil {
		image, _, _ := strings.Cut(original.Config.Image, "@")
		if idx := strings.LastIndex(image, ":"); idx > strings.LastIndex(image, "/") {
			image = image[:idx]
		}
		if image == "reisen7/rabbit-panel" || strings.HasSuffix(image, "/reisen7/rabbit-panel") || image != "" && image == os.Getenv("RABBIT_IMAGE") {
			return true
		}
	}
	// Docker bind mounts for /etc/hostname also identify containers with a custom hostname.
	if len(original.ID) == 64 {
		mounts, _ := os.ReadFile("/proc/self/mountinfo")
		return strings.Contains(string(mounts), "/"+original.ID+"/hostname ")
	}
	return false
}
