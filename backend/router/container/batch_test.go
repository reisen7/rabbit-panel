package container

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	containerservice "rabbit-panel/service/container"
)

const (
	batchPanelFullID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	batchNonPanelFullID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	batchOtherFullID    = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

type batchActionDocker struct {
	dockerrepo.Repository
	inspect      types.ContainerJSON
	inspectErr   error
	inspectCalls []string
	calls        []string
}

func (d *batchActionDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	d.inspectCalls = append(d.inspectCalls, id)
	if d.inspectErr != nil {
		return types.ContainerJSON{}, d.inspectErr
	}
	return d.inspect, nil
}

func (d *batchActionDocker) record(name, id string) error {
	d.calls = append(d.calls, name+":"+id)
	return nil
}

func (d *batchActionDocker) ContainerStart(_ context.Context, id string, _ container.StartOptions) error {
	return d.record("start", id)
}

func (d *batchActionDocker) ContainerStop(_ context.Context, id string, _ *int) error {
	return d.record("stop", id)
}

func (d *batchActionDocker) ContainerRestart(_ context.Context, id string, _ *int) error {
	return d.record("restart", id)
}

func (d *batchActionDocker) ContainerRemove(_ context.Context, id string, _ container.RemoveOptions) error {
	return d.record("remove", id)
}

func batchActionFixture(id, name, image string) types.ContainerJSON {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{ID: id, Name: name},
		Config:            &container.Config{Image: image},
	}
}

func newBatchActionEngine(docker *batchActionDocker, markCalls *[]string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := handlers{
		app: &config.App{
			ContainerService: containerservice.New(docker, cacherepo.New()),
		},
		markExpectedStopFn: func(ref string) {
			if markCalls != nil {
				*markCalls = append(*markCalls, ref)
			}
		},
	}
	engine := gin.New()
	engine.POST("/api/containers/action", r.handleContainerAction)
	return engine
}

func postBatchAction(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/containers/action", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestBatchActionProtectsPanelContainer(t *testing.T) {
	fixtures := []struct {
		name    string
		inspect types.ContainerJSON
	}{
		{"panel name", batchActionFixture(batchPanelFullID, "/rabbit-panel", "nginx:latest")},
		{"panel image", batchActionFixture(batchPanelFullID, "/web", "reisen7/rabbit-panel:latest")},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			for _, action := range []string{"stop", "restart", "remove"} {
				for _, ref := range []string{batchPanelFullID, batchPanelFullID[:12]} {
					docker := &batchActionDocker{inspect: fixture.inspect}
					var markCalls []string
					engine := newBatchActionEngine(docker, &markCalls)

					body := `{"container_id":"` + ref + `","action":"` + action + `","source":"batch"}`
					rec := postBatchAction(engine, body)
					if rec.Code != http.StatusConflict {
						t.Fatalf("action=%s ref=%s code=%d, want 409; body=%s", action, ref, rec.Code, rec.Body.String())
					}
					var payload struct {
						Code  string `json:"code"`
						Error string `json:"error"`
					}
					if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
						t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
					}
					if payload.Code != "panel_container_protected" {
						t.Fatalf("action=%s ref=%s code=%q, want panel_container_protected", action, ref, payload.Code)
					}
					if payload.Error == "" {
						t.Fatalf("action=%s ref=%s response missing error message", action, ref)
					}
					if len(docker.calls) != 0 {
						t.Fatalf("action=%s ref=%s docker calls=%v, want none", action, ref, docker.calls)
					}
					if len(markCalls) != 0 {
						t.Fatalf("action=%s ref=%s MarkExpectedStop calls=%v, want none", action, ref, markCalls)
					}
				}
			}
		})
	}
}

func TestBatchActionExecutesWithVerifiedFullID(t *testing.T) {
	for _, action := range []string{"start", "stop", "restart", "remove"} {
		t.Run(action, func(t *testing.T) {
			docker := &batchActionDocker{inspect: batchActionFixture(batchNonPanelFullID, "/web", "nginx:latest")}
			var markCalls []string
			engine := newBatchActionEngine(docker, &markCalls)
			ref := batchNonPanelFullID[:12]

			body := `{"container_id":"` + ref + `","action":"` + action + `","source":"batch"}`
			rec := postBatchAction(engine, body)
			if rec.Code != http.StatusOK {
				t.Fatalf("code=%d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if action == "start" {
				// start is unguarded: the request reference reaches Docker unchanged without an inspect.
				if len(docker.calls) != 1 || docker.calls[0] != "start:"+ref {
					t.Fatalf("docker calls=%v, want [start:%s]", docker.calls, ref)
				}
				if len(docker.inspectCalls) != 0 {
					t.Fatalf("start inspect calls=%v, want none", docker.inspectCalls)
				}
				if len(markCalls) != 0 {
					t.Fatalf("start MarkExpectedStop calls=%v, want none", markCalls)
				}
				return
			}
			wantCall := action + ":" + batchNonPanelFullID
			if len(docker.calls) != 1 || docker.calls[0] != wantCall {
				t.Fatalf("docker calls=%v, want [%s]", docker.calls, wantCall)
			}
			if len(docker.inspectCalls) != 1 || docker.inspectCalls[0] != ref {
				t.Fatalf("inspect calls=%v, want [%s]", docker.inspectCalls, ref)
			}
			if len(markCalls) != 1 || markCalls[0] != batchNonPanelFullID {
				t.Fatalf("MarkExpectedStop calls=%v, want [%s]", markCalls, batchNonPanelFullID)
			}
		})
	}
}

func TestBatchActionSkipsMutationOnIdentityMismatchOrInspectFailure(t *testing.T) {
	t.Run("identity mismatch", func(t *testing.T) {
		docker := &batchActionDocker{inspect: batchActionFixture(batchOtherFullID, "/web", "nginx:latest")}
		var markCalls []string
		engine := newBatchActionEngine(docker, &markCalls)

		body := `{"container_id":"` + batchNonPanelFullID[:12] + `","action":"stop","source":"batch"}`
		rec := postBatchAction(engine, body)
		if rec.Code != http.StatusConflict {
			t.Fatalf("code=%d, want 409; body=%s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Code != "container_identity_mismatch" {
			t.Fatalf("code=%q, want container_identity_mismatch", payload.Code)
		}
		if len(docker.calls) != 0 {
			t.Fatalf("docker calls=%v, want none", docker.calls)
		}
		if len(markCalls) != 0 {
			t.Fatalf("MarkExpectedStop calls=%v, want none", markCalls)
		}
	})

	t.Run("inspect failure", func(t *testing.T) {
		docker := &batchActionDocker{inspectErr: errors.New("inspect boom")}
		var markCalls []string
		engine := newBatchActionEngine(docker, &markCalls)

		for _, action := range []string{"stop", "restart", "remove"} {
			body := `{"container_id":"` + batchNonPanelFullID + `","action":"` + action + `","source":"batch"}`
			rec := postBatchAction(engine, body)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("action=%s code=%d, want 500; body=%s", action, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "inspect boom") {
				t.Fatalf("action=%s lost inspect error: %s", action, rec.Body.String())
			}
		}
		if len(docker.calls) != 0 {
			t.Fatalf("docker calls=%v, want none", docker.calls)
		}
		if len(markCalls) != 0 {
			t.Fatalf("MarkExpectedStop calls=%v, want none", markCalls)
		}
	})
}

func TestBatchActionStartSkipsInspectAndSucceeds(t *testing.T) {
	docker := &batchActionDocker{inspectErr: errors.New("must not inspect")}
	var markCalls []string
	engine := newBatchActionEngine(docker, &markCalls)
	ref := batchNonPanelFullID[:12]

	body := `{"container_id":"` + ref + `","action":"start","source":"batch"}`
	rec := postBatchAction(engine, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(docker.inspectCalls) != 0 {
		t.Fatalf("start inspect calls=%v, want none", docker.inspectCalls)
	}
	if len(docker.calls) != 1 || docker.calls[0] != "start:"+ref {
		t.Fatalf("docker calls=%v, want [start:%s]", docker.calls, ref)
	}
	if len(markCalls) != 0 {
		t.Fatalf("start MarkExpectedStop calls=%v, want none", markCalls)
	}
}

func TestContainerActionWithoutSourceKeepsLegacyBehaviour(t *testing.T) {
	docker := &batchActionDocker{inspect: batchActionFixture(batchPanelFullID, "/rabbit-panel", "reisen7/rabbit-panel:latest")}
	var markCalls []string
	engine := newBatchActionEngine(docker, &markCalls)
	ref := batchPanelFullID[:12]

	for _, action := range []string{"stop", "restart", "remove"} {
		body := `{"container_id":"` + ref + `","action":"` + action + `"}`
		rec := postBatchAction(engine, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("action=%s code=%d, want 200; body=%s", action, rec.Code, rec.Body.String())
		}
	}
	if len(docker.inspectCalls) != 0 {
		t.Fatalf("legacy action inspect calls=%v, want none", docker.inspectCalls)
	}
	wantCalls := []string{"stop:" + ref, "restart:" + ref, "remove:" + ref}
	if len(docker.calls) != len(wantCalls) {
		t.Fatalf("docker calls=%v, want %v", docker.calls, wantCalls)
	}
	for i := range wantCalls {
		if docker.calls[i] != wantCalls[i] {
			t.Fatalf("docker calls=%v, want %v", docker.calls, wantCalls)
		}
	}
	if len(markCalls) != 3 {
		t.Fatalf("MarkExpectedStop calls=%v, want 3 calls with raw ref", markCalls)
	}
	for i, got := range markCalls {
		if got != ref {
			t.Fatalf("MarkExpectedStop[%d]=%q, want raw ref %q", i, got, ref)
		}
	}

	docker = &batchActionDocker{}
	markCalls = nil
	engine = newBatchActionEngine(docker, &markCalls)
	rec := postBatchAction(engine, `{"container_id":"`+ref+`","action":"start"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy start code=%d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(docker.calls) != 1 || docker.calls[0] != "start:"+ref {
		t.Fatalf("legacy start docker calls=%v, want [start:%s]", docker.calls, ref)
	}
	if len(docker.inspectCalls) != 0 {
		t.Fatalf("legacy start inspect calls=%v, want none", docker.inspectCalls)
	}
}
