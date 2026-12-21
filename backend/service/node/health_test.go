package node

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker/api/types"
	model "rabbit-panel/model/node"
	dockerrepo "rabbit-panel/repository/docker"
)

type healthDocker struct {
	dockerrepo.Repository
	err   error
	count int
}

func (d *healthDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return make([]types.Container, d.count), d.err
}
func TestDockerHealthPreservesMetricsAndExcludesNodesFromScheduling(t *testing.T) {
	repo := &healthDocker{count: 4}
	svc := New(repo, nil, model.ModeMaster, "", "master", "", "3958")
	before, _ := svc.GetNode("master")
	repo.err = errors.New("daemon disconnected")
	repo.count = 0
	svc.GetAllNodes()
	after, _ := svc.GetNode("master")
	if after.IsDockerHealthy() || after.Status != model.NodeStatusOnline || after.DockerError != "daemon disconnected" || after.Containers != 4 || after.CPU != before.CPU || after.Memory != before.Memory || after.Disk != before.Disk {
		t.Fatalf("master failure lost state: %+v", after)
	}
	svc.RegisterNode(&model.NodeInfo{ID: "legacy", Mode: model.ModeWorker, Containers: 3, CPU: 99, Memory: 99})
	if best, err := svc.SelectBestNode(); err != nil || best.ID != "legacy" {
		t.Fatalf("best=%+v %v", best, err)
	}
	bad := false
	svc.UpdateHeartbeatWithHealth(model.Heartbeat{NodeID: "legacy", DockerHealthy: &bad, DockerError: "daemon error"})
	worker, _ := svc.GetNode("legacy")
	if worker.IsDockerHealthy() || worker.Status != model.NodeStatusOnline || worker.Containers != 3 || worker.CPU != 99 {
		t.Fatalf("worker failure lost metrics: %+v", worker)
	}
	if _, err := svc.SelectBestNode(); !errors.Is(err, ErrNoAvailableNodes) {
		t.Fatalf("unhealthy selected: %v", err)
	}
	if _, err := NewScheduler(svc, repo, "", nil).ScheduleContainer(context.Background(), &model.ScheduleRequest{Image: "nginx", NodeID: "legacy"}); !errors.Is(err, ErrDockerUnhealthy) {
		t.Fatalf("explicit selection: %v", err)
	}
	svc.UpdateHeartbeatWithHealth(model.Heartbeat{NodeID: "legacy", Containers: 1}) // old Worker omitted health
	if best, err := svc.SelectBestNode(); err != nil || best.ID != "legacy" || !best.IsDockerHealthy() || best.DockerError != "" || best.Containers != 1 {
		t.Fatalf("legacy heartbeat: %+v %v", best, err)
	}
}
func TestWorkerLocalStatsPreserveLastSuccessfulCollection(t *testing.T) {
	repo := &healthDocker{count: 5}
	svc := New(repo, nil, model.ModeWorker, "", "worker", "", "")
	before := svc.localStats(context.Background())
	repo.count = 0
	repo.err = errors.New("Docker unavailable")
	after := svc.localStats(context.Background())
	if *after.DockerHealthy || after.Containers != 5 || after.CPU != before.CPU || after.Memory != before.Memory || after.Disk != before.Disk || after.DockerError == "" {
		t.Fatalf("failed stats=%+v", after)
	}
}
