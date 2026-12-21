package container

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"

	model "rabbit-panel/model/container"
)

type recreatePruneDocker struct {
	*configDocker
	creating      chan struct{}
	resumeCreate  chan struct{}
	backupRemoved chan struct{}
	pruneCalled   chan struct{}
}

func (d *recreatePruneDocker) ContainerCreate(ctx context.Context, c *container.Config, h *container.HostConfig, n *network.NetworkingConfig, platform interface{}, name string) (container.CreateResponse, error) {
	close(d.creating)
	select {
	case <-ctx.Done():
		return container.CreateResponse{}, ctx.Err()
	case <-d.resumeCreate:
		return d.configDocker.ContainerCreate(ctx, c, h, n, platform, name)
	}
}

func (d *recreatePruneDocker) ContainerRemove(ctx context.Context, id string, opts container.RemoveOptions) error {
	if err := d.configDocker.ContainerRemove(ctx, id, opts); err != nil {
		return err
	}
	if id == d.inspect.ID {
		close(d.backupRemoved)
	}
	return nil
}

func (d *recreatePruneDocker) ContainersPrune(context.Context, filters.Args) (types.ContainersPruneReport, error) {
	close(d.pruneCalled)
	select {
	case <-d.backupRemoved:
		return types.ContainersPruneReport{ContainersDeleted: []string{"unrelated"}}, nil
	default:
		return types.ContainersPruneReport{}, errors.New("prune reached Docker while recreation still had a backup")
	}
}

func startBlockedRecreation(t *testing.T, ctx context.Context) (*Service, *recreatePruneDocker, func(), <-chan error) {
	t.Helper()
	d := &recreatePruneDocker{
		configDocker: configFixture(),
		creating:     make(chan struct{}), resumeCreate: make(chan struct{}),
		backupRemoved: make(chan struct{}), pruneCalled: make(chan struct{}),
	}
	resume := sync.OnceFunc(func() { close(d.resumeCreate) })
	t.Cleanup(resume)
	svc := &Service{dockerRepo: d}

	recreated := make(chan error, 1)
	go func() {
		result, err := svc.SaveConfig(ctx, model.ContainerConfigRequest{
			ContainerID: d.inspect.ID, ConfirmRecreate: true,
		}, LegacyRecreate, nil)
		if err == nil && !result.Recreated {
			err = errors.New("container was not recreated")
		}
		recreated <- err
	}()
	select {
	case <-d.creating:
	case err := <-recreated:
		t.Fatalf("recreation stopped before creating replacement: %v", err)
	case <-ctx.Done():
		t.Fatal("recreation did not reach replacement creation")
	}
	return svc, d, resume, recreated
}

func TestPruneContainersWaitsForRecreationToFinish(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	svc, d, resume, recreated := startBlockedRecreation(t, ctx)
	pruneStarted, pruned := make(chan struct{}), make(chan error, 1)
	go func() {
		close(pruneStarted)
		result, err := svc.PruneContainers(ctx)
		if err == nil && len(result.ContainersDeleted) != 1 {
			err = errors.New("unexpected prune report")
		}
		pruned <- err
	}()
	<-pruneStarted
	select {
	case <-d.pruneCalled:
		t.Error("prune reached Docker while recreation was blocked")
	case <-time.After(50 * time.Millisecond):
	}
	resume()

	for _, result := range []struct {
		operation string
		done      <-chan error
	}{{"recreate", recreated}, {"prune", pruned}} {
		select {
		case err := <-result.done:
			if err != nil {
				t.Errorf("%s: %v", result.operation, err)
			}
		case <-ctx.Done():
			t.Fatalf("%s did not finish", result.operation)
		}
	}
}

type pruneWaitContext struct {
	context.Context
	observeDone func()
}

func (c pruneWaitContext) Done() <-chan struct{} {
	c.observeDone()
	return c.Context.Done()
}

func TestPruneContainersCancelsWhileWaitingForRecreation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	svc, d, resume, recreated := startBlockedRecreation(t, ctx)
	pruneCtx, cancelPrune := context.WithCancel(ctx)
	defer cancelPrune()

	waiting := make(chan struct{})
	pruned := make(chan error, 1)
	go func() {
		result, err := svc.PruneContainers(pruneWaitContext{pruneCtx, sync.OnceFunc(func() { close(waiting) })})
		if result != nil {
			err = errors.New("canceled prune returned a report")
		}
		pruned <- err
	}()
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal("prune did not reach the cancelable wait")
	}
	cancelPrune()
	select {
	case err := <-pruned:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prune returned %v; want context.Canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("prune did not return while recreation held the lock")
	}
	select {
	case <-d.pruneCalled:
		t.Fatal("canceled prune reached Docker")
	default:
	}

	resume()
	select {
	case err := <-recreated:
		if err != nil {
			t.Errorf("recreate: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("recreation did not finish")
	}
}
