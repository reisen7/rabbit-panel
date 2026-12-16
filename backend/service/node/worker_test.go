package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types"

	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

type emptyDocker struct{ dockerrepo.Repository }

func (*emptyDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return nil, nil
}

func TestWorkerSingleReportPerTickAndReregister(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")

	prevInterval := workerReportInterval
	workerReportInterval = 30 * time.Millisecond
	t.Cleanup(func() { workerReportInterval = prevInterval })

	var (
		mu             sync.Mutex
		calls          []string
		failNextHB     = true
		reregisteredCh = make(chan struct{}, 1)
	)
	master := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/api/nodes/register":
			regCount := 0
			for _, c := range calls {
				if c == "/api/nodes/register" {
					regCount++
				}
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"success"}`))
			if regCount >= 2 {
				select {
				case reregisteredCh <- struct{}{}:
				default:
				}
			}
		case "/api/nodes/heartbeat":
			shouldFail := failNextHB
			failNextHB = false
			mu.Unlock()
			if shouldFail {
				// 模拟 Master 重启后丢失该节点记录，返回 404 触发立即重注册
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"节点未注册"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"success"}`))
		default:
			mu.Unlock()
			http.NotFound(w, r)
		}
	}))
	defer master.Close()

	dockerRepo := &emptyDocker{}
	ns := New(dockerRepo, cacherepo.New(), model.ModeWorker, "test-node-secret-32-chars-minimum!", "worker-test:3958", "0.0.0.0", "3958")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ns.StartWorkerWithContext(ctx, master.URL, "worker-test", "127.0.0.1:3958", "")

	select {
	case <-reregisteredCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for worker register -> heartbeat(404) -> re-register flow")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	ns.StopWorker(stopCtx)

	mu.Lock()
	snapshot := append([]string(nil), calls...)
	mu.Unlock()

	// 期望序列前缀：第 1 周期仅 register（不发冗余 heartbeat），第 2 周期发 heartbeat（遇 404 立刻回退 register）
	if len(snapshot) < 3 {
		t.Fatalf("expected at least 3 calls, got %v", snapshot)
	}
	if snapshot[0] != "/api/nodes/register" || snapshot[1] != "/api/nodes/heartbeat" || snapshot[2] != "/api/nodes/register" {
		t.Fatalf("unexpected call sequence: %v", snapshot)
	}
}
