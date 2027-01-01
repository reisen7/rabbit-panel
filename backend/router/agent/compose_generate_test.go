package agent_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/agent"
)

func postComposeGenerate(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/agent/generate-compose", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestGenerateComposeRejectsEmptyPrompt(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, `{"yaml":"services:\n  web:\n    image: nginx"}`)
	engine, _, docker := newDiagnosisEngine(t, handler, "")

	cases := []string{`{}`, `{"prompt":""}`, `{"prompt":"   \n\t  "}`}
	for _, body := range cases {
		rec := postComposeGenerate(engine, body)
		if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"prompt is required"}` {
			t.Fatalf("body %q -> status %d body %s", body, rec.Code, rec.Body.String())
		}
	}
	if requests.Load() != 0 || docker.count() != 0 {
		t.Fatalf("llm requests = %d docker calls = %d, want 0", requests.Load(), docker.count())
	}
}

func TestGenerateComposeRejectsOversizedBodyWith413(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, `{"yaml":"services:\n  web:\n    image: nginx"}`)
	engine, _, _ := newDiagnosisEngine(t, handler, "")

	body := `{"prompt":"` + strings.Repeat("a", 64<<10) + `"}`
	rec := postComposeGenerate(engine, body)
	if rec.Code != http.StatusRequestEntityTooLarge || rec.Body.String() != `{"error":"request body too large"}` {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if requests.Load() != 0 {
		t.Fatalf("oversized body hit LLM %d times", requests.Load())
	}
}

func TestGenerateComposeRejectsTrailingJSON(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, `{"yaml":"services:\n  web:\n    image: nginx"}`)
	engine, _, _ := newDiagnosisEngine(t, handler, "")

	rec := postComposeGenerate(engine, `{"prompt":"生成 nginx"}{"prompt":"第二个"}`)
	if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"请求参数错误"}` {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if requests.Load() != 0 {
		t.Fatal("trailing json reached the upstream service")
	}
}

func TestGenerateComposeRejectsOverlongFields(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, `{"yaml":"services:\n  web:\n    image: nginx"}`)
	engine, _, _ := newDiagnosisEngine(t, handler, "")

	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "prompt",
			body: `{"prompt":"` + strings.Repeat("中", 2001) + `"}`,
			want: `{"error":"prompt is too long"}`,
		},
		{
			name: "existing_yaml",
			body: `{"prompt":"生成 nginx","existing_yaml":"` + strings.Repeat("a", 32001) + `"}`,
			want: `{"error":"existing_yaml is too long"}`,
		},
		{
			name: "existing_env",
			body: `{"prompt":"生成 nginx","existing_env":"` + strings.Repeat("a", 8001) + `"}`,
			want: `{"error":"existing_env is too long"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postComposeGenerate(engine, tc.body)
			if rec.Code != http.StatusBadRequest || rec.Body.String() != tc.want {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
		})
	}
	if requests.Load() != 0 {
		t.Fatalf("overlong fields hit LLM %d times", requests.Load())
	}
}

func TestGenerateComposeRejectsUnredactedSecrets(t *testing.T) {
	handler, requests := newDiagnosisLLM(t, `{"yaml":"services:\n  web:\n    image: nginx"}`)
	engine, _, _ := newDiagnosisEngine(t, handler, "")

	cases := []struct {
		name   string
		body   string
		secret string
	}{
		{
			name:   "existing_env",
			body:   `{"prompt":"生成 nginx","existing_env":"DB_PASSWORD=supersecret-marker-123"}`,
			secret: "supersecret-marker-123",
		},
		{
			name:   "prompt",
			body:   `{"prompt":"部署服务 api_key=sk-live-secret-marker-xyz123456"}`,
			secret: "sk-live-secret-marker-xyz123456",
		},
		{
			name:   "existing_yaml",
			body:   `{"prompt":"生成 nginx","existing_yaml":"services:\n  db:\n    environment:\n      password: super-secret-marker-456"}`,
			secret: "super-secret-marker-456",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postComposeGenerate(engine, tc.body)
			if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"request contains unredacted credentials"}` {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), tc.secret) {
				t.Fatalf("response echoed raw secret: %s", rec.Body.String())
			}
		})
	}
	if requests.Load() != 0 {
		t.Fatalf("secret requests hit LLM %d times", requests.Load())
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "PGPASSWORD in yaml", body: `{"prompt":"update","existing_yaml":"services:\n  db:\n    environment:\n      - PGPASSWORD=demo-value"}`},
		{name: "PGPASSWORD fallback default secret", body: `{"prompt":"update","existing_yaml":"services:\n  db:\n    environment:\n      PGPASSWORD: ${PGPASSWORD:-demo-value}"}`},
		{name: "redis requirepass flag", body: `{"prompt":"update","existing_yaml":"services:\n  cache:\n    command: redis-server --requirepass mypass123"}`},
		{name: "quoted redis requirepass flag", body: `{"prompt":"update","existing_yaml":"services:\n  cache:\n    command: redis-server --requirepass \"demo-value\""}`},
		{name: "multiline yaml secret", body: `{"prompt":"update","existing_yaml":"services:\n  db:\n    environment:\n      DB_PASSWORD: |-\n        secret-line"}`},
		{name: "raw existing_env value", body: `{"prompt":"update","existing_env":"APP_PORT=8080"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postComposeGenerate(engine, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s: status = %d body = %s, want 400", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestGenerateComposeRejectsDisabledAndIncompleteAgent(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		engine, _, _ := newDiagnosisEngine(t, nil, "")
		rec := postComposeGenerate(engine, `{"prompt":"生成 nginx"}`)
		if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"agent is disabled"}` {
			t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("incomplete config", func(t *testing.T) {
		initial := `{"enabled":true,"api_url":"http://127.0.0.1:1/v1","api_key":"","model":"stub-model","api_format":"openai_chat"}`
		engine, _, _ := newDiagnosisEngine(t, nil, initial)
		rec := postComposeGenerate(engine, `{"prompt":"生成 nginx"}`)
		if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"agent config is incomplete"}` {
			t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
		}
	})
}

func TestGenerateComposeHappyPath(t *testing.T) {
	reply := `{"yaml":"services:\n  web:\n    image: nginx:alpine\n    environment:\n      TZ: ${TZ}","env":"TZ=Asia/Shanghai","summary":"一个简单的 nginx 服务。"}`
	handler, requests := newDiagnosisLLM(t, reply[:len(reply)/2], reply[len(reply)/2:])
	engine, svc, docker := newDiagnosisEngine(t, handler, "")

	body := `{"prompt":"生成一个 nginx 服务","existing_yaml":"services:\n  web:\n    image: nginx:alpine","existing_env":"TZ=","language":"zh-CN"}`
	rec := postComposeGenerate(engine, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}

	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v (%s)", err, rec.Body.String())
	}
	if len(payload) != 3 {
		t.Fatalf("payload keys = %#v, want exactly yaml/env/summary", payload)
	}
	var res model.ComposeGenerateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.YAML != "services:\n  web:\n    image: nginx:alpine\n    environment:\n      TZ: ${TZ}" ||
		res.Env != "TZ=Asia/Shanghai" ||
		res.Summary != "一个简单的 nginx 服务。" {
		t.Fatalf("res = %#v", res)
	}
	if requests.Load() != 1 || docker.count() != 0 {
		t.Fatalf("llm requests = %d docker calls = %d, want 1/0", requests.Load(), docker.count())
	}
	history, err := svc.GetChatHistory(100)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 0 {
		t.Fatalf("compose generation wrote chat history: %#v", history)
	}
}

func TestGenerateComposeReturns502OnUpstreamFailureWithoutLeaking(t *testing.T) {
	const secret = "sk-live-upstream-secret-marker"
	const trace = "upstream-internal-trace-marker"
	engine, _, docker := newDiagnosisEngine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		http.Error(w, fmt.Sprintf(`{"error":{"message":"invalid api key %s %s"}}`, secret, trace), http.StatusInternalServerError)
	}, "")

	rec := postComposeGenerate(engine, `{"prompt":"生成 nginx"}`)
	if rec.Code != http.StatusBadGateway || rec.Body.String() != `{"error":"agent upstream request failed"}` {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), trace) {
		t.Fatalf("upstream detail leaked: %s", rec.Body.String())
	}
	if docker.count() != 0 {
		t.Fatalf("docker calls = %d, want 0", docker.count())
	}
}

func TestGenerateComposeAllowsStrippedMultilineExistingEnv(t *testing.T) {
	reply := `{"yaml":"services:\n  web:\n    image: nginx:alpine","env":"","summary":"ok"}`

	for _, tc := range []struct {
		name        string
		existingEnv string
	}{
		{
			name:        "lf line endings",
			existingEnv: "DB_PASSWORD=\nAPI_TOKEN=\nAPP_PORT=",
		},
		{
			name:        "crlf line endings",
			existingEnv: "DB_PASSWORD=\r\nAPI_TOKEN=\r\nAPP_PORT=",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, requests := newDiagnosisLLM(t, reply)
			engine, _, _ := newDiagnosisEngine(t, handler, "")

			payload, err := json.Marshal(map[string]string{
				"prompt":       "update compose",
				"existing_env": tc.existingEnv,
			})
			if err != nil {
				t.Fatalf("marshal payload: %v", err)
			}

			rec := postComposeGenerate(engine, string(payload))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s, want 200", rec.Code, rec.Body.String())
			}
			if requests.Load() != 1 {
				t.Fatalf("llm requests = %d, want 1", requests.Load())
			}
		})
	}
}
