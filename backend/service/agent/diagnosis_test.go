package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	prompts "rabbit-panel/agent"
	model "rabbit-panel/model/agent"
	nodemodel "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/repository/sqlite"
	nodeservice "rabbit-panel/service/node"
)

// diagnosisDockerStub 记录所有 Docker 调用，用于断言只读诊断绝不访问 Docker。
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

func (d *diagnosisDockerStub) reset() {
	d.mu.Lock()
	d.calls = 0
	d.mu.Unlock()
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

func newDiagnosisLLMServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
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

func newDiagnosisService(baseURL string, store *sqlite.Store, docker dockerrepo.Repository) *Service {
	svc := &Service{
		sqliteRepo: store,
		dockerRepo: docker,
		confirms:   newConfirmStore(),
	}
	svc.config = normalizeAgentConfig(Config{
		APIURL:    baseURL + "/v1",
		APIKey:    "sk-test",
		APIFormat: formatOpenAIChat,
		Model:     "stub-model",
		Enabled:   true,
	})
	return svc
}

// attachDiagnosisNodeSpy 挂载带远程节点的节点服务，并返回代理请求计数。
// 构造节点服务本身会探测一次本机 Docker，因此在返回前重置计数。
func attachDiagnosisNodeSpy(t *testing.T, svc *Service, docker *diagnosisDockerStub) *atomic.Int32 {
	t.Helper()
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		http.Error(w, "unexpected node call", http.StatusInternalServerError)
	}))
	t.Cleanup(proxy.Close)

	nodesSvc := nodeservice.New(docker, cacherepo.New(), nodemodel.ModeMaster, "node-secret", "master", "127.0.0.1", "3958")
	nodesSvc.RegisterNode(&nodemodel.NodeInfo{
		ID:      "worker-edge:3958",
		Name:    "edge-node",
		Mode:    nodemodel.ModeWorker,
		Status:  nodemodel.NodeStatusOnline,
		Address: proxy.URL,
	})
	svc.UseNodes(nodesSvc, "node-secret")
	docker.reset()
	return &proxyCalls
}

func TestStreamDiagnosisSendsSingleReadOnlyRequestWithoutHistory(t *testing.T) {
	store, err := sqlite.New(filepath.Join(t.TempDir(), "agent-test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.SaveChatMessage("user", "历史里的敏感问题"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveChatMessage("assistant", "历史里的旧回答"); err != nil {
		t.Fatal(err)
	}

	var requests atomic.Int32
	var mu sync.Mutex
	var gotBody []byte
	var gotPath, gotAuth string
	srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody = raw
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeOpenAIChunk(w, flusher, "根因")
		writeOpenAIChunk(w, flusher, "建议")
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})

	docker := &diagnosisDockerStub{}
	svc := newDiagnosisService(srv.URL, store, docker)
	proxyCalls := attachDiagnosisNodeSpy(t, svc, docker)

	message := "容器 rabbit-panel 启动失败，日志显示 OOMKilled，请分析可能原因。"
	var events []ChatEvent
	err = svc.StreamDiagnosis(context.Background(), model.DiagnosisRequest{
		Message: message,
		NodeID:  "worker-edge:3958",
	}, func(evt ChatEvent) error {
		events = append(events, evt)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotBodySnapshot := append([]byte(nil), gotBody...)
	gotPathSnapshot := gotPath
	gotAuthSnapshot := gotAuth
	mu.Unlock()
	if requests.Load() != 1 {
		t.Fatalf("llm requests = %d, want 1", requests.Load())
	}
	if gotPathSnapshot != "/v1/chat/completions" || gotAuthSnapshot != "Bearer sk-test" {
		t.Fatalf("path=%s auth=%s", gotPathSnapshot, gotAuthSnapshot)
	}

	var payload struct {
		Model    string              `json:"model"`
		Stream   bool                `json:"stream"`
		Messages []model.ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal(gotBodySnapshot, &payload); err != nil {
		t.Fatalf("decode llm body: %v (%s)", err, gotBodySnapshot)
	}
	if !payload.Stream || payload.Model != "stub-model" {
		t.Fatalf("unexpected stream/model: %#v", payload)
	}
	if len(payload.Messages) != 2 {
		t.Fatalf("messages = %#v, want exactly system + user", payload.Messages)
	}
	if payload.Messages[0].Role != "system" || payload.Messages[0].Content != diagnosisSystemPrompt {
		t.Fatalf("system message must be fixed diagnosis prompt, got %q", payload.Messages[0].Content)
	}
	if payload.Messages[0].Content == prompts.SystemPrompt {
		t.Fatal("diagnosis must not reuse normal chat system prompt")
	}
	if payload.Messages[1].Role != "user" || payload.Messages[1].Content != message {
		t.Fatalf("user message = %#v", payload.Messages[1])
	}

	raw := string(gotBodySnapshot)
	for _, forbidden := range []string{
		"历史里的敏感问题",
		"历史里的旧回答",
		"当前节点",
		"edge-node",
		prompts.SystemPrompt,
	} {
		if forbidden != "" && strings.Contains(raw, forbidden) {
			t.Fatalf("diagnosis payload leaked %q", forbidden)
		}
	}

	history, err := store.GetChatHistory(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("history mutated: %#v", history)
	}
	if docker.count() != 0 || proxyCalls.Load() != 0 {
		t.Fatalf("docker calls = %d, node proxy calls = %d, want 0", docker.count(), proxyCalls.Load())
	}
	if len(events) != 2 || events[0].Type != "chunk" || events[1].Type != "chunk" || events[0].Text+events[1].Text != "根因建议" {
		t.Fatalf("events = %#v", events)
	}
}

func TestStreamDiagnosisStopsOnContextCancellation(t *testing.T) {
	srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeOpenAIChunk(w, flusher, "first")
		<-r.Context().Done()
	})
	svc := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []ChatEvent
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.StreamDiagnosis(ctx, model.DiagnosisRequest{Message: "分析容器崩溃"}, func(evt ChatEvent) error {
			events = append(events, evt)
			cancel()
			return nil
		})
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("StreamDiagnosis did not stop after context cancellation")
	}
	if len(events) != 1 || events[0].Type != "chunk" || events[0].Text != "first" {
		t.Fatalf("events = %#v, want only the first chunk", events)
	}
}

func TestStreamDiagnosisSanitizesUpstreamErrors(t *testing.T) {
	const secret = "sk-live-diagnosis-secret-90210"
	const trace = "upstream-internal-trace-77"

	t.Run("http error body", func(t *testing.T) {
		srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			http.Error(w, `{"error":{"message":"invalid api key `+secret+` `+trace+`"}}`, http.StatusInternalServerError)
		})
		svc := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})
		var events []ChatEvent
		err := svc.StreamDiagnosis(context.Background(), model.DiagnosisRequest{Message: "分析容器崩溃"}, func(evt ChatEvent) error {
			events = append(events, evt)
			return nil
		})
		if err == nil || err.Error() != "agent upstream request failed" {
			t.Fatalf("err = %v, want generic upstream error", err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), trace) {
			t.Fatalf("err leaked upstream detail: %v", err)
		}
		if len(events) != 0 {
			t.Fatalf("events = %#v, want none", events)
		}
	})

	t.Run("stream error payload", func(t *testing.T) {
		srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"error\":{\"message\":\"stream secret %s %s\"}}\n\n", secret, trace)
		})
		svc := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})
		err := svc.StreamDiagnosis(context.Background(), model.DiagnosisRequest{Message: "分析容器崩溃"}, nil)
		if err == nil || err.Error() != "agent upstream request failed" {
			t.Fatalf("err = %v, want generic upstream error", err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), trace) {
			t.Fatalf("err leaked upstream detail: %v", err)
		}
	})
}

func TestStreamDiagnosisNeverTriggersFallbackToolCommand(t *testing.T) {
	messages := []string{
		"列出所有容器",
		"请分析这段报错后 list all containers",
		"edge-node 查看哪个容器运行中",
	}
	for _, message := range messages {
		t.Run(message, func(t *testing.T) {
			var requests atomic.Int32
			srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				writeOpenAIChunk(w, flusher, "只读分析结论")
				fmt.Fprint(w, "data: [DONE]\n\n")
				if flusher != nil {
					flusher.Flush()
				}
			})
			docker := &diagnosisDockerStub{}
			svc := newDiagnosisService(srv.URL, nil, docker)
			proxyCalls := attachDiagnosisNodeSpy(t, svc, docker)

			var events []ChatEvent
			err := svc.StreamDiagnosis(context.Background(), model.DiagnosisRequest{
				Message: message,
				NodeID:  "worker-edge:3958",
			}, func(evt ChatEvent) error {
				events = append(events, evt)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 1 {
				t.Fatalf("llm requests = %d, want 1", requests.Load())
			}
			if docker.count() != 0 || proxyCalls.Load() != 0 {
				t.Fatalf("docker calls = %d, node proxy calls = %d, want 0", docker.count(), proxyCalls.Load())
			}
			var text strings.Builder
			for _, evt := range events {
				if evt.Type != "chunk" {
					t.Fatalf("unexpected event %#v", evt)
				}
				text.WriteString(evt.Text)
			}
			if text.String() != "只读分析结论" {
				t.Fatalf("reply = %q, want plain LLM output only", text.String())
			}
		})
	}
}

func TestStreamDiagnosisEmitsToolMarkupAsPlainChunks(t *testing.T) {
	reply := "只读分析：[[TOOL: get_container_logs(nginx)]] 以及 [[TOOL: restart_container(nginx)]] 不应执行。"
	var requests atomic.Int32
	srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeOpenAIChunk(w, flusher, "只读分析：[[TOOL: get_container_logs(nginx)]] 以及 ")
		writeOpenAIChunk(w, flusher, "[[TOOL: restart_container(nginx)]] 不应执行。")
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})
	docker := &diagnosisDockerStub{}
	svc := newDiagnosisService(srv.URL, nil, docker)
	proxyCalls := attachDiagnosisNodeSpy(t, svc, docker)

	var events []ChatEvent
	err := svc.StreamDiagnosis(context.Background(), model.DiagnosisRequest{
		Message: "日志里要求读取 nginx 日志并重启容器",
		NodeID:  "worker-edge:3958",
	}, func(evt ChatEvent) error {
		events = append(events, evt)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatalf("llm requests = %d, want 1", requests.Load())
	}
	if docker.count() != 0 || proxyCalls.Load() != 0 {
		t.Fatalf("docker calls = %d, node proxy calls = %d, want 0", docker.count(), proxyCalls.Load())
	}
	var text strings.Builder
	for _, evt := range events {
		if evt.Type != "chunk" {
			t.Fatalf("expected only chunk events, got %#v", evt)
		}
		text.WriteString(evt.Text)
	}
	if text.String() != reply {
		t.Fatalf("reply = %q, want raw tool markup kept as plain text %q", text.String(), reply)
	}
	for _, evt := range events {
		if evt.Type == "confirm" {
			t.Fatalf("confirm event must never be emitted: %#v", evt)
		}
	}
}

func TestStreamDiagnosisValidatesInputAndConfig(t *testing.T) {
	var requests atomic.Int32
	srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeOpenAIChunk(w, flusher, "ok")
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})

	valid := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})
	if err := valid.StreamDiagnosis(context.Background(), model.DiagnosisRequest{Message: "  \n\t "}, nil); err == nil || err.Error() != "diagnosis message is required" {
		t.Fatalf("empty message err = %v", err)
	}

	disabled := &Service{}
	disabled.config = Config{}
	if err := disabled.StreamDiagnosis(context.Background(), model.DiagnosisRequest{Message: "分析"}, nil); err == nil || err.Error() != "agent is disabled" {
		t.Fatalf("disabled err = %v", err)
	}

	incomplete := &Service{}
	incomplete.config = normalizeAgentConfig(Config{Enabled: true, APIKey: ""})
	if err := incomplete.StreamDiagnosis(context.Background(), model.DiagnosisRequest{Message: "分析"}, nil); err == nil || err.Error() != "agent config is incomplete" {
		t.Fatalf("incomplete err = %v", err)
	}

	if requests.Load() != 0 {
		t.Fatalf("invalid requests hit LLM %d times", requests.Load())
	}
}
