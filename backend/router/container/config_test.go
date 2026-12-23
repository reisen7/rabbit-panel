package container

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/exec"
	model "rabbit-panel/model/container"
	dockerrepo "rabbit-panel/repository/docker"
)

func TestLegacyRecreate_EmptyFormValuesPreserveExistingConfig(t *testing.T) {
	var changes model.ContainerChanges
	err := json.Unmarshal([]byte(`{
        "name":"","image":"","network":"","restart":"","memory":0,"cpus":0,
        "ports":[],"volumes":[],"env":[],"privileged":false
    }`), &changes)
	if err != nil {
		t.Fatal(err)
	}

	legacy := legacyRecreateChanges(changes)
	if legacy.Name != nil || legacy.Image != nil || legacy.Network != nil || legacy.Restart != nil {
		t.Fatal("empty legacy text fields should preserve existing values")
	}
	if legacy.Memory != nil || legacy.CPUs != nil || legacy.Ports != nil || legacy.Volumes != nil || legacy.Env != nil {
		t.Fatal("legacy defaults should not clear limits or mappings")
	}
	if legacy.Privileged == nil || *legacy.Privileged {
		t.Fatal("explicit false was lost")
	}
	if changes.Memory == nil || changes.Ports == nil {
		t.Fatal("normalization changed the original patch")
	}
}

type inspectHealthDocker struct {
	dockerrepo.Repository
	config       *container.HealthConfig
	oomKilled    bool
	restartCount int
}

func (d inspectHealthDocker) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID:           "original",
			State:        &types.ContainerState{OOMKilled: d.oomKilled},
			HostConfig:   &container.HostConfig{},
			RestartCount: d.restartCount,
		},
		Config: &container.Config{Healthcheck: d.config},
	}, nil
}

func TestInspectReturnsEffectiveHealthcheckFlag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		config *container.HealthConfig
		want   bool
	}{
		{"active", &container.HealthConfig{Test: []string{"CMD", "check"}}, true},
		{"disabled", &container.HealthConfig{Test: []string{"NONE"}}, false},
		{"empty", &container.HealthConfig{}, false},
		{"missing", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			r := handlers{app: &config.App{TerminalService: exec.NewTerminalService(inspectHealthDocker{config: tc.config})}}
			engine.GET("/inspect", r.handleContainerInspect)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inspect?id=original", nil))
			var data struct {
				HasHealthcheck *bool `json:"has_healthcheck"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &data); rec.Code != http.StatusOK || err != nil ||
				data.HasHealthcheck == nil || *data.HasHealthcheck != tc.want {
				t.Fatalf("status=%d body=%s error=%v", rec.Code, rec.Body, err)
			}
		})
	}
}

func TestInspectReturnsRuntimeStateFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name         string
		oomKilled    bool
		restartCount int
	}{
		{"false-and-zero", false, 0},
		{"true-and-nonzero", true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			r := handlers{app: &config.App{TerminalService: exec.NewTerminalService(inspectHealthDocker{
				oomKilled:    tc.oomKilled,
				restartCount: tc.restartCount,
			})}}
			engine.GET("/inspect", r.handleContainerInspect)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inspect?id=original", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatal(err)
			}
			if _, ok := raw["oomKilled"]; !ok {
				t.Fatalf("missing oomKilled in %s", rec.Body.String())
			}
			if _, ok := raw["restartCount"]; !ok {
				t.Fatalf("missing restartCount in %s", rec.Body.String())
			}
			var data struct {
				OOMKilled    bool `json:"oomKilled"`
				RestartCount int  `json:"restartCount"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			if data.OOMKilled != tc.oomKilled || data.RestartCount != tc.restartCount {
				t.Fatalf("got oomKilled=%v restartCount=%d, want %v/%d", data.OOMKilled, data.RestartCount, tc.oomKilled, tc.restartCount)
			}
		})
	}
}

func TestSaveConfigReturnsBadRequestForInvalidRecreationDurations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	r := handlers{}
	engine.POST("/config", r.handleContainerConfig)
	for _, tc := range []struct{ field, value string }{{"stability_seconds", "-1"}, {"health_timeout_seconds", "121"}} {
		rec := httptest.NewRecorder()
		body := `{"container_id":"original","revision":"rev","changes":{},"` + tc.field + `":` + tc.value + `}`
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.field) {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	}
}
