package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"

	model "rabbit-panel/model/container"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	containers "rabbit-panel/service/container"
)

type agentPruneDocker struct {
	dockerrepo.Repository
	calls int
	err   error
}

func (d *agentPruneDocker) ContainersPrune(context.Context, filters.Args) (types.ContainersPruneReport, error) {
	d.calls++
	return types.ContainersPruneReport{
		ContainersDeleted: []string{"c1", "c2"},
		SpaceReclaimed:    2048,
	}, d.err
}

func TestPruneContainersToolUsesInjectedService(t *testing.T) {
	ctx := context.Background()
	d := &agentPruneDocker{}
	cache := cacherepo.New()
	cache.SetContainers(nil)
	svc := &Service{}
	svc.UseContainers(containers.New(d, cache))

	result := svc.executeTool(ctx, "prune_containers()")
	if d.calls != 1 || !strings.Contains(result, "2 个已停止容器") || !strings.Contains(result, "2048 字节") {
		t.Fatalf("calls = %d, result = %q", d.calls, result)
	}
	if _, _, ok := cache.GetContainers(); ok {
		t.Fatal("container cache was not invalidated by the service")
	}

	d.err = errors.New("docker prune failed")
	if result := svc.executeTool(ctx, "prune_containers()"); d.calls != 2 || result != "Error: docker prune failed" {
		t.Fatalf("calls = %d, error result = %q", d.calls, result)
	}
}

func TestPruneContainersToolWithoutServiceReturnsError(t *testing.T) {
	svc := &Service{}
	if result := svc.executeTool(context.Background(), "prune_containers()"); !strings.HasPrefix(result, "Error:") {
		t.Fatalf("result = %q, want an error", result)
	}
}

type agentRecreationDocker struct {
	diagnosisDockerStub
	inspectImage func()
}

func (d *agentRecreationDocker) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID: "original", Name: "/web", HostConfig: &container.HostConfig{}, State: &types.ContainerState{Running: true},
		},
		Config: &container.Config{Image: "fixture:1"},
	}, nil
}

func (d *agentRecreationDocker) ImageInspectWithRaw(context.Context, string) (types.ImageInspect, []byte, error) {
	d.inspectImage()
	return types.ImageInspect{}, nil, errors.New("stop after guard check")
}

func TestLocalContainerMutationsRespectActiveRecreation(t *testing.T) {
	ctx := t.Context()
	d := &agentRecreationDocker{}
	svc := &Service{dockerRepo: d}
	commands := []string{"start_container", "stop_container", "restart_container", "delete_container"}
	for _, command := range commands {
		if got := svc.executeLocalTool(ctx, command, []string{"original"}); !strings.HasPrefix(got, "Error:") {
			t.Errorf("%s without container service: %s", command, got)
		}
	}
	svc.UseContainers(containers.New(d, nil))
	// SaveConfig has published its guard before it asks Docker for the image.
	d.inspectImage = func() {
		for _, command := range commands {
			for _, ref := range []string{"original", "orig", "web"} {
				got := svc.executeLocalTool(ctx, command, []string{ref})
				if !strings.Contains(got, containers.ErrContainerRecreating.Error()) {
					t.Errorf("%s(%s) was not blocked: %s", command, ref, got)
				}
			}
		}
	}
	_, err := svc.containers.SaveConfig(ctx, model.ContainerConfigRequest{
		ContainerID: "original", ConfirmRecreate: true,
	}, containers.LegacyRecreate, nil)
	if err == nil || !strings.Contains(err.Error(), "stop after guard check") || d.count() != 0 {
		t.Fatalf("recreation error=%v, unexpected Docker mutations=%d", err, d.count())
	}
	for _, command := range commands {
		if got := svc.executeLocalTool(ctx, command, []string{"original"}); !strings.HasPrefix(got, "✅") {
			t.Errorf("%s after guard release: %s", command, got)
		}
	}
	if d.count() != len(commands) {
		t.Fatalf("Docker mutations after guard release=%d", d.count())
	}
}
