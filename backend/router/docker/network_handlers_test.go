package docker

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/client"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
	dockerservice "rabbit-panel/service/docker"
)

func networkHandlerRoutes(t *testing.T, daemon http.HandlerFunc) *gin.Engine {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("Api-Version", "1.44")
			return
		}
		daemon(w, r)
	}))
	t.Cleanup(server.Close)
	cli, err := client.NewClientWithOpts(client.WithHost(server.URL), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	repo := dockerrepo.New(cli)
	app := &config.App{NetworkService: dockerservice.NewNetworkService(repo), DockerRepo: repo}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterResources(engine.Group("/api"), app)
	return engine
}

func requestNetworkEndpoint(engine *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestNetworkListHandlerReportsUsageAndDockerErrors(t *testing.T) {
	engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.44/networks":
			w.Write([]byte(`[
				{"Id":"aaaaaaaaaaaa1111bbbb","Name":"app-net","Driver":"bridge","Scope":"local","Internal":false,"Attachable":true,"Created":"2024-01-02T03:04:05Z","IPAM":{"Config":[{"Subnet":"172.18.0.0/16","Gateway":"172.18.0.1"}]}},
				{"Id":"cccccccccccc2222dddd","Name":"empty-net","Driver":"overlay","Scope":"swarm","Internal":true,"Attachable":false,"Created":"2024-02-03T04:05:06Z","IPAM":{"Config":[{"Subnet":"10.0.0.0/24","Gateway":"10.0.0.1"}]}}
			]`))
		case "/v1.44/containers/json":
			if r.URL.Query().Get("all") != "1" {
				t.Errorf("container list must include stopped containers: %s", r.URL.RawQuery)
			}
			w.Write([]byte(`[
				{"Id":"bbbbbbbbbbbb2222cccc","NetworkSettings":{"Networks":{"app-net":{}}}},
				{"Id":"aaaaaaaaaaaa1111eeee","NetworkSettings":{"Networks":{"app-net":{}}}},
				{"Id":"ffffffffffff3333aaaa","NetworkSettings":{"Networks":{"other-net":{}}}}
			]`))
		default:
			t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
		}
	})

	rec := requestNetworkEndpoint(engine, http.MethodGet, "/api/networks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
	}
	var rows []model.NetworkInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("decode networks failed: %v body=%s", err, rec.Body)
	}
	byName := map[string]model.NetworkInfo{}
	for _, row := range rows {
		byName[row.Name] = row
	}
	app := byName["app-net"]
	if app.ID != "aaaaaaaaaaaa" || app.Driver != "bridge" || app.Subnet != "172.18.0.0/16" || app.Gateway != "172.18.0.1" {
		t.Fatalf("unexpected app-net info: %+v", app)
	}
	if app.Created != "2024-01-02 03:04:05" || !app.Attachable || app.Internal {
		t.Fatalf("unexpected app-net metadata: %+v", app)
	}
	if app.ContainerCount != 2 || !app.InUse || strings.Join(app.Containers, ",") != "aaaaaaaaaaaa,bbbbbbbbbbbb" {
		t.Fatalf("unexpected app-net container usage: %+v", app)
	}
	empty := byName["empty-net"]
	if empty.ContainerCount != 0 || empty.InUse || len(empty.Containers) != 0 || !empty.Internal {
		t.Fatalf("unexpected empty-net info: %+v", empty)
	}

	t.Run("container lookup failure is ignored", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1.44/networks":
				w.Write([]byte(`[{"Id":"aaaaaaaaaaaa1111bbbb","Name":"solo","Driver":"bridge","Scope":"local","Created":"2024-01-02T03:04:05Z"}]`))
			case "/v1.44/containers/json":
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`{"message":"containers unavailable"}`))
			default:
				t.Errorf("unexpected Docker request %s", r.URL.Path)
			}
		})
		rec := requestNetworkEndpoint(engine, http.MethodGet, "/api/networks", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"solo"`) {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
		var rows []model.NetworkInfo
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].ContainerCount != 0 {
			t.Fatalf("rows = %+v; err = %v", rows, err)
		}
	})

	t.Run("network list error is propagated", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"list failed"}`))
		})
		rec := requestNetworkEndpoint(engine, http.MethodGet, "/api/networks", "")
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "list failed") {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
	})
}

func TestNetworkCreateHandlerValidatesPayloadAndForwardsOptions(t *testing.T) {
	calls := 0
	engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Errorf("invalid request reached Docker: %s %s", r.Method, r.URL.Path)
	})
	for _, body := range []string{"", "{", "[]", `{}`, `{"name":""}`, `{"name":"x","internal":"yes"}`} {
		rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/create", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d; want 400", body, rec.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid create requests hit Docker %d times", calls)
	}

	for _, tc := range []struct {
		name         string
		body         string
		wantName     string
		wantDriver   string
		wantInternal bool
		wantSubnet   string
		wantGateway  string
	}{
		{
			name:       "defaults driver to bridge",
			body:       `{"name":"plain"}`,
			wantName:   "plain",
			wantDriver: "bridge",
		},
		{
			name:         "forwards ipam and internal flag",
			body:         `{"name":"vlan","driver":"macvlan","subnet":"192.168.50.0/24","gateway":"192.168.50.1","internal":true}`,
			wantName:     "vlan",
			wantDriver:   "macvlan",
			wantInternal: true,
			wantSubnet:   "192.168.50.0/24",
			wantGateway:  "192.168.50.1",
		},
		{
			name:       "ignores gateway without subnet",
			body:       `{"name":"gateway-only","gateway":"172.20.0.1"}`,
			wantName:   "gateway-only",
			wantDriver: "bridge",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1.44/networks/create" {
					t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
				}
				var payload struct {
					Name     string
					Driver   string
					Internal bool
					IPAM     *struct {
						Config []struct {
							Subnet  string
							Gateway string
						}
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode create body: %v", err)
				}
				if payload.Name != tc.wantName || payload.Driver != tc.wantDriver || payload.Internal != tc.wantInternal {
					t.Errorf("unexpected create payload: %+v", payload)
				}
				if tc.wantSubnet == "" {
					if payload.IPAM != nil {
						t.Errorf("IPAM should be absent when subnet is empty: %+v", payload.IPAM)
					}
				} else if payload.IPAM == nil || len(payload.IPAM.Config) != 1 ||
					payload.IPAM.Config[0].Subnet != tc.wantSubnet || payload.IPAM.Config[0].Gateway != tc.wantGateway {
					t.Errorf("unexpected IPAM payload: %+v", payload.IPAM)
				}
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"Id":"created-network-id"}`))
			})
			rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/create", tc.body)
			if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"success"}` {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
		})
	}

	t.Run("docker error is propagated", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"network already exists"}`))
		})
		rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/create", `{"name":"dup"}`)
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "network already exists") {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
	})
}

func TestNetworkRemoveHandlerValidatesAndPropagatesDockerErrors(t *testing.T) {
	calls := 0
	engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Errorf("invalid request reached Docker: %s %s", r.Method, r.URL.Path)
	})
	for _, body := range []string{"", "{", "[]", `{"id":123}`} {
		rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/remove", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d; want 400", body, rec.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid remove requests hit Docker %d times", calls)
	}

	t.Run("removes requested network", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.URL.Path != "/v1.44/networks/net-123" {
				t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(http.StatusNoContent)
		})
		rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/remove", `{"id":"net-123"}`)
		if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"success"}` {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
	})

	t.Run("docker error is propagated", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"network has active endpoints"}`))
		})
		rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/remove", `{"id":"net-123"}`)
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "network has active endpoints") {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
	})
}

func TestNetworkInspectHandlerReturnsDetailAndPropagatesDockerErrors(t *testing.T) {
	t.Run("returns connected containers and ipam", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/v1.44/networks/net-123" {
				t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
			}
			if r.URL.Query().Get("verbose") != "true" {
				t.Errorf("inspect must request verbose=true: %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{
				"Id":"full-network-id-1234567890",
				"Name":"app-net",
				"Driver":"bridge",
				"Scope":"local",
				"Internal":false,
				"Attachable":true,
				"Created":"2024-01-02T03:04:05Z",
				"IPAM":{"Driver":"default","Config":[{"Subnet":"172.18.0.0/16","Gateway":"172.18.0.1"}]},
				"Options":{"com.docker.network.bridge.name":"br-app"},
				"Labels":{"env":"prod"},
				"Containers":{
					"dddddddddddd4444eeee":{"Name":"/web","IPv4Address":"172.18.0.5/16","MacAddress":"02:42:ac:12:00:05"},
					"aaaaaaaaaaaa1111ffff":{"Name":"/api","IPv4Address":"172.18.0.4/16","MacAddress":"02:42:ac:12:00:04"}
				}
			}`))
		})
		rec := requestNetworkEndpoint(engine, http.MethodGet, "/api/networks/inspect?id=net-123", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
		var detail model.NetworkDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		if detail.ID != "full-network-id-1234567890" || detail.Name != "app-net" || detail.Subnet != "172.18.0.0/16" || detail.Gateway != "172.18.0.1" {
			t.Fatalf("unexpected detail: %+v", detail)
		}
		if detail.ContainerCount != 2 || !detail.InUse || strings.Join(detail.Containers, ",") != "aaaaaaaaaaaa,dddddddddddd" {
			t.Fatalf("unexpected container summary: %+v", detail)
		}
		if len(detail.ConnectedContainers) != 2 || detail.ConnectedContainers[0].Name != "api" || detail.ConnectedContainers[1].Name != "web" {
			t.Fatalf("connected containers not sorted by name: %+v", detail.ConnectedContainers)
		}
		if detail.Options["com.docker.network.bridge.name"] != "br-app" || detail.Labels["env"] != "prod" {
			t.Fatalf("options/labels lost: options=%v labels=%v", detail.Options, detail.Labels)
		}
	})

	t.Run("docker error is propagated", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"network net-404 not found"}`))
		})
		rec := requestNetworkEndpoint(engine, http.MethodGet, "/api/networks/inspect?id=net-404", "")
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "not found") {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
	})
}

func TestNetworkConnectAndDisconnectHandlersValidateAndForwardRequests(t *testing.T) {
	calls := 0
	engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		t.Errorf("invalid request reached Docker: %s %s", r.Method, r.URL.Path)
	})
	for _, target := range []string{"/api/networks/connect", "/api/networks/disconnect"} {
		for _, body := range []string{"", "{", "[]", `{"network_id":123}`} {
			rec := requestNetworkEndpoint(engine, http.MethodPost, target, body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s body %q: status = %d; want 400", target, body, rec.Code)
			}
		}
	}
	if calls != 0 {
		t.Fatalf("invalid connect/disconnect requests hit Docker %d times", calls)
	}

	t.Run("connect forwards ids", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1.44/networks/net-1/connect" {
				t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
			}
			var payload struct{ Container string }
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Container != "container-1" {
				t.Errorf("unexpected connect payload: %+v (%v)", payload, err)
			}
			w.WriteHeader(http.StatusOK)
		})
		rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/connect", `{"network_id":"net-1","container_id":"container-1"}`)
		if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"success"}` {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
	})

	t.Run("disconnect forwards force flag", func(t *testing.T) {
		engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1.44/networks/net-1/disconnect" {
				t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
			}
			var payload struct {
				Container string
				Force     bool
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Container != "container-1" || !payload.Force {
				t.Errorf("unexpected disconnect payload: %+v (%v)", payload, err)
			}
			w.WriteHeader(http.StatusOK)
		})
		rec := requestNetworkEndpoint(engine, http.MethodPost, "/api/networks/disconnect", `{"network_id":"net-1","container_id":"container-1","force":true}`)
		if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"success"}` {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
		}
	})

	for _, tc := range []struct {
		name   string
		target string
		body   string
	}{
		{name: "connect error", target: "/api/networks/connect", body: `{"network_id":"net-1","container_id":"container-1"}`},
		{name: "disconnect error", target: "/api/networks/disconnect", body: `{"network_id":"net-1","container_id":"container-1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := networkHandlerRoutes(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`{"message":"endpoint operation failed"}`))
			})
			rec := requestNetworkEndpoint(engine, http.MethodPost, tc.target, tc.body)
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "endpoint operation failed") {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
		})
	}
}
