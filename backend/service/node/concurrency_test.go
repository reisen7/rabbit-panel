package node

import (
	"fmt"
	"sync"
	"testing"

	model "rabbit-panel/model/node"
)

func TestNodeServiceConcurrentReadWriteAndIsolation(t *testing.T) {
	dockerStub := &emptyDocker{}
	ns := New(dockerStub, nil, "master", "secret", "master:3958", "127.0.0.1", "3958")
	ns.RegisterNode(&model.NodeInfo{
		ID:      "worker-1:3958",
		Name:    "worker-1",
		Address: "192.168.1.20:3958",
		Mode:    model.ModeWorker,
		Labels:  map[string]string{"env": "prod"},
	})

	// 验证返回值是副本，外部修改不影响内部状态
	got, ok := ns.GetNode("worker-1:3958")
	if !ok {
		t.Fatal("expected worker-1")
	}
	got.Name = "tampered"
	got.Labels["env"] = "hacked"

	again, ok := ns.GetNode("worker-1:3958")
	if !ok || again.Name != "worker-1" || again.Labels["env"] != "prod" {
		t.Fatalf("GetNode returned aliased pointer/map: %+v", again)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				ns.UpdateHeartbeat("worker-1:3958", model.SystemStats{CPU: float64(j), Memory: float64(id)}, j)
				ns.RegisterNode(&model.NodeInfo{
					ID:      fmt.Sprintf("w-%d:3958", id),
					Name:    fmt.Sprintf("w-%d", id),
					Address: fmt.Sprintf("192.168.1.%d:3958", 30+id),
					Mode:    model.ModeWorker,
				})
			}
		}(i)
	}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				nodes := ns.GetAllNodes()
				for _, n := range nodes {
					_ = n.LastSeenStr
				}
				_, _ = ns.GetNode("worker-1:3958")
				_, _ = ns.SelectBestNode()
			}
		}()
	}
	wg.Wait()
}
