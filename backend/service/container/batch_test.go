package container

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

const (
	batchPanelFullID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	batchNonPanelFullID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	batchOtherFullID    = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

type batchDocker struct {
	dockerrepo.Repository
	inspect      types.ContainerJSON
	inspectErr   error
	inspectCalls []string
	mutations    []string
}

func (d *batchDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	d.inspectCalls = append(d.inspectCalls, id)
	if d.inspectErr != nil {
		return types.ContainerJSON{}, d.inspectErr
	}
	return d.inspect, nil
}

func (d *batchDocker) recordMutation(name, id string) error {
	d.mutations = append(d.mutations, name+":"+id)
	return nil
}

func (d *batchDocker) ContainerStart(_ context.Context, id string, _ container.StartOptions) error {
	return d.recordMutation("start", id)
}

func (d *batchDocker) ContainerStop(_ context.Context, id string, _ *int) error {
	return d.recordMutation("stop", id)
}

func (d *batchDocker) ContainerRestart(_ context.Context, id string, _ *int) error {
	return d.recordMutation("restart", id)
}

func (d *batchDocker) ContainerRemove(_ context.Context, id string, _ container.RemoveOptions) error {
	return d.recordMutation("remove", id)
}

func batchInspectFixture(id, name, image string) types.ContainerJSON {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{ID: id, Name: name},
		Config:            &container.Config{Image: image},
	}
}

func newBatchTestService(d *batchDocker) *Service {
	return New(d, cacherepo.New())
}

func TestIsBatchProtectedActionGuardsDestructiveActions(t *testing.T) {
	for _, action := range []string{"stop", "restart", "remove"} {
		if !IsBatchProtectedAction(action) {
			t.Errorf("action %q must be protected", action)
		}
	}
	for _, action := range []string{"start", "", "pause", "prune", "STOP"} {
		if IsBatchProtectedAction(action) {
			t.Errorf("action %q must not be protected", action)
		}
	}
}

func TestVerifyBatchActionTargetRejectsPanelContainer(t *testing.T) {
	fixtures := []struct {
		name    string
		inspect types.ContainerJSON
	}{
		{"panel name", batchInspectFixture(batchPanelFullID, "/rabbit-panel", "nginx:latest")},
		{"panel image", batchInspectFixture(batchPanelFullID, "/web", "reisen7/rabbit-panel:1.2.3")},
		{"panel image without tag", batchInspectFixture(batchPanelFullID, "/web", "docker.io/reisen7/rabbit-panel")},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			for _, action := range []string{"stop", "restart", "remove"} {
				for _, requested := range []string{batchPanelFullID, batchPanelFullID[:12]} {
					docker := &batchDocker{inspect: fixture.inspect}
					svc := newBatchTestService(docker)

					verified, err := svc.VerifyBatchActionTarget(context.Background(), requested, action)
					if !errors.Is(err, ErrPanelContainerProtected) {
						t.Fatalf("action=%s ref=%s err=%v, want ErrPanelContainerProtected", action, requested, err)
					}
					if verified != "" {
						t.Fatalf("action=%s ref=%s returned id %q, want empty", action, requested, verified)
					}
					if len(docker.mutations) != 0 {
						t.Fatalf("action=%s ref=%s mutated containers: %v", action, requested, docker.mutations)
					}
					if len(docker.inspectCalls) != 1 {
						t.Fatalf("action=%s ref=%s inspect calls=%v, want 1", action, requested, docker.inspectCalls)
					}
				}
			}
		})
	}
}

func TestVerifyBatchActionTargetReturnsVerifiedFullID(t *testing.T) {
	docker := &batchDocker{inspect: batchInspectFixture(batchNonPanelFullID, "/web", "nginx:latest")}
	svc := newBatchTestService(docker)
	for _, requested := range []string{batchNonPanelFullID, batchNonPanelFullID[:12]} {
		verified, err := svc.VerifyBatchActionTarget(context.Background(), requested, "stop")
		if err != nil {
			t.Fatalf("ref=%s err=%v", requested, err)
		}
		if verified != batchNonPanelFullID {
			t.Fatalf("ref=%s verified=%q, want %q", requested, verified, batchNonPanelFullID)
		}
	}
	if len(docker.mutations) != 0 {
		t.Fatalf("verification mutated containers: %v", docker.mutations)
	}
}

func TestVerifyBatchActionTargetRejectsIdentityMismatch(t *testing.T) {
	cases := []struct {
		name    string
		inspect types.ContainerJSON
		request string
	}{
		{"different container id", batchInspectFixture(batchOtherFullID, "/web", "nginx:latest"), batchNonPanelFullID},
		{"requested id longer than inspected id", batchInspectFixture(batchNonPanelFullID, "/web", "nginx:latest"), batchNonPanelFullID + "ff"},
		{"missing base", types.ContainerJSON{Config: &container.Config{Image: "nginx"}}, batchNonPanelFullID},
		{"empty inspected id", batchInspectFixture("", "/web", "nginx:latest"), batchNonPanelFullID},
		{"empty requested id", batchInspectFixture(batchNonPanelFullID, "/web", "nginx:latest"), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			docker := &batchDocker{inspect: tc.inspect}
			svc := newBatchTestService(docker)

			verified, err := svc.VerifyBatchActionTarget(context.Background(), tc.request, "remove")
			if !errors.Is(err, ErrContainerIdentityMismatch) {
				t.Fatalf("err=%v, want ErrContainerIdentityMismatch", err)
			}
			if verified != "" {
				t.Fatalf("verified=%q, want empty", verified)
			}
			if len(docker.mutations) != 0 {
				t.Fatalf("mismatch mutated containers: %v", docker.mutations)
			}
		})
	}
}

func TestVerifyBatchActionTargetPropagatesInspectFailure(t *testing.T) {
	inspectErr := errors.New("inspect failed")
	docker := &batchDocker{inspectErr: inspectErr}
	svc := newBatchTestService(docker)

	verified, err := svc.VerifyBatchActionTarget(context.Background(), batchNonPanelFullID, "restart")
	if !errors.Is(err, inspectErr) {
		t.Fatalf("err=%v, want inspect failure", err)
	}
	if errors.Is(err, ErrContainerIdentityMismatch) || errors.Is(err, ErrPanelContainerProtected) {
		t.Fatalf("inspect failure misclassified as %v", err)
	}
	if verified != "" {
		t.Fatalf("verified=%q, want empty", verified)
	}
	if len(docker.mutations) != 0 {
		t.Fatalf("inspect failure mutated containers: %v", docker.mutations)
	}
}

func TestVerifyBatchActionTargetSkipsInspectForStart(t *testing.T) {
	docker := &batchDocker{inspectErr: errors.New("must not inspect")}
	svc := newBatchTestService(docker)

	verified, err := svc.VerifyBatchActionTarget(context.Background(), batchPanelFullID[:12], "start")
	if err != nil {
		t.Fatalf("err=%v, want nil", err)
	}
	if verified != batchPanelFullID[:12] {
		t.Fatalf("verified=%q, want requested reference untouched", verified)
	}
	if len(docker.inspectCalls) != 0 {
		t.Fatalf("start must not inspect: %v", docker.inspectCalls)
	}
	if len(docker.mutations) != 0 {
		t.Fatalf("verification mutated containers: %v", docker.mutations)
	}
}
