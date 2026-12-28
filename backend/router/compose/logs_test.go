package compose

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComposeLogsStreamsSSEDataAndForwardsOptions(t *testing.T) {
	var gotArgs []string
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		gotArgs = append([]string(nil), args...)
		fmt.Fprintln(output, "line one")
		fmt.Fprintln(output, "line two")
		return nil
	}
	engine, _ := newComposeActionTestEngine(t, runner)
	createComposeDemo(t, engine, "services: {}\n")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet,
		"/api/compose/logs?project=demo&service=web&tail=50&follow=false&timestamps=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}
	if h := rec.Header().Get("X-Log-Timestamps"); h != "true" {
		t.Fatalf("X-Log-Timestamps = %q, want true", h)
	}
	body := rec.Body.String()
	for _, marker := range []string{"data: line one\n\n", "data: line two\n\n"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("body missing %q:\n%s", marker, body)
		}
	}
	wantArgs := []string{"compose", "-f", "docker-compose.yml", "logs", "--tail", "50", "-t", "web"}
	if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
	}
}

func TestComposeLogsDefaultsToFollowAndTimestamps(t *testing.T) {
	var gotArgs []string
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		gotArgs = append([]string(nil), args...)
		return nil
	}
	engine, _ := newComposeActionTestEngine(t, runner)
	createComposeDemo(t, engine, "services: {}\n")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/logs?project=demo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if h := rec.Header().Get("X-Log-Timestamps"); h != "true" {
		t.Fatalf("X-Log-Timestamps = %q, want true", h)
	}
	wantArgs := []string{"compose", "-f", "docker-compose.yml", "logs", "--tail", "200", "-f", "-t"}
	if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet,
		"/api/compose/logs?project=demo&timestamps=false", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if h := rec.Header().Get("X-Log-Timestamps"); h != "false" {
		t.Fatalf("X-Log-Timestamps = %q, want false", h)
	}
}

func TestComposeLogsRejectsInvalidInputs(t *testing.T) {
	runnerCalled := false
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		runnerCalled = true
		return nil
	}
	engine, _ := newComposeActionTestEngine(t, runner)
	createComposeDemo(t, engine, "services: {}\n")

	cases := []struct {
		name string
		path string
		want int
	}{
		{"invalid project", "/api/compose/logs?project=..%2fx", http.StatusBadRequest},
		{"invalid tail zero", "/api/compose/logs?project=demo&tail=0", http.StatusBadRequest},
		{"invalid tail flag", "/api/compose/logs?project=demo&tail=-f", http.StatusBadRequest},
		{"invalid tail too large", "/api/compose/logs?project=demo&tail=10001", http.StatusBadRequest},
		{"invalid timestamps", "/api/compose/logs?project=demo&timestamps=maybe", http.StatusBadRequest},
		{"invalid service flag", "/api/compose/logs?project=demo&service=-f", http.StatusBadRequest},
		{"missing project", "/api/compose/logs?project=missing", http.StatusNotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, tc.path, nil))
			if rec.Code != tc.want {
				t.Fatalf("code = %d, want %d; body = %s", rec.Code, tc.want, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "event-stream") {
				t.Fatalf("rejection must not use SSE content-type, got %q", ct)
			}
		})
	}
	if runnerCalled {
		t.Fatal("command runner invoked for rejected requests")
	}
}
