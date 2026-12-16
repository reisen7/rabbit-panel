package schedule

import (
	"context"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	docker "github.com/docker/docker/api/types/container"

	model "rabbit-panel/model/schedule"
	"rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/service/container"
)

type fakeDocker struct {
	dockerrepo.Repository
	info   types.ContainerJSON
	action string
}

func (d *fakeDocker) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	return d.info, nil
}
func (d *fakeDocker) ContainerStart(_ context.Context, id string, _ docker.StartOptions) error {
	d.action = "start:" + id
	return nil
}
func (d *fakeDocker) ContainerStop(_ context.Context, id string, _ *int) error {
	d.action = "stop:" + id
	return nil
}
func (d *fakeDocker) ContainerRestart(_ context.Context, id string, _ *int) error {
	d.action = "restart:" + id
	return nil
}

func TestContainerActionsUseFullIDAndMarkExpectedStops(t *testing.T) {
	id := strings.Repeat("b", 64)
	d := &fakeDocker{info: types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{ID: id, Name: "/web", State: &types.ContainerState{Running: true}},
		Config:            &docker.Config{Image: "test-web"},
	}}
	var marked string
	e := ContainerExecutor{Containers: container.New(d, cache.New()), MarkExpectedStop: func(s string) { marked = s }}
	if full, name, err := e.Resolve(t.Context(), id[:12]); err != nil || full != id || name != "web" {
		t.Fatal(full, name, err)
	}
	task := model.Task{Spec: model.Spec{ContainerID: id}}
	for _, a := range []string{"start", "stop", "restart", "check"} {
		d.action, marked = "", ""
		task.Action = a
		if err := e.Execute(t.Context(), task); err != nil {
			t.Fatal(err)
		}
		if (a == "stop" || a == "restart") != (marked == id) {
			t.Errorf("%s marked %q", a, marked)
		}
		if a == "check" && d.action != "" || a != "check" && d.action != a+":"+id {
			t.Fatal(d.action)
		}
	}
	d.info.State.Health = &types.Health{Status: "unhealthy"}
	if err := e.Execute(t.Context(), task); err == nil {
		t.Fatal("expected unhealthy result")
	}
	task.Action = "restart"
	d.info.Name = "/rabbit-panel"
	if err := e.Execute(t.Context(), task); err == nil {
		t.Fatal("must not restart panel")
	}
	d.info.Name = "/web"
	d.info.ID = strings.Repeat("c", 64)
	if err := e.Execute(t.Context(), task); err == nil || d.action != "" {
		t.Fatal("must not touch replacement")
	}
}
