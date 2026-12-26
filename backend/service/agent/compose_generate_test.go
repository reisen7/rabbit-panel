package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	model "rabbit-panel/model/agent"
	"rabbit-panel/repository/sqlite"
)

func TestParseComposeGenerateOutput(t *testing.T) {
	rawJSON := `{"yaml":"services:\n  web:\n    image: nginx:alpine","env":"PORT=8080","summary":"nginx service"}`

	t.Run("raw json", func(t *testing.T) {
		res, err := parseComposeGenerateOutput(rawJSON)
		if err != nil {
			t.Fatal(err)
		}
		if res.YAML != "services:\n  web:\n    image: nginx:alpine" || res.Env != "PORT=8080" || res.Summary != "nginx service" {
			t.Fatalf("res = %#v", res)
		}
	})

	t.Run("json fence", func(t *testing.T) {
		res, err := parseComposeGenerateOutput("```json\n" + rawJSON + "\n```")
		if err != nil {
			t.Fatal(err)
		}
		if res.YAML != "services:\n  web:\n    image: nginx:alpine" || res.Summary != "nginx service" {
			t.Fatalf("res = %#v", res)
		}
	})

	t.Run("plain fence", func(t *testing.T) {
		res, err := parseComposeGenerateOutput("```\n" + rawJSON + "\n```")
		if err != nil {
			t.Fatal(err)
		}
		if res.Env != "PORT=8080" {
			t.Fatalf("res = %#v", res)
		}
	})

	t.Run("prose around json object", func(t *testing.T) {
		res, err := parseComposeGenerateOutput("以下是配置：\n" + rawJSON + "\n请查收。")
		if err != nil {
			t.Fatal(err)
		}
		if res.YAML == "" || res.Summary != "nginx service" {
			t.Fatalf("res = %#v", res)
		}
	})

	t.Run("missing yaml", func(t *testing.T) {
		if _, err := parseComposeGenerateOutput(`{"yaml":"   ","env":"","summary":"ok"}`); !errors.Is(err, errComposeEmptyYAML) {
			t.Fatalf("err = %v, want empty yaml error", err)
		}
	})

	t.Run("missing env and summary allowed", func(t *testing.T) {
		res, err := parseComposeGenerateOutput(`{"yaml":"services:\n  web:\n    image: nginx"}`)
		if err != nil {
			t.Fatal(err)
		}
		if res.Env != "" || res.Summary != "" {
			t.Fatalf("res = %#v", res)
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		for _, raw := range []string{"", "   ", "not json", "{broken", `{"yaml":`} {
			if _, err := parseComposeGenerateOutput(raw); !errors.Is(err, errComposeInvalidOutput) {
				t.Fatalf("raw %q err = %v, want invalid output error", raw, err)
			}
		}
	})
}

func TestGenerateComposeValidatesConfigAndPrompt(t *testing.T) {
	var requests atomic.Int32
	srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeOpenAIChunk(w, flusher, `{"yaml":"services:\n  web:\n    image: nginx"}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})

	valid := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})
	if _, err := valid.GenerateCompose(context.Background(), model.ComposeGenerateRequest{Prompt: "  \n\t "}); err == nil || err.Error() != "prompt is required" {
		t.Fatalf("empty prompt err = %v", err)
	}

	disabled := &Service{}
	disabled.config = Config{}
	if _, err := disabled.GenerateCompose(context.Background(), model.ComposeGenerateRequest{Prompt: "生成 nginx"}); err == nil || err.Error() != "agent is disabled" {
		t.Fatalf("disabled err = %v", err)
	}

	incomplete := &Service{}
	incomplete.config = normalizeAgentConfig(Config{Enabled: true, APIKey: ""})
	if _, err := incomplete.GenerateCompose(context.Background(), model.ComposeGenerateRequest{Prompt: "生成 nginx"}); err == nil || err.Error() != "agent config is incomplete" {
		t.Fatalf("incomplete err = %v", err)
	}

	if requests.Load() != 0 {
		t.Fatalf("invalid requests hit LLM %d times", requests.Load())
	}
}

func TestGenerateComposeCallsLLMWithoutHistoryMutation(t *testing.T) {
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

	rawJSON := `{"yaml":"services:\n  web:\n    image: nginx:alpine\n    ports:\n      - \"${PORT:-8080}:80\"","env":"PORT=8080","summary":"A simple nginx service."}`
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
		writeOpenAIChunk(w, flusher, rawJSON[:len(rawJSON)/2])
		writeOpenAIChunk(w, flusher, rawJSON[len(rawJSON)/2:])
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})

	docker := &diagnosisDockerStub{}
	svc := newDiagnosisService(srv.URL, store, docker)

	res, err := svc.GenerateCompose(context.Background(), model.ComposeGenerateRequest{
		Prompt:       "生成一个 nginx 服务",
		ExistingYAML: "services:\n  web:\n    image: nginx:alpine",
		ExistingEnv:  "TZ=Asia/Shanghai",
		Language:     "en",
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
	if payload.Messages[0].Role != "system" || payload.Messages[0].Content != composeGenerateSystemPrompt {
		t.Fatalf("system message must be fixed compose prompt, got %q", payload.Messages[0].Content)
	}
	user := payload.Messages[1]
	if user.Role != "user" {
		t.Fatalf("user role = %q", user.Role)
	}
	for _, want := range []string{
		"生成一个 nginx 服务",
		"services:\n  web:\n    image: nginx:alpine",
		"TZ=Asia/Shanghai",
		"en",
		"<existing_yaml>",
		"<existing_env>",
	} {
		if !strings.Contains(user.Content, want) {
			t.Fatalf("user message missing %q: %s", want, user.Content)
		}
	}
	raw := string(gotBodySnapshot)
	for _, forbidden := range []string{"历史里的敏感问题", "历史里的旧回答"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("compose generate payload leaked history %q", forbidden)
		}
	}

	if res.YAML != "services:\n  web:\n    image: nginx:alpine\n    ports:\n      - \"${PORT:-8080}:80\"" ||
		res.Env != "PORT=8080" || res.Summary != "A simple nginx service." {
		t.Fatalf("res = %#v", res)
	}
	history, err := store.GetChatHistory(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("history mutated: %#v", history)
	}
	if docker.count() != 0 {
		t.Fatalf("docker calls = %d, want 0", docker.count())
	}
}

func TestGenerateComposeSanitizesUpstreamErrors(t *testing.T) {
	const secret = "sk-live-compose-secret-90210"
	const trace = "upstream-internal-trace-77"

	t.Run("http error body", func(t *testing.T) {
		srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			http.Error(w, `{"error":{"message":"invalid api key `+secret+` `+trace+`"}}`, http.StatusInternalServerError)
		})
		svc := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})
		_, err := svc.GenerateCompose(context.Background(), model.ComposeGenerateRequest{Prompt: "生成 nginx"})
		if err == nil || err.Error() != "agent upstream request failed" {
			t.Fatalf("err = %v, want generic upstream error", err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), trace) {
			t.Fatalf("err leaked upstream detail: %v", err)
		}
	})

	t.Run("stream error payload", func(t *testing.T) {
		srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"error\":{\"message\":\"stream secret %s %s\"}}\n\n", secret, trace)
		})
		svc := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})
		_, err := svc.GenerateCompose(context.Background(), model.ComposeGenerateRequest{Prompt: "生成 nginx"})
		if err == nil || err.Error() != "agent upstream request failed" {
			t.Fatalf("err = %v, want generic upstream error", err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), trace) {
			t.Fatalf("err leaked upstream detail: %v", err)
		}
	})
}

func TestGenerateComposePreservesContextCancellation(t *testing.T) {
	firstChunkSent := make(chan struct{})
	var once sync.Once
	srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeOpenAIChunk(w, flusher, `{"yaml":"services:`)
		once.Do(func() { close(firstChunkSent) })
		<-r.Context().Done()
	})
	svc := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-firstChunkSent
		cancel()
	}()

	errCh := make(chan error, 1)
	go func() {
		_, err := svc.GenerateCompose(ctx, model.ComposeGenerateRequest{Prompt: "生成 nginx"})
		errCh <- err
	}()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("GenerateCompose did not stop after context cancellation")
	}
}

func TestGenerateComposeCapsRunawayOutput(t *testing.T) {
	srv := newDiagnosisLLMServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeOpenAIChunk(w, flusher, strings.Repeat("a", maxComposeGenerateOutputBytes+1))
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})
	svc := newDiagnosisService(srv.URL, nil, &diagnosisDockerStub{})
	_, err := svc.GenerateCompose(context.Background(), model.ComposeGenerateRequest{Prompt: "生成 nginx"})
	if !errors.Is(err, errComposeOutputTooLarge) {
		t.Fatalf("err = %v, want output too large error", err)
	}
}
