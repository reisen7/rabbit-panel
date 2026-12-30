package container

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/errdefs"
	"github.com/google/uuid"

	model "rabbit-panel/model/container"
)

const recreationLabel = "com.rabbit-panel.recreate-op"

const (
	stopPhaseTimeout             = 45 * time.Second
	maxStopTimeoutSeconds        = 30
	backupRenameTimeout          = 30 * time.Second
	createReplacementTimeout     = 60 * time.Second
	startReplacementTimeout      = 30 * time.Second
	backupCleanupTimeout         = 15 * time.Second
	finalReplacementCheckTimeout = 2 * time.Second
	prepareReplacementTimeout    = 30 * time.Second
	recoveryTimeout              = time.Minute
)

func (s *Service) recreateContainer(ctx context.Context, plan *configPlan, markExpectedStop func(string)) (model.ConfigResult, error) {
	if err := validateRecreation(plan.original, plan.confirmed); err != nil {
		return model.ConfigResult{}, err
	}
	s.recreateMu.Lock()
	if s.recreateClosing {
		s.recreateMu.Unlock()
		return model.ConfigResult{}, errors.New("服务正在关闭，已拒绝容器重建")
	}
	s.recreateWG.Add(1)
	s.recreateMu.Unlock()
	defer s.recreateWG.Done()
	replacement, err := s.prepareReplacement(ctx, plan)
	if err != nil {
		return model.ConfigResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return model.ConfigResult{}, err
	}

	attempt := replacementAttempt{opID: uuid.NewString()}
	replacement.Labels = maps.Clone(replacement.Labels)
	if replacement.Labels == nil {
		replacement.Labels = make(map[string]string)
	}
	replacement.Labels[recreationLabel] = attempt.opID

	// A disconnected browser must not strand a stopped backup.
	detached := context.WithoutCancel(ctx)

	backup := containerBackup{
		id:           plan.original.ID,
		originalName: strings.TrimPrefix(plan.original.Name, "/"),
		wasRunning:   plan.original.State.Running,
	}
	if err := s.backupOriginal(detached, &backup, plan.original, markExpectedStop); err != nil {
		return model.ConfigResult{}, err
	}

	s.activeConfig.Store(&recreationGuard{originalID: backup.id, replacement: attempt})

	createCtx, cancelCreate := context.WithTimeout(detached, createReplacementTimeout)
	networks := networkConfig(plan.original, &plan.host)
	created, err := s.dockerRepo.ContainerCreate(createCtx, replacement, &plan.host, networks, nil, plan.name)
	cancelCreate()
	attempt.id = strings.TrimSpace(created.ID)
	if err == nil && attempt.id == "" {
		err = errors.New("创建替代容器未返回有效容器 ID")
	}
	if attempt.id != "" {
		s.activeConfig.Store(&recreationGuard{originalID: backup.id, replacement: attempt})
	}
	if err == nil && plan.ExpectedImageID != "" {
		verifyCtx, cancelVerify := context.WithTimeout(detached, finalReplacementCheckTimeout)
		createdInfo, verifyErr := s.dockerRepo.ContainerInspect(verifyCtx, attempt.id)
		cancelVerify()
		switch {
		case verifyErr != nil:
			err = fmt.Errorf("验证新容器镜像失败: %w", verifyErr)
		case createdInfo.ContainerJSONBase == nil:
			err = errors.New("新容器状态缺失")
		case createdInfo.Image == "" || createdInfo.Image != plan.ExpectedImageID:
			err = errors.New("新容器镜像与预期不一致")
		}
	}
	if err == nil && backup.wasRunning {
		err = s.startAndVerifyReplacement(detached, attempt.id, plan.checks)
	}
	if err != nil {
		return model.ConfigResult{}, s.rollbackRecreation(detached, backup, attempt, err)
	}

	result := model.ConfigResult{Status: "success", ContainerID: attempt.id, Recreated: true}
	cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), backupCleanupTimeout)
	err = s.dockerRepo.ContainerRemove(cleanupCtx, backup.id, container.RemoveOptions{})
	cancelCleanup()
	if err != nil {
		result.Warning = fmt.Sprintf("重建成功，但备份 %s 清理失败: %v", backup.backupName, err)
	}
	if s.replaceScheduledContainerID != nil {
		migration, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := s.replaceScheduledContainerID(migration, backup.id, attempt.id); err != nil {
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
	inspectCtx, cancelInspect := context.WithTimeout(ctx, prepareReplacementTimeout)
	image, _, err := s.dockerRepo.ImageInspectWithRaw(inspectCtx, config.Image)
	cancelInspect()
	if err != nil {
		return nil, fmt.Errorf("请先在目标节点确认本地镜像: %w", err)
	}
	if plan.mode == UpgradeImage {
		if plan.ExpectedImageID == "" || image.ID != plan.ExpectedImageID {
			return nil, errors.New("镜像标签已发生变化，请重新尝试升级")
		}
	} else if config.Image == original.Config.Image && original.Image != "" && image.ID != original.Image {
		return nil, errors.New("镜像标签已指向其他版本，请明确指定镜像 ID 或其他标签")
	}
	if config.Image != original.Config.Image || (original.Image != "" && image.ID != original.Image) {
		if err := s.resetInheritedHealthcheck(ctx, original, &config, plan.mode); err != nil {
			return nil, err
		}
	}
	// A tag can move after this inspect, even for a configuration-only edit.
	plan.ExpectedImageID = image.ID
	return &config, nil
}

// resetInheritedHealthcheck lets Docker apply the replacement image's HEALTHCHECK
// when the original healthcheck merely came from the old image.
func (s *Service) resetInheritedHealthcheck(ctx context.Context, original types.ContainerJSON, config *container.Config, mode ConfigSaveMode) error {
	originalHealth := original.Config.Healthcheck
	if originalHealth == nil {
		return nil
	}
	ref := original.Image
	if ref == "" {
		ref = original.Config.Image
	}
	inspectCtx, cancelInspect := context.WithTimeout(ctx, prepareReplacementTimeout)
	originalImage, _, err := s.dockerRepo.ImageInspectWithRaw(inspectCtx, ref)
	cancelInspect()
	if err != nil {
		if isHealthcheckDisabled(originalHealth) {
			return nil
		}
		if mode == UpgradeImage {
			return fmt.Errorf("无法确认原镜像健康检查配置，已中止升级: %w", err)
		}
		config.Healthcheck = nil
		return nil
	}
	if originalImage.Config != nil && reflect.DeepEqual(originalHealth, originalImage.Config.Healthcheck) {
		config.Healthcheck = nil
	}
	return nil
}

func isHealthcheckDisabled(health *container.HealthConfig) bool {
	return health != nil && len(health.Test) > 0 && health.Test[0] == "NONE"
}

type containerBackup struct {
	id              string
	originalName    string
	backupName      string // Set only after a successful rename.
	wasRunning      bool
	renameAmbiguous bool // Rename request failed but Docker may have applied it.
}

func (s *Service) backupOriginal(parent context.Context, backup *containerBackup, original types.ContainerJSON, markExpectedStop func(string)) error {
	if backup.wasRunning {
		if markExpectedStop != nil {
			markExpectedStop(backup.id)
		}
		if err := s.stopOriginal(parent, original); err != nil {
			return err
		}
	}
	renameCtx, cancelRename := context.WithTimeout(parent, backupRenameTimeout)
	name := fmt.Sprintf("%s-backup-%d", backup.originalName, time.Now().UnixNano())
	renameErr := s.dockerRepo.ContainerRename(renameCtx, backup.id, name)
	cancelRename()
	if renameErr != nil {
		// A timed-out or failed rename request may still have been applied by Docker.
		// Mark it ambiguous so rollback re-inspects and restores the original name.
		inspectCtx, cancelInspect := context.WithTimeout(parent, backupCleanupTimeout)
		info, inspectErr := s.dockerRepo.ContainerInspect(inspectCtx, backup.id)
		cancelInspect()
		if inspectErr == nil && info.ContainerJSONBase != nil {
			if currentName := strings.TrimPrefix(info.Name, "/"); currentName != "" && currentName != backup.originalName {
				backup.backupName = currentName
			}
		}
		backup.renameAmbiguous = true
		return s.rollbackRecreation(parent, *backup, replacementAttempt{}, renameErr)
	}
	backup.backupName = name
	return nil
}

func (s *Service) stopOriginal(parent context.Context, original types.ContainerJSON) error {
	stopTimeout := maxStopTimeoutSeconds
	if original.Config != nil && original.Config.StopTimeout != nil &&
		*original.Config.StopTimeout > 0 && *original.Config.StopTimeout < stopTimeout {
		stopTimeout = *original.Config.StopTimeout
	}
	stopCtx, cancelStop := context.WithTimeout(parent, stopPhaseTimeout)
	err := s.dockerRepo.ContainerStop(stopCtx, original.ID, &stopTimeout)
	cancelStop()
	if err == nil {
		return nil
	}

	// Docker may have stopped the container even though the stop request failed or timed out.
	recovery, cancelRecovery := context.WithTimeout(context.WithoutCancel(parent), recoveryTimeout)
	defer cancelRecovery()
	inspected, inspectErr := s.dockerRepo.ContainerInspect(recovery, original.ID)
	if inspectErr != nil {
		return fmt.Errorf("停止原容器失败: %w；无法确认原容器状态: %v", err, inspectErr)
	}
	if inspected.ContainerJSONBase == nil || inspected.State == nil {
		return fmt.Errorf("停止原容器失败: %w；无法确认原容器状态", err)
	}
	if inspected.State.Running {
		return fmt.Errorf("停止原容器失败（原容器仍在运行）: %w", err)
	}
	if restartErr := s.dockerRepo.ContainerStart(recovery, original.ID, container.StartOptions{}); restartErr != nil {
		return fmt.Errorf("停止原容器失败: %w；检测到原容器已停止，自动重新启动原容器失败: %v", err, restartErr)
	}
	return fmt.Errorf("停止原容器失败: %w；检测到原容器已停止，已重新启动原容器", err)
}

func HasHealthcheck(config *container.Config) bool {
	return config != nil && config.Healthcheck != nil &&
		len(config.Healthcheck.Test) > 0 && config.Healthcheck.Test[0] != "NONE"
}

func (s *Service) startAndVerifyReplacement(ctx context.Context, id string, checks model.RecreationChecks) error {
	startCtx, cancelStart := context.WithTimeout(ctx, startReplacementTimeout)
	err := s.dockerRepo.ContainerStart(startCtx, id, container.StartOptions{})
	cancelStart()
	if err != nil {
		return fmt.Errorf("启动新容器失败: %w", err)
	}
	started := time.Now()
	// Inspect the created container: Docker can merge a new image's HEALTHCHECK.
	inspectCtx, cancelInspect := context.WithTimeout(ctx, firstInspectTimeout(checks))
	replacement, err := s.inspectRunningReplacement(inspectCtx, id)
	cancelInspect()
	if err != nil {
		return err
	}

	seconds := replacementCheckSeconds(replacement.Config, checks)
	deadline := started.Add(time.Duration(seconds) * time.Second)
	// Verification owns a fresh budget from ContainerStart, plus a short final probe grace.
	verifyCtx, cancelVerify := context.WithTimeout(ctx, max(0, time.Until(deadline))+finalReplacementCheckTimeout)
	defer cancelVerify()
	if HasHealthcheck(replacement.Config) {
		return s.waitForReplacementHealth(verifyCtx, id, deadline, seconds, replacement.State)
	}
	return s.observeReplacementStability(verifyCtx, id, deadline)
}

func firstInspectTimeout(checks model.RecreationChecks) time.Duration {
	seconds := 0
	for _, candidate := range []int{checks.HealthTimeoutSeconds, checks.StabilitySeconds} {
		if candidate > 0 && (seconds == 0 || candidate < seconds) {
			seconds = candidate
		}
	}
	if seconds == 0 {
		// The default no-healthcheck window is the tightest possible check budget.
		seconds = 3
	}
	return min(max(time.Duration(seconds)*time.Second, 5*time.Second), 15*time.Second)
}

func replacementCheckSeconds(config *container.Config, checks model.RecreationChecks) int {
	if HasHealthcheck(config) {
		if checks.HealthTimeoutSeconds > 0 {
			return checks.HealthTimeoutSeconds
		}
		return 60
	}
	if checks.StabilitySeconds > 0 {
		return checks.StabilitySeconds
	}
	return 3
}

func (s *Service) inspectRunningReplacement(ctx context.Context, id string) (types.ContainerJSON, error) {
	replacement, err := s.dockerRepo.ContainerInspect(ctx, id)
	if err != nil {
		return replacement, fmt.Errorf("检查新容器状态失败: %w", err)
	}
	switch {
	case replacement.ContainerJSONBase == nil || replacement.State == nil:
		return replacement, errors.New("新容器状态缺失")
	case replacement.State.Restarting || replacement.RestartCount > 0:
		return replacement, errors.New("新容器启动后发生重启")
	case !replacement.State.Running:
		return replacement, fmt.Errorf("新容器启动后退出（退出码 %d）", replacement.State.ExitCode)
	}
	return replacement, nil
}

func replacementHealth(state *types.ContainerState) (bool, error) {
	if state == nil || state.Health == nil {
		return false, nil
	}
	switch state.Health.Status {
	case "healthy":
		return true, nil
	case "unhealthy":
		return true, errors.New("新容器未通过 Docker 健康检查（unhealthy）")
	default:
		return false, nil
	}
}

func (s *Service) waitForReplacementHealth(base context.Context, id string, deadline time.Time, seconds int, state *types.ContainerState) error {
	for {
		if done, err := replacementHealth(state); done {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return s.confirmReplacementHealth(base, id, seconds)
		}
		if err := waitForReplacementProbe(base, min(s.recreationProbeInterval, remaining)); err != nil {
			if base.Err() != nil {
				return fmt.Errorf("检查新容器健康状态失败: %w", base.Err())
			}
			return fmt.Errorf("等待新容器通过 Docker 健康检查超时（%d 秒）", seconds)
		}
		if time.Until(deadline) <= 0 {
			return s.confirmReplacementHealth(base, id, seconds)
		}
		probeCtx, cancelProbe := context.WithTimeout(base, time.Until(deadline))
		next, err := s.inspectRunningReplacement(probeCtx, id)
		timedOut := probeCtx.Err() == context.DeadlineExceeded
		cancelProbe()
		if timedOut {
			return s.confirmReplacementHealth(base, id, seconds)
		}
		if err != nil {
			if base.Err() != nil {
				return fmt.Errorf("检查新容器健康状态失败: %w", base.Err())
			}
			return err
		}
		state = next.State
	}
}

func (s *Service) confirmReplacementHealth(base context.Context, id string, seconds int) error {
	probeCtx, cancel := context.WithTimeout(base, finalReplacementCheckTimeout)
	defer cancel()
	next, err := s.inspectRunningReplacement(probeCtx, id)
	if err != nil {
		if probeCtx.Err() != nil {
			return fmt.Errorf("等待新容器通过 Docker 健康检查超时（%d 秒）", seconds)
		}
		return err
	}
	if done, healthErr := replacementHealth(next.State); done {
		return healthErr
	}
	return fmt.Errorf("等待新容器通过 Docker 健康检查超时（%d 秒）", seconds)
}

func (s *Service) observeReplacementStability(ctx context.Context, id string, deadline time.Time) error {
	for {
		remaining := time.Until(deadline)
		finalProbe := remaining <= s.recreationProbeInterval
		if err := waitForReplacementProbe(ctx, max(0, min(s.recreationProbeInterval, remaining))); err != nil {
			return fmt.Errorf("观察新容器稳定运行失败: %w", err)
		}
		if _, err := s.inspectRunningReplacement(ctx, id); err != nil {
			return err
		}
		if finalProbe {
			return nil
		}
	}
}

func waitForReplacementProbe(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

func (s *Service) restoreBackupName(ctx context.Context, backup containerBackup) error {
	needsRename := backup.backupName != ""
	if backup.renameAmbiguous {
		info, err := s.dockerRepo.ContainerInspect(ctx, backup.id)
		switch {
		case err != nil || info.ContainerJSONBase == nil:
			// Name cannot be confirmed; attempt to restore the original name.
			needsRename = true
		default:
			needsRename = strings.TrimPrefix(info.Name, "/") != backup.originalName
		}
	}
	if !needsRename {
		return nil
	}
	return s.dockerRepo.ContainerRename(ctx, backup.id, backup.originalName)
}

type replacementAttempt struct {
	id, opID string
}

// Names can be reused or changed while the create response is in flight.
// Only the unique operation marker can identify a replacement without its ID.
func (s *Service) findReplacement(ctx context.Context, backupID string, attempt replacementAttempt) (string, error) {
	if attempt.id != "" || attempt.opID == "" {
		return attempt.id, nil
	}
	items, err := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", recreationLabel+"="+attempt.opID)),
	})
	if err != nil {
		return "", fmt.Errorf("按重建标记 %s 查询替代容器失败: %w", attempt.opID, err)
	}
	var id string
	for _, c := range items {
		if c.ID == backupID || c.Labels[recreationLabel] != attempt.opID {
			continue
		}
		if c.ID == "" || id != "" {
			return "", fmt.Errorf("重建标记 %s 对应的替代容器身份缺失或不唯一", attempt.opID)
		}
		id = c.ID
	}
	return id, nil
}

// A failed force-remove can mean either a lost response or a live writer.
func (s *Service) removeReplacement(ctx context.Context, id string) (stopped bool, err error) {
	removeErr := s.dockerRepo.ContainerRemove(ctx, id, container.RemoveOptions{Force: true})
	if removeErr == nil || errdefs.IsNotFound(removeErr) {
		return true, nil
	}
	cleanupErr := fmt.Errorf("删除替代容器 %s 失败: %w", id, removeErr)
	info, inspectErr := s.dockerRepo.ContainerInspect(ctx, id)
	switch {
	case errdefs.IsNotFound(inspectErr):
		return true, nil
	case inspectErr != nil:
		return false, fmt.Errorf("%w；检查状态失败: %w", cleanupErr, inspectErr)
	case info.ContainerJSONBase == nil || info.State == nil:
		return false, fmt.Errorf("%w；替代容器状态缺失", cleanupErr)
	case info.State.Running || info.State.Restarting || info.State.Paused:
		return false, fmt.Errorf("%w；替代容器尚未停止", cleanupErr)
	default:
		return true, fmt.Errorf("%w；替代容器已停止但仍需清理", cleanupErr)
	}
}

func (s *Service) rollbackRecreation(ctx context.Context, backup containerBackup, attempt replacementAttempt, cause error) error {
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoveryTimeout)
	defer cancel()
	replacementID, cleanupErr := s.findReplacement(recovery, backup.id, attempt)
	canRestore := cleanupErr == nil
	if replacementID != "" {
		canRestore, cleanupErr = s.removeReplacement(recovery, replacementID)
	}
	if !canRestore {
		return fmt.Errorf("重建失败: %w；回滚未完成: %w；为防止两个容器同时写入共享卷，已中止回滚并保留备份 %s，请人工干预", cause, cleanupErr, backup.id)
	}
	var failures error
	if backup.backupName != "" || backup.renameAmbiguous {
		failures = errors.Join(failures, s.restoreBackupName(recovery, backup))
	}
	if backup.wasRunning {
		failures = errors.Join(failures, s.dockerRepo.ContainerStart(recovery, backup.id, container.StartOptions{}))
	}
	if failures != nil {
		return fmt.Errorf("重建失败: %w；回滚未完成，请检查原容器 %s: %w", cause, backup.id, errors.Join(cleanupErr, failures))
	}
	if cleanupErr != nil {
		return fmt.Errorf("重建失败，已恢复原容器: %w；%w", cause, cleanupErr)
	}
	return fmt.Errorf("重建失败，已恢复原容器: %w", cause)
}
