package container

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/exec"
	model "rabbit-panel/model/container"
	containers "rabbit-panel/service/container"
)

type guardedActionDocker struct {
	*batchActionDocker
	preparing chan struct{}
	update    container.UpdateConfig
}

func (d *guardedActionDocker) ImageInspectWithRaw(ctx context.Context, _ string) (types.ImageInspect, []byte, error) {
	close(d.preparing)
	<-ctx.Done()
	return types.ImageInspect{}, nil, ctx.Err()
}

func (d *guardedActionDocker) ContainerRename(_ context.Context, id, name string) error {
	return d.record("rename:"+name, id)
}

func (d *guardedActionDocker) ContainerUpdate(_ context.Context, id string, update container.UpdateConfig) (container.ContainerUpdateOKBody, error) {
	d.update = update
	return container.ContainerUpdateOKBody{}, d.record("update", id)
}

func TestRegisteredMutationRoutesRejectAliasesDuringReplacementPreparation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	d := &guardedActionDocker{
		batchActionDocker: &batchActionDocker{inspect: batchActionFixture(batchNonPanelFullID, "/web", "nginx:latest")},
		preparing:         make(chan struct{}),
	}
	d.inspect.State = &types.ContainerState{Running: true}
	d.inspect.HostConfig = &container.HostConfig{}
	svc := containers.New(d, nil)
	app := &config.App{ContainerService: svc, TerminalService: exec.NewTerminalService(d)}
	engine := gin.New()
	RegisterOperations(engine.Group("/api"), app)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := svc.SaveConfig(ctx, model.ContainerConfigRequest{
			ContainerID: "web", ConfirmRecreate: true,
		}, containers.LegacyRecreate, nil)
		done <- err
	}()
	select {
	case <-d.preparing:
	case err := <-done:
		t.Fatalf("did not reach image inspect: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	requests := []struct{ path, body string }{
		{"action", `{"container_id":"` + batchNonPanelFullID[:12] + `","action":"stop"}`},
		{"rename", `{"container_id":"web","new_name":"changed"}`},
		{"update", `{"container_id":"` + batchNonPanelFullID + `","memory":64,"cpus":0.5,"restart":"always"}`},
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/containers/"+path, strings.NewReader(body)))
		return rec
	}
	for _, req := range requests {
		rec := post(req.path, req.body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "重建中") {
			t.Fatalf("%s: %d %s", req.path, rec.Code, rec.Body)
		}
	}
	if len(d.calls) != 0 {
		t.Fatalf("mutations during preparation: %v", d.calls)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("prepare: %v", err)
	}
	for _, req := range requests {
		if rec := post(req.path, req.body); rec.Code != http.StatusOK {
			t.Fatalf("guard leaked for %s: %d %s", req.path, rec.Code, rec.Body)
		}
	}
	want := []string{"stop:" + batchNonPanelFullID[:12], "rename:changed:web", "update:" + batchNonPanelFullID}
	if !slices.Equal(d.calls, want) || d.update.Memory != 64<<20 || d.update.MemorySwap != 128<<20 ||
		d.update.CPUPeriod != 100000 || d.update.CPUQuota != 50000 || d.update.RestartPolicy.Name != "always" {
		t.Fatalf("legacy calls=%v update=%+v", d.calls, d.update)
	}
}

func TestInspectHidesOperationMarkerWithoutMutatingUserLabels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	d := &batchActionDocker{inspect: batchActionFixture(batchNonPanelFullID, "/web", "nginx:latest")}
	d.inspect.State = &types.ContainerState{}
	d.inspect.HostConfig = &container.HostConfig{}
	d.inspect.Config.Labels = map[string]string{"team": "example", "com.rabbit-panel.recreate-op": "internal"}
	engine := gin.New()
	RegisterOperations(engine.Group("/api"), &config.App{TerminalService: exec.NewTerminalService(d)})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/inspect?id=web", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "com.rabbit-panel.recreate-op") ||
		!strings.Contains(rec.Body.String(), `"team":"example"`) || d.inspect.Config.Labels["com.rabbit-panel.recreate-op"] != "internal" {
		t.Fatalf("status=%d body=%s labels=%v", rec.Code, rec.Body, d.inspect.Config.Labels)
	}
}
