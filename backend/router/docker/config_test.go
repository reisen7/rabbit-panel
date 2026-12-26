package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
	daemon "rabbit-panel/service/docker"
)

type dockerInfoRepo struct {
	dockerrepo.Repository
	info       types.Info
	version    types.Version
	infoErr    error
	versionErr error
}

func (r *dockerInfoRepo) Info(context.Context) (types.Info, error) {
	return r.info, r.infoErr
}

func (r *dockerInfoRepo) ServerVersion(context.Context) (types.Version, error) {
	return r.version, r.versionErr
}

func requestDockerEndpoint(engine *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	var req *http.Request
	if reader != nil {
		req = httptest.NewRequest(method, target, reader)
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestDockerInfoHandlerMapsDaemonDetailsAndPropagatesErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &dockerInfoRepo{
		info: types.Info{
			OSType:             "linux",
			Architecture:       "x86_64",
			KernelVersion:      "6.8.0",
			OperatingSystem:    "Ubuntu 24.04",
			Containers:         5,
			ContainersRunning:  2,
			ContainersPaused:   1,
			ContainersStopped:  2,
			Images:             12,
			Driver:             "overlay2",
			MemoryLimit:        true,
			SwapLimit:          true,
			CPUCfsPeriod:       true,
			CPUCfsQuota:        true,
			IPv4Forwarding:     true,
			DockerRootDir:      "/var/lib/docker",
			IndexServerAddress: "https://index.docker.io/v1/",
		},
		version: types.Version{Version: "26.1.0", APIVersion: "1.45"},
	}
	engine := gin.New()
	r := handlers{app: &config.App{DockerRepo: repo}}
	engine.GET("/api/docker/info", r.handleDockerInfo)

	rec := requestDockerEndpoint(engine, http.MethodGet, "/api/docker/info", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
	}
	var got model.DockerInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := model.DockerInfo{
		ServerVersion:      "26.1.0",
		APIVersion:         "1.45",
		OS:                 "linux",
		Arch:               "x86_64",
		KernelVersion:      "6.8.0",
		OperatingSystem:    "Ubuntu 24.04",
		Containers:         5,
		ContainersRunning:  2,
		ContainersPaused:   1,
		ContainersStopped:  2,
		Images:             12,
		Driver:             "overlay2",
		MemoryLimit:        true,
		SwapLimit:          true,
		CPUCfsPeriod:       true,
		CPUCfsQuota:        true,
		IPv4Forwarding:     true,
		DockerRootDir:      "/var/lib/docker",
		IndexServerAddress: "https://index.docker.io/v1/",
	}
	if got != want {
		t.Fatalf("docker info = %+v; want %+v", got, want)
	}

	for _, tc := range []struct {
		name       string
		infoErr    error
		versionErr error
		wantError  string
	}{
		{name: "info failure", infoErr: errors.New("daemon unreachable"), wantError: "daemon unreachable"},
		{name: "version failure", versionErr: errors.New("version unavailable"), wantError: "version unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &dockerInfoRepo{infoErr: tc.infoErr, versionErr: tc.versionErr}
			engine := gin.New()
			r := handlers{app: &config.App{DockerRepo: repo}}
			engine.GET("/api/docker/info", r.handleDockerInfo)
			rec := requestDockerEndpoint(engine, http.MethodGet, "/api/docker/info", "")
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), tc.wantError) {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestDockerConfigUpdateHandlerRejectsInvalidPayloads(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	r := handlers{app: &config.App{}}
	engine.POST("/api/docker/config/update", r.handleDockerConfigUpdate)

	for _, body := range []string{
		"",
		"{",
		"[]",
		`{"iptables":"false"}`,
		`{"registryMirrors":"https://mirror.example.com"}`,
		`{"logOpts":["max-size=10m"]}`,
	} {
		rec := requestDockerEndpoint(engine, http.MethodPost, "/api/docker/config/update", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d; want 400", body, rec.Code)
		}
	}
}

func TestDockerConfigHandlersRoundTripAndRecoverFromCorruptFile(t *testing.T) {
	path := daemon.GetDockerConfigPath()
	if _, err := os.Stat(path); err == nil {
		t.Skip("daemon config already exists; skip to avoid mutating host configuration")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat daemon config: %v", err)
	}

	dir := filepath.Dir(path)
	var createdDirs []string
	for d := dir; d != "" && d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		}
		createdDirs = append(createdDirs, d)
	}
	t.Cleanup(func() {
		_ = os.Remove(path)
		for _, d := range createdDirs {
			_ = os.Remove(d)
		}
	})

	gin.SetMode(gin.TestMode)
	r := handlers{app: &config.App{}}
	engine := gin.New()
	engine.GET("/api/docker/config", r.handleDockerConfigGet)
	engine.POST("/api/docker/config/update", r.handleDockerConfigUpdate)

	rec := requestDockerEndpoint(engine, http.MethodGet, "/api/docker/config", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("default config status = %d; body = %s", rec.Code, rec.Body)
	}
	var defaultCfg model.DockerConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &defaultCfg); err != nil {
		t.Fatal(err)
	}
	if defaultCfg.Iptables == nil || !*defaultCfg.Iptables || defaultCfg.LogDriver != "json-file" {
		t.Fatalf("unexpected defaults: %+v", defaultCfg)
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	rec = requestDockerEndpoint(engine, http.MethodGet, "/api/docker/config", "")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "error") {
		t.Fatalf("corrupt config status = %d; body = %s", rec.Code, rec.Body)
	}

	updateBody := `{"registryMirrors":["https://mirror.example.com"],"insecureRegistries":["192.168.1.10:5000"],"ipv6":true,"iptables":false,"liveRestore":true,"logDriver":"json-file","logOpts":{"max-size":"10m"},"storageDriver":"overlay2","dataRoot":"/var/lib/docker","cgroupDriver":"systemd"}`
	rec = requestDockerEndpoint(engine, http.MethodPost, "/api/docker/config/update", updateBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d; body = %s", rec.Code, rec.Body)
	}
	var result map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["status"] != "success" || !strings.Contains(result["message"], "重启") {
		t.Fatalf("unexpected update response: %v", result)
	}

	rec = requestDockerEndpoint(engine, http.MethodGet, "/api/docker/config", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("saved config status = %d; body = %s", rec.Code, rec.Body)
	}
	var saved model.DockerConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Iptables == nil || *saved.Iptables {
		t.Fatalf("iptables = %v; want explicit false", saved.Iptables)
	}
	if saved.CgroupDriver != "systemd" || !saved.IPv6 || !saved.LiveRestore || saved.LogDriver != "json-file" {
		t.Fatalf("unexpected saved config: %+v", saved)
	}
	if len(saved.RegistryMirrors) != 1 || saved.RegistryMirrors[0] != "https://mirror.example.com" {
		t.Fatalf("registry mirrors = %v", saved.RegistryMirrors)
	}
	if saved.LogOpts["max-size"] != "10m" || saved.StorageDriver != "overlay2" || saved.DataRoot != "/var/lib/docker" {
		t.Fatalf("unexpected log/data settings: %+v", saved)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "native.cgroupdriver=systemd") {
		t.Fatalf("daemon.json missing cgroup driver: %s", raw)
	}
}

func TestDockerRestartHandlerContainerGuardAndCommandOutcome(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := handlers{app: &config.App{}}
	engine := gin.New()
	engine.POST("/api/docker/restart", r.handleDockerRestart)

	if runtime.GOOS == "windows" {
		t.Skip("handler invokes host Windows service manager")
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		rec := requestDockerEndpoint(engine, http.MethodPost, "/api/docker/restart", "")
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "容器内") {
			t.Fatalf("container status = %d; body = %s", rec.Code, rec.Body)
		}
		return
	}

	for _, tc := range []struct {
		name       string
		script     string
		wantStatus int
		wantBody   string
	}{
		{
			name:       "systemctl success",
			script:     "#!/bin/sh\nexit 0\n",
			wantStatus: http.StatusOK,
			wantBody:   `{"status":"success"}`,
		},
		{
			name:       "systemctl failure preserves command output",
			script:     "#!/bin/sh\necho 'permission denied'\nexit 1\n",
			wantStatus: http.StatusInternalServerError,
			wantBody:   "重启 Docker 失败: permission denied",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binDir := t.TempDir()
			sudoPath := filepath.Join(binDir, "sudo")
			if err := os.WriteFile(sudoPath, []byte(tc.script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			rec := requestDockerEndpoint(engine, http.MethodPost, "/api/docker/restart", "")
			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
		})
	}
}
