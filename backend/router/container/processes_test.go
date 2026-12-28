package container

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/errdefs"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	dockerrepo "rabbit-panel/repository/docker"
)

type processesDocker struct {
	dockerrepo.Repository

	body      container.ContainerTopOKBody
	err       error
	topID     string
	topArgs   []string
	topCalled bool
}

func (d *processesDocker) ContainerTop(_ context.Context, containerID string, arguments []string) (container.ContainerTopOKBody, error) {
	d.topCalled = true
	d.topID = containerID
	d.topArgs = arguments
	if d.err != nil {
		return container.ContainerTopOKBody{}, d.err
	}
	return d.body, nil
}

func newProcessesEngine(repo *processesDocker) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterRead(engine.Group("/api"), &config.App{DockerRepo: repo})
	return engine
}

func TestContainerProcessesRejectsMissingID(t *testing.T) {
	repo := &processesDocker{}
	engine := newProcessesEngine(repo)
	for _, target := range []string{"/api/containers/processes", "/api/containers/processes?id=", "/api/containers/processes?id=%20"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("target %q returned %d body=%s", target, rec.Code, rec.Body.String())
		}
	}
	if repo.topCalled {
		t.Fatal("invalid requests reached Docker")
	}
}

func TestContainerProcessesReturnsRowsAndIgnoresUserArgs(t *testing.T) {
	repo := &processesDocker{body: container.ContainerTopOKBody{
		Titles:    []string{"UID", "PID", "CMD"},
		Processes: [][]string{{"root", "1", "nginx"}},
	}}
	rec := httptest.NewRecorder()
	newProcessesEngine(repo).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/processes?id=c1&ps=aux", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !repo.topCalled || repo.topID != "c1" || repo.topArgs != nil {
		t.Fatalf("unexpected Docker call: called=%v id=%q args=%#v", repo.topCalled, repo.topID, repo.topArgs)
	}
	var got struct {
		Titles    []string   `json:"titles"`
		Processes [][]string `json:"processes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Titles, "|") != "UID|PID|CMD" || len(got.Processes) != 1 || strings.Join(got.Processes[0], "|") != "root|1|nginx" {
		t.Fatalf("unexpected response: %s", rec.Body.String())
	}
}

func TestContainerProcessesNormalizesNilSlices(t *testing.T) {
	repo := &processesDocker{}
	rec := httptest.NewRecorder()
	newProcessesEngine(repo).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/processes?id=c1", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"titles":[],"processes":[]}` {
		t.Fatalf("nil slices not normalized: %d %s", rec.Code, rec.Body.String())
	}
}

func TestContainerProcessesMapsErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantBody   string
	}{
		{"not found", errdefs.NotFound(errors.New("No such container: missing")), http.StatusNotFound, "No such container"},
		{"conflict not running", errdefs.Conflict(errors.New("Container c1 is not running")), http.StatusConflict, "not running"},
		{"message not running", errors.New("Container c1 is not running"), http.StatusConflict, "not running"},
		{"other error", errors.New("daemon unavailable"), http.StatusInternalServerError, "daemon unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newProcessesEngine(&processesDocker{err: tc.err}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/processes?id=c1", nil))
			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
