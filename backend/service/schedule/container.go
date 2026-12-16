package schedule

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/docker/docker/api/types"

	model "rabbit-panel/model/schedule"
	"rabbit-panel/service/container"
)

type ContainerExecutor struct {
	Containers       *container.Service
	MarkExpectedStop func(string)
}

func (e ContainerExecutor) inspect(ctx context.Context, id string) (types.ContainerJSON, error) {
	info, err := e.Containers.InspectContainer(ctx, id)
	if err != nil {
		return info, fmt.Errorf("读取目标容器: %w", err)
	}
	if info.ContainerJSONBase == nil || info.Config == nil || info.State == nil || len(info.ID) != 64 || !strings.HasPrefix(info.ID, id) {
		return info, errors.New("目标容器信息不完整或 ID 已变更")
	}
	if container.IsPanel(info) {
		return info, errors.New("请勿对面板自身设置定时任务")
	}
	return info, nil
}

func (e ContainerExecutor) Resolve(ctx context.Context, id string) (string, string, error) {
	info, err := e.inspect(ctx, id)
	if err != nil {
		return "", "", err
	}
	return info.ID, strings.TrimPrefix(info.Name, "/"), nil
}

func (e ContainerExecutor) Execute(ctx context.Context, t model.Task) error {
	// Bind to the immutable ID, not a name that can be reused after recreation.
	info, err := e.inspect(ctx, t.ContainerID)
	if err != nil {
		return err
	}
	switch t.Action {
	case "check":
		if !info.State.Running || info.State.Paused || info.State.Restarting {
			return fmt.Errorf("容器状态: %s", info.State.Status)
		}
		if h := info.State.Health; h != nil && h.Status != "healthy" {
			return fmt.Errorf("健康检查: %s", h.Status)
		}
		return nil
	case "start":
		return e.Containers.StartContainer(ctx, info.ID)
	case "stop", "restart":
		if info.State.Running && e.MarkExpectedStop != nil {
			e.MarkExpectedStop(info.ID)
		}
		if t.Action == "stop" {
			return e.Containers.StopContainer(ctx, info.ID)
		}
		return e.Containers.RestartContainer(ctx, info.ID)
	default:
		return model.ErrInvalid
	}
}
