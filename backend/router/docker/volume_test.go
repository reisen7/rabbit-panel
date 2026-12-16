package docker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	dockerrepo "rabbit-panel/repository/docker"
	dockerservice "rabbit-panel/service/docker"
)

// Exercise the real Docker client against an isolated HTTP daemon, never the host socket.
func volumeRoutes(t *testing.T, version string, daemon http.HandlerFunc) *gin.Engine {
	t.Helper()
	server := httptest.NewServer(daemon)
	t.Cleanup(server.Close)
	cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithVersion(version))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	engine := gin.New()
	RegisterResources(engine.Group("/api"), &config.App{VolumeService: dockerservice.NewVolumeService(dockerrepo.New(cli))})
	return engine
}

func requestPrune(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/volumes/prune", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestPruneScopeAndDockerReport(t *testing.T) {
	for _, tc := range []struct {
		name         string
		body         string
		includeNamed bool
	}{
		{"default is anonymous", `{}`, false},
		{"anonymous only", `{"includeNamed":false}`, false},
		{"explicitly include named", `{"includeNamed":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			engine := volumeRoutes(t, "1.44", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/v1.44/volumes/prune" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				args, err := filters.FromJSON(r.URL.Query().Get("filters"))
				key, value := "label", "com.docker.volume.anonymous"
				if tc.includeNamed {
					key, value = "all", "true"
				}
				if err != nil || args.Len() != 1 || !args.ExactMatch(key, value) || len(args.Get(key)) != 1 {
					t.Errorf("wrong filters: %v (%v)", r.URL.Query(), err)
				}
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"VolumesDeleted":["example"],"SpaceReclaimed":49152}`))
			})
			rec := requestPrune(engine, tc.body)
			if rec.Code != 200 || calls.Load() != 1 || rec.Body.String() != `{"volumesDeleted":["example"],"spaceReclaimed":49152}` {
				t.Fatalf("docker calls=%d status=%d result=%s", calls.Load(), rec.Code, rec.Body)
			}
		})
	}
}

func TestPruneInvalidRequestOrLegacyAPINeverCallsDockerPrune(t *testing.T) {
	engine := volumeRoutes(t, "1.41", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Docker request %s", r.URL.Path)
	})
	for _, body := range []string{"", "null", "{", `{"includeNamed":"true"}`, `{"includeNamed":true}{}`, `{"typo":true}`} {
		if rec := requestPrune(engine, body); rec.Code != http.StatusBadRequest {
			t.Errorf("invalid request %q returned %d", body, rec.Code)
		}
	}
	for _, body := range []string{`{}`, `{"includeNamed":true}`} {
		rec := requestPrune(engine, body)
		if rec.Code < 400 || !strings.Contains(rec.Body.String(), "1.42") {
			t.Errorf("legacy API: status %d, body %s", rec.Code, rec.Body)
		}
	}
}

func TestPruneEmptyAndFailedDockerReports(t *testing.T) {
	engine := volumeRoutes(t, "1.44", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"VolumesDeleted":null,"SpaceReclaimed":0}`))
	})
	if rec := requestPrune(engine, "{}"); rec.Code != 200 || rec.Body.String() != `{"volumesDeleted":[],"spaceReclaimed":0}` {
		t.Fatalf("empty report not normalized: %s", rec.Body)
	}
	engine = volumeRoutes(t, "1.44", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(500)
		w.Write([]byte(`{"message":"prune failed"}`))
	})
	if rec := requestPrune(engine, "{}"); rec.Code != 500 || !strings.Contains(rec.Body.String(), "prune failed") {
		t.Fatalf("lost Docker error: %d %s", rec.Code, rec.Body)
	}
}

func TestVolumePreviewRespectsStoppedContainersAndLocalDriverOptions(t *testing.T) {
	engine := volumeRoutes(t, "1.44", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.44/volumes":
			w.Write([]byte(`{"Volumes":[
				{"Name":"anon","Driver":"local","Labels":{"com.docker.volume.anonymous":""}},
				{"Name":"data","Driver":"local"},
				{"Name":"busy","Driver":"local","Labels":{"com.docker.volume.anonymous":""}},
				{"Name":"nfs","Driver":"local","Options":{"type":"nfs"}},
				{"Name":"remote","Driver":"plugin"}
			]}`))
		case "/v1.44/containers/json":
			if r.URL.Query().Get("all") != "1" {
				t.Error("stopped containers missing")
			}
			w.Write([]byte(`[{"Id":"test","State":"exited","Mounts":[{"Type":"volume","Name":"busy"}]}]`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/volumes", nil))
	var rows []struct{ Name, PruneKind string }
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || rec.Code != 200 || len(rows) != 5 {
		t.Fatalf("list failed: %v %s", err, rec.Body)
	}
	for _, row := range rows {
		want := map[string]string{"anon": "anonymous", "data": "named"}[row.Name]
		if row.PruneKind != want {
			t.Errorf("%s: got %q, want %q", row.Name, row.PruneKind, want)
		}
	}
}
