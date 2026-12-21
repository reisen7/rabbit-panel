package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"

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
