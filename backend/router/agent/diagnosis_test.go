package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/gin-gonic/gin"

	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/repository/sqlite"
	agentrouter "rabbit-panel/router/agent"
	chat "rabbit-panel/service/agent"
)

type diagnosisDockerStub struct {
	dockerrepo.Repository
	mu    sync.Mutex
	calls int
}

func (d *diagnosisDockerStub) record() {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
}

func (d *diagnosisDockerStub) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *diagnosisDockerStub) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	d.record()
	return nil, nil
}

func (d *diagnosisDockerStub) ContainerLogs(context.Context, string, types.ContainerLogsOptions) (io.ReadCloser, error) {
	d.record()
	return io.NopCloser(strings.NewReader("stub logs")), nil
}

func (d *diagnosisDockerStub) ContainerRestart(context.Context, string, *int) error {
	d.record()
	return nil
}

func (d *diagnosisDockerStub) ContainerStart(context.Context, string, container.StartOptions) error {
	d.record()
	return nil
}

func (d *diagnosisDockerStub) ContainerStop(context.Context, string, *int) error {
	d.record()
	return nil
}

func (d *diagnosisDockerStub) ContainerRemove(context.Context, string, container.RemoveOptions) error {
	d.record()
	return nil
}

func (d *diagnosisDockerStub) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	d.record()
	return types.ContainerJSON{}, nil
}

// newDiagnosisEngine 创建隔离的测试环境：临时工作目录、临时 SQLite、模拟 LLM 服务与路由。
// initialConfig 非空时在服务启动前写入 ./data/agent.json，用于构造损坏/不完整的初始配置。
func newDiagnosisEngine(t *testing.T, llm http.HandlerFunc, initialConfig string) (*gin.Engine, *chat.Service, *diagnosisDockerStub) {
	t.Helper()
	t.Chdir(t.TempDir())

	if initialConfig != "" {
		if err := os.MkdirAll("data", 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("data", "agent.json"), []byte(initialConfig), 0600); err != nil {
			t.Fatal(err)
		}
	}

	gin.SetMode(gin.TestMode)
	store, err := sqlite.New(filepath.Join(t.TempDir(), "agent-test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	docker := &diagnosisDockerStub{}
	svc := chat.New(store, docker)

	if llm != nil {
		srv := httptest.NewServer(llm)
		t.Cleanup(srv.Close)
		if err := svc.SaveConfig(chat.Config{
			APIURL:    srv.URL + "/v1",
			APIKey:    "sk-test",
			APIFormat: "openai_chat",
			Model:     "stub-model",
			Enabled:   true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	engine := gin.New()
	agentrouter.Register(engine.Group("/api"), svc)
	return engine, svc, docker
}

func writeOpenAIChunk(w http.ResponseWriter, flusher http.Flusher, text string) {
	payload, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{"delta": map[string]string{"content": text}}},
	})
	fmt.Fprintf(w, "data: %s\n\n", payload)
	if flusher != nil {
		flusher.Flush()
	}
}

func newDiagnosisLLM(t *testing.T, chunks ...string) (http.HandlerFunc, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, chunk := range chunks {
			writeOpenAIChunk(w, flusher, chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	return handler, &requests
}

func postDiagnosis(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/agent/diagnose", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func decodeDiagnosisSSE(t *testing.T, body string) ([]chat.ChatEvent, bool) {
	t.Helper()
	var events []chat.ChatEvent
	done := false
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		if !strings.HasPrefix(block, "data:") {
			t.Fatalf("unexpected SSE block %q", block)
		}
		payload := strings.TrimSpace(strings.TrimPrefix(block, "data:"))
		if payload == "[DONE]" {
			done = true
			continue
		}
		var evt chat.ChatEvent
		if err := json.Unmarshal([]byte(payload), &evt); err != nil {
			t.Fatalf("invalid SSE payload %q: %v", payload, err)
		}
		events = append(events, evt)
	}
	return events, done
}

func assertJSONErrorBeforeSSE(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantBody string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body %s)", rec.Code, wantStatus, rec.Body.String())
	}
	contentType := rec.Header().Get("Content-Type")
	if !strings.Contains(contentType, "application/json") || strings.Contains(contentType, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want JSON before SSE headers", contentType)
	}
	if rec.Body.String() != wantBody {
		t.Fatalf("body = %q, want %q", rec.Body.String(), wantBody)
	}
}

func TestDiagnosisRejectsEmptyAndWhitespaceMessage(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, "ok")
	engine, _, docker := newDiagnosisEngine(t, handler, "")

	cases := []string{`{}`, `{"message":""}`, `{"message":"   \n\t  "}`, `{"message":"   "}`}
	for _, body := range cases {
		rec := postDiagnosis(engine, body)
		assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"message is required"}`)
	}
	if rec := postDiagnosis(engine, `{"message":`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d", rec.Code)
	}
	if requests.Load() != 0 || docker.count() != 0 {
		t.Fatalf("llm requests = %d, docker calls = %d, want 0", requests.Load(), docker.count())
	}
}

func TestDiagnosisEnforcesMessageRuneLimit(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, "诊断完成")
	engine, _, docker := newDiagnosisEngine(t, handler, "")

	for _, message := range []string{
		strings.Repeat("中", 12001),
		strings.Repeat("a", 12001),
	} {
		rec := postDiagnosis(engine, `{"message":"`+message+`"}`)
		assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"message is too long"}`)
	}
	if requests.Load() != 0 {
		t.Fatalf("oversized requests hit LLM %d times", requests.Load())
	}

	exact := strings.Repeat("中", 12000)
	rec := postDiagnosis(engine, `{"message":"`+exact+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("exact 12000 runes status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	events, done := decodeDiagnosisSSE(t, rec.Body.String())
	if !done || len(events) != 1 || events[0].Type != "chunk" || events[0].Text != "诊断完成" {
		t.Fatalf("events = %#v done = %v", events, done)
	}
	if requests.Load() != 1 || docker.count() != 0 {
		t.Fatalf("llm requests = %d, docker calls = %d, want 1/0", requests.Load(), docker.count())
	}
}

func TestDiagnosisRejectsOversizedBodyWith413(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, "ok")
	engine, _, _ := newDiagnosisEngine(t, handler, "")

	body := `{"message":"` + strings.Repeat("a", 128<<10) + `"}`
	rec := postDiagnosis(engine, body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body %s)", rec.Code, rec.Body.String())
	}
	contentType := rec.Header().Get("Content-Type")
	if !strings.Contains(contentType, "application/json") || strings.Contains(contentType, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want JSON", contentType)
	}
	if rec.Body.String() != `{"error":"request body too large"}` {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if requests.Load() != 0 {
		t.Fatalf("oversized body hit LLM %d times", requests.Load())
	}
}

func TestDiagnosisRejectsTrailingDataBeforeSSE(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, "ok")
	engine, _, _ := newDiagnosisEngine(t, handler, "")

	t.Run("oversized trailing whitespace", func(t *testing.T) {
		rec := postDiagnosis(engine, `{"message":"a"}`+strings.Repeat(" ", (128<<10)+1))
		assertJSONErrorBeforeSSE(t, rec, http.StatusRequestEntityTooLarge, `{"error":"request body too large"}`)
	})
	t.Run("concatenated JSON objects", func(t *testing.T) {
		rec := postDiagnosis(engine, `{"message":"a"}{"message":"b"}`)
		assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"请求参数错误"}`)
	})
	if requests.Load() != 0 {
		t.Fatal("invalid bodies reached the upstream service")
	}
}

func TestDiagnosisSharedRedactionVectors(t *testing.T) {
	// Read before newDiagnosisEngine changes the working directory.
	data, err := os.ReadFile("testdata/diagnosis_redaction_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		MustRedactAndBackendReject []struct {
			Name, Input, Redacted string
			Forbidden             []string
		}
		MustPassBackendAfterRedaction []string
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.MustRedactAndBackendReject) == 0 || len(fixture.MustPassBackendAfterRedaction) == 0 {
		t.Fatal("missing shared diagnosis vectors")
	}

	handler, requests := newDiagnosisLLM(t, "ok")
	engine, _, _ := newDiagnosisEngine(t, handler, "")
	post := func(t *testing.T, message string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]string{"message": message})
		if err != nil {
			t.Fatal(err)
		}
		return postDiagnosis(engine, string(body))
	}
	assertAccepted := func(t *testing.T, message string) {
		t.Helper()
		rec := post(t, message)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
			t.Fatalf("expected SSE, got %d: %s", rec.Code, rec.Body.String())
		}
		events, done := decodeDiagnosisSSE(t, rec.Body.String())
		if !done || len(events) != 1 || events[0].Text != "ok" {
			t.Fatalf("events = %#v done = %v", events, done)
		}
	}

	for _, vector := range fixture.MustRedactAndBackendReject {
		t.Run(vector.Name, func(t *testing.T) {
			rec := post(t, vector.Input)
			assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"diagnosis message contains unredacted credentials"}`)
			for _, forbidden := range vector.Forbidden {
				if strings.Contains(rec.Body.String(), forbidden) {
					t.Error("response echoed a forbidden substring")
				}
			}
			assertAccepted(t, vector.Redacted)
		})
	}
	for i, message := range fixture.MustPassBackendAfterRedaction {
		t.Run(fmt.Sprintf("safe_%d", i), func(t *testing.T) {
			assertAccepted(t, message)
		})
	}
	if int(requests.Load()) != len(fixture.MustRedactAndBackendReject)+len(fixture.MustPassBackendAfterRedaction) {
		t.Errorf("unexpected upstream request count: %d", requests.Load())
	}
}

func TestDiagnosisRejectsTimestampedKeyLinesWithoutMarkers(t *testing.T) {
	engine, _, _ := newDiagnosisEngine(t, nil, "")
	line := "2026-12-23T10:15:30.123456789+08:00 " + strings.Repeat("B", 64)
	rec := postDiagnosis(engine, `{"message":"`+strings.Repeat(line+`\n`, 3)+`"}`)
	assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"diagnosis message contains unredacted credentials"}`)
}

func TestDiagnosisRejectsComposePrefixedConsecutiveKeyLines(t *testing.T) {
	engine, _, _ := newDiagnosisEngine(t, nil, "")
	cases := []struct {
		name string
		line string
	}{
		{name: "compose prefix", line: "web-1  | " + strings.Repeat("C", 64)},
		{name: "compose prefix with timestamp", line: "web-1  | 2026-12-28T00:00:00.000000000Z " + strings.Repeat("D", 64)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postDiagnosis(engine, `{"message":"`+strings.Repeat(tc.line+`\n`, 3)+`"}`)
			assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"diagnosis message contains unredacted credentials"}`)
		})
	}
}

func TestDiagnosisRejectsInterleavedComposeKeyLines(t *testing.T) {
	engine, _, _ := newDiagnosisEngine(t, nil, "")
	keyLine := strings.Repeat("E", 64)
	message := strings.Join([]string{
		"web-1 | " + keyLine,
		"db-1 | SELECT 1",
		"web-1 | " + keyLine,
		"db-1 | ok",
		"web-1 | " + keyLine,
	}, "\n")
	rec := postDiagnosis(engine, fmt.Sprintf(`{"message":%q}`, message))
	assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"diagnosis message contains unredacted credentials"}`)
}

func TestDiagnosisAllowsKeyLinesSplitAcrossComposeServices(t *testing.T) {
	llm, _ := newDiagnosisLLM(t, "ok")
	engine, _, _ := newDiagnosisEngine(t, llm, "")
	keyLine := strings.Repeat("F", 64)
	message := strings.Join([]string{
		"web-1 | " + keyLine,
		"web-1 | " + keyLine,
		"db-1 | " + keyLine,
		"db-1 | " + keyLine,
	}, "\n")
	rec := postDiagnosis(engine, fmt.Sprintf(`{"message":%q}`, message))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected SSE, got %d: %s", rec.Code, rec.Body.String())
	}
	events, done := decodeDiagnosisSSE(t, rec.Body.String())
	if !done || len(events) != 1 || events[0].Text != "ok" {
		t.Fatalf("events = %#v done = %v", events, done)
	}
}

func TestDiagnosisRejectsDisabledAgentBeforeSSE(t *testing.T) {
	engine, _, _ := newDiagnosisEngine(t, nil, "")
	rec := postDiagnosis(engine, `{"message":"分析一下容器崩溃"}`)
	assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"agent is disabled"}`)
	if strings.Contains(rec.Body.String(), "[DONE]") || strings.Contains(rec.Body.String(), "data:") {
		t.Fatalf("disabled response must not contain SSE frames: %q", rec.Body.String())
	}
}

func TestDiagnosisRejectsIncompleteConfigBeforeSSE(t *testing.T) {
	// normalizeAgentConfig 会为空的 api_url / model 填默认值，因此对外可观测的
	// “配置不完整” 场景是已启用但缺少 api_key。
	initial := `{"enabled":true,"api_url":"http://127.0.0.1:1/v1","api_key":"","model":"stub-model","api_format":"openai_chat"}`
	engine, svc, _ := newDiagnosisEngine(t, nil, initial)
	if cfg := svc.GetConfig(); !cfg.Enabled || cfg.APIKey != "" {
		t.Fatalf("fixture config = %#v", cfg)
	}
	rec := postDiagnosis(engine, `{"message":"分析一下容器崩溃"}`)
	assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"agent config is incomplete"}`)
	if strings.Contains(rec.Body.String(), "data:") {
		t.Fatalf("incomplete config response must not contain SSE frames: %q", rec.Body.String())
	}
}

func TestDiagnosisRejectsResidualCredentialsWithoutEcho(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, "分析完成")
	engine, _, docker := newDiagnosisEngine(t, handler, "")

	cases := []struct {
		name    string
		message string
		secret  string
	}{
		{
			name:    "jwt",
			message: "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
			secret:  "eyJhbGciOiJIUzI1NiJ9",
		},
		{
			name:    "pem private key",
			message: "-----BEGIN RSA PRIVATE KEY-----\nMIIEsecretpemmaterial",
			secret:  "MIIEsecretpemmaterial",
		},
		{
			name:    "authorization header",
			message: "Authorization: Bearer sk-live-auth-secret-marker",
			secret:  "sk-live-auth-secret-marker",
		},
		{
			name:    "cookie header",
			message: "Cookie: session=cookie-secret-marker-123",
			secret:  "cookie-secret-marker-123",
		},
		{
			name:    "password key value",
			message: "password=supersecret-marker-456",
			secret:  "supersecret-marker-456",
		},
		{
			name:    "api key value",
			message: "api_key=sk-key-secret-marker-789",
			secret:  "sk-key-secret-marker-789",
		},
		{
			name:    "compact pgpassword env",
			message: "PGPASSWORD=supersecret",
			secret:  "supersecret",
		},
		{
			name:    "redis requirepass flag",
			message: "redis-server --requirepass myredispass",
			secret:  "myredispass",
		},
		{
			name:    "quoted redis requirepass flag",
			message: `redis-server --requirepass "myredispass"`,
			secret:  "myredispass",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]string{"message": tc.message})
			if err != nil {
				t.Fatal(err)
			}
			rec := postDiagnosis(engine, string(payload))
			assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"diagnosis message contains unredacted credentials"}`)
			if strings.Contains(rec.Body.String(), tc.secret) {
				t.Fatalf("response echoed raw secret %q: %s", tc.secret, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "data:") {
				t.Fatalf("credential rejection must not contain SSE frames: %q", rec.Body.String())
			}
		})
	}
	if requests.Load() != 0 || docker.count() != 0 {
		t.Fatalf("llm requests = %d, docker calls = %d, want 0", requests.Load(), docker.count())
	}

	// 已脱敏占位符必须通过校验并正常流式返回。
	redacted := "故障证据：\nAuthorization: Bearer [REDACTED]\nCookie: [REDACTED]\npassword=[REDACTED]\ntoken: [REDACTED]\napi_key=[REDACTED]\nPGPASSWORD=[REDACTED]\nredis-server --requirepass [REDACTED]\nredis-server --requirepass \"[REDACTED]\""
	payload, err := json.Marshal(map[string]string{"message": redacted})
	if err != nil {
		t.Fatal(err)
	}
	rec := postDiagnosis(engine, string(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("redacted message status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	events, done := decodeDiagnosisSSE(t, rec.Body.String())
	if !done || len(events) != 1 || events[0].Type != "chunk" || events[0].Text != "分析完成" {
		t.Fatalf("events = %#v done = %v", events, done)
	}
	if requests.Load() != 1 {
		t.Fatalf("llm requests = %d, want 1", requests.Load())
	}
}

func TestDiagnosisRejectsStructuredArgvCLISecretWithoutEcho(t *testing.T) {
	const secret = "DemoValue"
	handler, requests := newDiagnosisLLM(t, "分析完成")
	engine, _, docker := newDiagnosisEngine(t, handler, "")

	rejected := `{"args":["redis-server","--requirepass","DemoValue"]}`
	payload, err := json.Marshal(map[string]string{"message": rejected})
	if err != nil {
		t.Fatal(err)
	}
	rec := postDiagnosis(engine, string(payload))
	assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"diagnosis message contains unredacted credentials"}`)
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("response echoed raw secret %q: %s", secret, rec.Body.String())
	}
	if requests.Load() != 0 || docker.count() != 0 {
		t.Fatalf("llm requests = %d, docker calls = %d, want 0", requests.Load(), docker.count())
	}

	accepted := `{"args":["redis-server","--requirepass","[REDACTED]"]}`
	payload, err = json.Marshal(map[string]string{"message": accepted})
	if err != nil {
		t.Fatal(err)
	}
	rec = postDiagnosis(engine, string(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("redacted structured argv status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	events, done := decodeDiagnosisSSE(t, rec.Body.String())
	if !done || len(events) != 1 || events[0].Type != "chunk" || events[0].Text != "分析完成" {
		t.Fatalf("events = %#v done = %v", events, done)
	}
	if requests.Load() != 1 {
		t.Fatalf("llm requests = %d, want 1", requests.Load())
	}
}

func TestDiagnosisRejectsRedisShortAuthSecretsWithoutEcho(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, "分析完成")
	engine, _, docker := newDiagnosisEngine(t, handler, "")

	rejected := []struct {
		name    string
		message string
		secret  string
	}{
		{name: "structured redis-cli -a", message: `{"args":["redis-cli","-a","DemoValue"]}`, secret: "DemoValue"},
		{name: "structured redis-cli options before -a", message: `{"args":["redis-cli","-h","127.0.0.1","-a","DemoValue"]}`, secret: "DemoValue"},
		{name: "quoted requirepass assign with spaces", message: `redis-server "--requirepass=Some DemoValue"`, secret: "Some DemoValue"},
		{name: "quoted requirepass placeholder plus leaked tail", message: `["--requirepass=[REDACTED] DemoValue"]`, secret: "DemoValue"},
		{name: "single quoted password placeholder plus tail", message: `redis-server '--password=[REDACTED] extra'`, secret: "extra"},
		{name: "unquoted requirepass leading bracket", message: `REDIS_ARGS=--requirepass ]DemoValue`, secret: "]DemoValue"},
		{name: "quoted -a= assign", message: `redis-cli "-a=DemoValue" ping`, secret: "DemoValue"},
		{name: "single quoted -a= assign with tail", message: `redis-cli '-a=[REDACTED] extra' ping`, secret: "extra"},
		{name: "plain cli options before -a", message: `redis-cli -h 127.0.0.1 -a DemoValue ping`, secret: "DemoValue"},
		{name: "plain cli -a leading bracket", message: `redis-cli -a ]DemoValue`, secret: "]DemoValue"},
		{name: "plain cli -a= assign", message: `redis-cli -a=DemoValue`, secret: "DemoValue"},
		{name: "valkey-cli -a", message: `valkey-cli -a DemoValue`, secret: "DemoValue"},
		{name: "redis-benchmark -a", message: `redis-benchmark -a DemoValue`, secret: "DemoValue"},
	}
	for _, tc := range rejected {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]string{"message": tc.message})
			if err != nil {
				t.Fatal(err)
			}
			rec := postDiagnosis(engine, string(payload))
			assertJSONErrorBeforeSSE(t, rec, http.StatusBadRequest, `{"error":"diagnosis message contains unredacted credentials"}`)
			if strings.Contains(rec.Body.String(), tc.secret) {
				t.Fatalf("response echoed raw secret %q: %s", tc.secret, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "data:") {
				t.Fatalf("credential rejection must not contain SSE frames: %q", rec.Body.String())
			}
		})
	}
	if requests.Load() != 0 || docker.count() != 0 {
		t.Fatalf("rejected messages reached llm=%d docker=%d", requests.Load(), docker.count())
	}

	accepted := []struct {
		name    string
		message string
	}{
		{name: "redacted structured redis-cli -a", message: `{"args":["redis-cli","-a","[REDACTED]"]}`},
		{name: "redacted plain redis-cli -a", message: `redis-cli -a [REDACTED] ping`},
		{name: "redacted plain parenthesized value", message: `redis-cli -a ([REDACTED]) ping`},
		{name: "redacted quoted -a= assign", message: `redis-cli "-a=[REDACTED]" ping`},
		{name: "redacted quoted requirepass assign", message: `redis-server "--requirepass=[REDACTED]"`},
		{name: "docker ps -a", message: `docker ps -a`},
		{name: "cp -a", message: `cp -a /src /dst`},
		{name: "multiline redis-cli and docker ps -a", message: "redis-cli ping\ndocker ps -a"},
	}
	for _, tc := range accepted {
		t.Run("accept/"+tc.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]string{"message": tc.message})
			if err != nil {
				t.Fatal(err)
			}
			rec := postDiagnosis(engine, string(payload))
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
				t.Fatalf("expected SSE, got %d: %s", rec.Code, rec.Body.String())
			}
			events, done := decodeDiagnosisSSE(t, rec.Body.String())
			if !done || len(events) != 1 || events[0].Text != "分析完成" {
				t.Fatalf("events = %#v done = %v", events, done)
			}
		})
	}
	if int(requests.Load()) != len(accepted) {
		t.Fatalf("llm requests = %d, want %d", requests.Load(), len(accepted))
	}
	if docker.count() != 0 {
		t.Fatalf("docker calls = %d, want 0", docker.count())
	}
}

func TestDiagnosisStreamsChunksAndWritesNoChatHistory(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, "① 可能根因：", "OOM 导致进程被杀。")
	engine, svc, docker := newDiagnosisEngine(t, handler, "")

	rec := postDiagnosis(engine, `{"message":"容器 rabbit-panel 启动失败，日志显示 OOMKilled，请分析可能原因。"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	events, done := decodeDiagnosisSSE(t, rec.Body.String())
	if !done {
		t.Fatalf("missing [DONE] in %q", rec.Body.String())
	}
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	var text strings.Builder
	for _, evt := range events {
		if evt.Type != "chunk" {
			t.Fatalf("unexpected event %#v", evt)
		}
		text.WriteString(evt.Text)
	}
	if text.String() != "① 可能根因：OOM 导致进程被杀。" {
		t.Fatalf("streamed text = %q", text.String())
	}

	history, err := svc.GetChatHistory(100)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 0 {
		t.Fatalf("diagnosis wrote chat history: %#v", history)
	}
	if requests.Load() != 1 || docker.count() != 0 {
		t.Fatalf("llm requests = %d, docker calls = %d, want 1/0", requests.Load(), docker.count())
	}
}

func TestDiagnosisUpstreamErrorStreamsSanitizedErrorThenDone(t *testing.T) {
	const secret = "sk-live-upstream-secret-marker"
	const trace = "upstream-internal-trace-marker"

	t.Run("http 500", func(t *testing.T) {
		engine, svc, docker := newDiagnosisEngine(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			http.Error(w, `{"error":{"message":"invalid api key `+secret+` `+trace+`"}}`, http.StatusInternalServerError)
		}, "")

		rec := postDiagnosis(engine, `{"message":"分析一下容器崩溃"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("SSE response status = %d body = %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Content-Type") != "text/event-stream" {
			t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
		}
		events, done := decodeDiagnosisSSE(t, rec.Body.String())
		if !done {
			t.Fatalf("missing [DONE] in %q", rec.Body.String())
		}
		if len(events) != 1 || events[0].Type != "error" || events[0].Text != "agent upstream request failed" {
			t.Fatalf("events = %#v", events)
		}
		raw := rec.Body.String()
		if strings.Contains(raw, secret) || strings.Contains(raw, trace) {
			t.Fatalf("upstream error body leaked into response: %q", raw)
		}
		history, err := svc.GetChatHistory(100)
		if err != nil {
			t.Fatal(err)
		}
		if len(history) != 0 || docker.count() != 0 {
			t.Fatalf("history = %#v docker calls = %d", history, docker.count())
		}
	})

	t.Run("stream error payload", func(t *testing.T) {
		engine, _, _ := newDiagnosisEngine(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"error\":{\"message\":\"stream secret %s %s\"}}\n\n", secret, trace)
		}, "")

		rec := postDiagnosis(engine, `{"message":"分析一下容器崩溃"}`)
		events, done := decodeDiagnosisSSE(t, rec.Body.String())
		if !done || len(events) != 1 || events[0].Type != "error" || events[0].Text != "agent upstream request failed" {
			t.Fatalf("events = %#v done = %v body = %q", events, done, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), trace) {
			t.Fatalf("upstream stream error leaked into response: %q", rec.Body.String())
		}
	})
}
