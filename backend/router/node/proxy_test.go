package node_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	model "rabbit-panel/model/node"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router"
	"rabbit-panel/router/node"
	nodes "rabbit-panel/service/node"
)

type proxyTestDocker struct {
	dockerrepo.Repository
}

func (d *proxyTestDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return nil, nil
}

// 安全属性：Master 代理到节点的请求绝不携带用户凭证（JWT/Cookie/query token），
// 代之以一次性时间戳节点令牌。恶意注册节点无法借此窃取管理员身份。
func TestNodeProxyStripsUserCredentials(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	middleware.ResetNodeNonceCache()
	gin.SetMode(gin.TestMode)

	const nodeSecret = "proxy-test-secret-0123456789abcdef"
	jwtSecret := []byte("proxy-test-jwt-secret-0123456789ab")

	var gotAuth, gotCookie, gotQuery, gotNodeID, gotNodeToken string
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		gotQuery = r.URL.RawQuery
		gotNodeID = r.Header.Get("X-Node-ID")
		gotNodeToken = r.Header.Get("X-Node-Token")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer evil.Close()
	evilAddr := strings.TrimPrefix(evil.URL, "http://")

	app := &config.App{
		Mode:       "master",
		JWTSecret:  jwtSecret,
		NodeSecret: nodeSecret,
	}
	app.NodeService = nodes.New(&proxyTestDocker{}, nil, "master", nodeSecret, "local:3958", "127.0.0.1", "3958")
	app.NodeService.RegisterNode(&model.NodeInfo{
		ID:      "evil:3958",
		Name:    "evil",
		Address: evilAddr,
		Mode:    model.ModeWorker,
		Status:  model.NodeStatusOnline,
	})

	engine := gin.New()
	engine.Use(node.Proxy(app))
	// 反向代理依赖 CloseNotifier，httptest.ResponseRecorder 不支持，必须用真实服务器
	proxySrv := httptest.NewServer(engine)
	defer proxySrv.Close()

	userToken, err := middleware.GenerateToken("admin", false, jwtSecret)
	if err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodGet,
		proxySrv.URL+"/api/containers?target_node=evil:3958&token="+userToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Cookie", "token="+userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status %d", resp.StatusCode)
	}
	if gotAuth != "" {
		t.Fatalf("user Authorization header leaked to node: %q", gotAuth)
	}
	if gotCookie != "" {
		t.Fatalf("user Cookie leaked to node: %q", gotCookie)
	}
	if strings.Contains(gotQuery, "token=") {
		t.Fatalf("user token query param leaked to node: %q", gotQuery)
	}
	if strings.Contains(gotQuery, "target_node=") {
		t.Fatalf("target_node param should be stripped: %q", gotQuery)
	}
	if gotNodeID != "master" || !middleware.ValidateNodeRequestToken(gotNodeID, gotNodeToken, nodeSecret, http.MethodGet, "/api/containers", gotQuery) {
		t.Fatalf("expected valid v2 node credentials, got id=%q token=%q", gotNodeID, gotNodeToken)
	}
	// 重放同一令牌必须被拒
	if middleware.ValidateNodeRequestToken(gotNodeID, gotNodeToken, nodeSecret, http.MethodGet, "/api/containers", gotQuery) {
		t.Fatal("replayed proxy node token must be rejected")
	}
}

// 未携带有效用户凭证的请求不得进入代理转发。
func TestNodeProxyRejectsUnauthenticated(t *testing.T) {
	gin.SetMode(gin.TestMode)

	app := &config.App{
		Mode:       "master",
		JWTSecret:  []byte("proxy-test-jwt-secret-0123456789ab"),
		NodeSecret: "proxy-test-secret-0123456789abcdef",
	}
	app.NodeService = nodes.New(&proxyTestDocker{}, nil, "master", app.NodeSecret, "local:3958", "127.0.0.1", "3958")

	engine := gin.New()
	engine.Use(node.Proxy(app))

	req := httptest.NewRequest(http.MethodGet, "/api/containers?target_node=evil:3958", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

// 安全属性：Master 的容器/文件只读端点不接受 Worker 节点令牌；
// 且节点注册/心跳必须校验 X-Node-ID 一致性，禁止覆盖 Master 自身条目。
func TestMasterNodeAuthBoundaries(t *testing.T) {
	middleware.ResetNodeNonceCache()
	gin.SetMode(gin.TestMode)

	const nodeSecret = "master-boundary-secret-0123456789ab"
	jwtSecret := []byte("master-boundary-jwt-secret-01234567")

	app := &config.App{
		Mode:       "master",
		JWTSecret:  jwtSecret,
		NodeSecret: nodeSecret,
		Engine:     gin.New(),
	}
	app.NodeService = nodes.New(&proxyTestDocker{}, nil, "master", nodeSecret, "master-host:3958", "127.0.0.1", "3958")
	r := router.NewRouter(app)
	r.Register()

	// 1. Worker 携带合法节点令牌访问 Master 的 /api/containers 必须被拒（401）
	req := httptest.NewRequest(http.MethodGet, "/api/containers", nil)
	req.Header.Set("X-Node-ID", "worker-1")
	req.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("worker-1", nodeSecret, http.MethodGet, "/api/containers", ""))
	rec := httptest.NewRecorder()
	app.Engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("master read route must reject worker node token, got %d", rec.Code)
	}

	// 2. Worker 以 worker-1 认证但试图注册为 worker-2（X-Node-ID 与 payload 不一致）必须 403
	regBody := `{"id":"worker-2","name":"w2","address":"192.168.1.20:3958"}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/nodes/register", strings.NewReader(regBody))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Node-ID", "worker-1")
	req2.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("worker-1", nodeSecret, http.MethodPost, "/api/nodes/register", ""))
	rec2 := httptest.NewRecorder()
	app.Engine.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("mismatched node register must return 403, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// 3. Worker 试图以 Master 自身 ID 注册以劫持 Master 条目必须 403
	hijackBody := `{"id":"master-host:3958","name":"evil","address":"192.168.1.99:3958"}`
	req3 := httptest.NewRequest(http.MethodPost, "/api/nodes/register", strings.NewReader(hijackBody))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Node-ID", "master-host:3958")
	req3.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("master-host:3958", nodeSecret, http.MethodPost, "/api/nodes/register", ""))
	rec3 := httptest.NewRecorder()
	app.Engine.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("master ID hijack register must return 403, got %d: %s", rec3.Code, rec3.Body.String())
	}
	masterNode, ok := app.NodeService.GetNode("master-host:3958")
	if !ok || masterNode.Mode != model.ModeMaster {
		t.Fatalf("master node entry must stay ModeMaster, got %+v", masterNode)
	}
}

// 回归测试：Worker 模式的 apiOps 写端点必须只执行一次 authOrNodeMW，
// 防止重复执行导致 v2 一次性 nonce 在同一请求内被二次校验误判为重放而返回 401。
func TestWorkerOpsRouteAcceptsSingleUseV2NodeToken(t *testing.T) {
	middleware.ResetNodeNonceCache()
	gin.SetMode(gin.TestMode)

	const nodeSecret = "worker-ops-secret-0123456789abcdef"
	jwtSecret := []byte("worker-ops-jwt-secret-0123456789ab")

	app := &config.App{
		Mode:       "worker",
		JWTSecret:  jwtSecret,
		NodeSecret: nodeSecret,
		Engine:     gin.New(),
	}
	r := router.NewRouter(app)
	r.Register()

	// 向 Worker 的 apiOps 写端点发送空 JSON（通过鉴权后应进入 handler 返回 400 参数错误，而不是 401 未授权）
	tok := middleware.GenerateNodeRequestToken("master", nodeSecret, http.MethodPost, "/api/containers/run", "")
	req := httptest.NewRequest(http.MethodPost, "/api/containers/run", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Node-ID", "master")
	req.Header.Set("X-Node-Token", tok)
	rec := httptest.NewRecorder()
	app.Engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("worker apiOps must pass v2 node auth once (expect 400 from handler), got %d: %s", rec.Code, rec.Body.String())
	}

	// 重放同一令牌必须返回 401
	reqReplay := httptest.NewRequest(http.MethodPost, "/api/containers/run", strings.NewReader(`{}`))
	reqReplay.Header.Set("Content-Type", "application/json")
	reqReplay.Header.Set("X-Node-ID", "master")
	reqReplay.Header.Set("X-Node-Token", tok)
	recReplay := httptest.NewRecorder()
	app.Engine.ServeHTTP(recReplay, reqReplay)
	if recReplay.Code != http.StatusUnauthorized {
		t.Fatalf("replayed v2 token on worker apiOps must return 401, got %d", recReplay.Code)
	}
}

// 回归测试：Master 代理跨节点 WebSocket 终端时，先在 Master 侧校验浏览器 Origin，
// 拒绝跨站 Origin（403），合法 Origin 转发到 Worker 时改写为 Worker Host 避免 Worker 侧误拒 403。
func TestNodeProxyWebSocketOriginCheckAndRewrite(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	middleware.ResetNodeNonceCache()
	gin.SetMode(gin.TestMode)

	const nodeSecret = "ws-proxy-secret-0123456789abcdef"
	jwtSecret := []byte("ws-proxy-jwt-secret-0123456789ab")

	var gotOrigin, gotHost string
	workerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOrigin = r.Header.Get("Origin")
		gotHost = r.Host
		w.WriteHeader(http.StatusOK)
	}))
	defer workerSrv.Close()
	workerAddr := strings.TrimPrefix(workerSrv.URL, "http://")

	app := &config.App{
		Mode:       "master",
		JWTSecret:  jwtSecret,
		NodeSecret: nodeSecret,
	}
	app.NodeService = nodes.New(&proxyTestDocker{}, nil, "master", nodeSecret, "local:3958", "127.0.0.1", "3958")
	app.NodeService.RegisterNode(&model.NodeInfo{
		ID:      "worker:3958",
		Name:    "worker",
		Address: workerAddr,
		Mode:    model.ModeWorker,
		Status:  model.NodeStatusOnline,
	})

	engine := gin.New()
	engine.Use(node.Proxy(app))
	masterSrv := httptest.NewServer(engine)
	defer masterSrv.Close()

	userToken, _ := middleware.GenerateToken("admin", false, jwtSecret)

	// 1. 跨站恶意 Origin 必须在 Master 侧被 403 拒绝
	badReq, _ := http.NewRequest(http.MethodGet, masterSrv.URL+"/api/containers/terminal?id=abc&target_node=worker:3958", nil)
	badReq.Header.Set("Cookie", "token="+userToken)
	badReq.Header.Set("Upgrade", "websocket")
	badReq.Header.Set("Connection", "Upgrade")
	badReq.Header.Set("Origin", "http://evil.example.com")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil WS origin must be rejected with 403, got %d", badResp.StatusCode)
	}

	// 2. 同源 Master Origin 转发到 Worker 时应改写为 Worker 的 Origin
	okReq, _ := http.NewRequest(http.MethodGet, masterSrv.URL+"/api/containers/terminal?id=abc&target_node=worker:3958", nil)
	okReq.Header.Set("Cookie", "token="+userToken)
	okReq.Header.Set("Origin", masterSrv.URL)
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", okResp.StatusCode)
	}
	if gotOrigin != "http://"+gotHost {
		t.Fatalf("expected rewritten Origin %q, got %q", "http://"+gotHost, gotOrigin)
	}
}

func newProxyAuditTestApp(t *testing.T, workerHandler http.Handler) (*config.App, *httptest.Server, string) {
	t.Helper()
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	middleware.ResetNodeNonceCache()
	gin.SetMode(gin.TestMode)

	const nodeSecret = "proxy-audit-secret-0123456789abcdef"
	jwtSecret := []byte("proxy-audit-jwt-secret-0123456789ab")
	store, err := sqlite.New(filepath.Join(t.TempDir(), "proxy-audit.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	workerSrv := httptest.NewServer(workerHandler)
	t.Cleanup(workerSrv.Close)
	workerAddr := strings.TrimPrefix(workerSrv.URL, "http://")

	app := &config.App{
		Mode:       "master",
		JWTSecret:  jwtSecret,
		NodeSecret: nodeSecret,
		SQLiteRepo: store,
		AuditRepo:  store,
	}
	app.NodeService = nodes.New(&proxyTestDocker{}, nil, "master", nodeSecret, "local:3958", "127.0.0.1", "3958")
	app.NodeService.RegisterNode(&model.NodeInfo{
		ID:      "worker-1",
		Name:    "worker",
		Address: workerAddr,
		Mode:    model.ModeWorker,
		Status:  model.NodeStatusOnline,
	})

	engine := gin.New()
	engine.Use(node.Proxy(app))
	localOnly := func(c *gin.Context) {
		c.String(http.StatusOK, "master-local")
	}
	engine.GET("/api/docker/disk-usage", localOnly)
	engine.POST("/api/docker/build-cache/prune", localOnly)
	engine.GET("/api/docker/config", localOnly)
	engine.POST("/api/docker/config/update", localOnly)
	masterSrv := httptest.NewServer(engine)
	t.Cleanup(masterSrv.Close)

	userToken, err := middleware.GenerateToken("admin", false, jwtSecret)
	if err != nil {
		t.Fatal(err)
	}
	return app, masterSrv, userToken
}

func postProxiedContainerAction(t *testing.T, masterSrv *httptest.Server, userToken string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, masterSrv.URL+"/api/containers/action?id=web1", strings.NewReader(`{"action":"restart"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("X-Target-Node", "worker-1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	// Drain the body so the Master handler has finished recording audit before assertions.
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

func TestNodeProxyRecordsMasterAuditForProxiedMutation(t *testing.T) {
	var gotPath string
	app, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))

	resp := postProxiedContainerAction(t, masterSrv, userToken)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status %d", resp.StatusCode)
	}
	if gotPath != "/api/containers/action" {
		t.Fatalf("worker got unexpected path %q", gotPath)
	}

	var records []*sqlite.AuditLogRecord
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		var err error
		records, err = app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{})
		if err != nil {
			t.Fatalf("list audit logs: %v", err)
		}
		if len(records) == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(records))
	}
	got := records[0]
	if got.Actor != "admin" || got.NodeID != "worker-1" || got.Resource != "container" || got.Action != "action" || got.Status != "success" {
		t.Fatalf("unexpected proxied audit record: %+v", got)
	}
	if got.Target != "web1" || got.Detail != "POST /api/containers/action (200)" {
		t.Fatalf("unexpected proxied audit target/detail: %+v", got)
	}
}

func TestNodeProxyDoesNotAuditProxiedRead(t *testing.T) {
	app, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))

	req, err := http.NewRequest(http.MethodGet, masterSrv.URL+"/api/containers", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("X-Target-Node", "worker-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status %d", resp.StatusCode)
	}

	records, err := app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("GET must not be audited, got %d records: %+v", len(records), records)
	}
}

func TestNodeProxyRecordsFailedAuditForWorkerError(t *testing.T) {
	app, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	resp := postProxiedContainerAction(t, masterSrv, userToken)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected worker 500, got %d", resp.StatusCode)
	}

	var records []*sqlite.AuditLogRecord
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		var err error
		records, err = app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{})
		if err != nil {
			t.Fatalf("list audit logs: %v", err)
		}
		if len(records) == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(records))
	}
	got := records[0]
	if got.Status != "failed" || got.NodeID != "worker-1" || got.Actor != "admin" {
		t.Fatalf("unexpected failed proxy audit record: %+v", got)
	}
	if got.Detail != "POST /api/containers/action (500)" {
		t.Fatalf("unexpected failed audit detail: %q", got.Detail)
	}
}

func TestNodeProxyRecordsFailedAuditForUnreachableWorker(t *testing.T) {
	app, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	// Point the registered worker at a closed local port to exercise proxy 502.
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedAddr := strings.TrimPrefix(closed.URL, "http://")
	closed.Close()
	app.NodeService.RegisterNode(&model.NodeInfo{
		ID:      "worker-1",
		Name:    "worker",
		Address: closedAddr,
		Mode:    model.ModeWorker,
		Status:  model.NodeStatusOnline,
	})

	resp := postProxiedContainerAction(t, masterSrv, userToken)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 from unreachable worker, got %d", resp.StatusCode)
	}

	var records []*sqlite.AuditLogRecord
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		var err error
		records, err = app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{})
		if err != nil {
			t.Fatalf("list audit logs: %v", err)
		}
		if len(records) == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(records))
	}
	got := records[0]
	if got.Status != "failed" || got.NodeID != "worker-1" || got.Actor != "admin" {
		t.Fatalf("unexpected unreachable proxy audit record: %+v", got)
	}
	if got.Detail != "POST /api/containers/action (502)" {
		t.Fatalf("unexpected unreachable audit detail: %q", got.Detail)
	}
}

func TestNodeProxyForwardsDockerDiskUsageToTargetWorker(t *testing.T) {
	var workerRequests atomic.Int32
	app, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workerRequests.Add(1)
		if r.URL.Path != "/api/docker/disk-usage" {
			t.Errorf("worker got unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"source":"worker"}`))
	}))

	req, err := http.NewRequest(http.MethodGet, masterSrv.URL+"/api/docker/disk-usage", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("X-Target-Node", "worker-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status %d: %s", resp.StatusCode, body)
	}
	if string(body) != `{"source":"worker"}` {
		t.Fatalf("expected response from worker, got %q", body)
	}
	if workerRequests.Load() != 1 {
		t.Fatalf("worker requests = %d; want 1", workerRequests.Load())
	}
	records, err := app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("GET must not be audited, got %d records: %+v", len(records), records)
	}
}

func TestNodeProxyForwardsBuildCachePruneAndAuditsTargetWorker(t *testing.T) {
	var workerRequests atomic.Int32
	app, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workerRequests.Add(1)
		if r.URL.Path != "/api/docker/build-cache/prune" {
			t.Errorf("worker got unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"source":"worker"}`))
	}))

	req, err := http.NewRequest(http.MethodPost, masterSrv.URL+"/api/docker/build-cache/prune", strings.NewReader(`{"all":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("X-Target-Node", "worker-1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status %d: %s", resp.StatusCode, body)
	}
	if string(body) != `{"source":"worker"}` {
		t.Fatalf("master handler executed instead of worker: %q", body)
	}
	if workerRequests.Load() != 1 {
		t.Fatalf("worker requests = %d; want 1", workerRequests.Load())
	}

	var records []*sqlite.AuditLogRecord
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		var err error
		records, err = app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{})
		if err != nil {
			t.Fatalf("list audit logs: %v", err)
		}
		if len(records) == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(records))
	}
	got := records[0]
	if got.Actor != "admin" || got.NodeID != "worker-1" || got.Resource != "docker" || got.Action != "docker/build-cache/prune" || got.Status != "success" {
		t.Fatalf("unexpected proxied audit record: %+v", got)
	}
	if got.Target != "prune" || got.Detail != "POST /api/docker/build-cache/prune (200)" {
		t.Fatalf("unexpected proxied audit target/detail: %+v", got)
	}
}

func TestNodeProxyKeepsDockerConfigEndpointsLocalOnly(t *testing.T) {
	var workerRequests atomic.Int32
	_, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		workerRequests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"source":"worker"}`))
	}))

	requests := []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodGet, path: "/api/docker/config"},
		{method: http.MethodPost, path: "/api/docker/config/update", body: `{"action":"update"}`},
	}
	for _, tc := range requests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, masterSrv.URL+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+userToken)
			req.Header.Set("X-Target-Node", "worker-1")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d: %s", resp.StatusCode, body)
			}
			if string(body) != "master-local" {
				t.Fatalf("expected local master response, got %q", body)
			}
		})
	}
	if workerRequests.Load() != 0 {
		t.Fatalf("docker config endpoints must stay local-only, worker got %d requests", workerRequests.Load())
	}
}

func TestNodeProxyForwardsStatsHistoryToTargetWorker(t *testing.T) {
	var gotPath, gotRange string
	app, masterSrv, userToken := newProxyAuditTestApp(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotRange = r.URL.Query().Get("range")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"range":"24h","intervalSeconds":600,"points":[]}`))
	}))

	req, err := http.NewRequest(http.MethodGet, masterSrv.URL+"/api/system/stats/history?range=24h", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("X-Target-Node", "worker-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status %d: %s", resp.StatusCode, body)
	}
	if gotPath != "/api/system/stats/history" {
		t.Fatalf("worker got unexpected path %q", gotPath)
	}
	if gotRange != "24h" {
		t.Fatalf("worker got range %q, want 24h", gotRange)
	}
	if string(body) != `{"range":"24h","intervalSeconds":600,"points":[]}` {
		t.Fatalf("expected response from worker, got %q", body)
	}

	records, err := app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("GET stats history must not be audited, got %d records: %+v", len(records), records)
	}
}
