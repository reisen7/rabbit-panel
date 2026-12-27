package compose

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	servicecompose "rabbit-panel/service/compose"
)

func createComposeDemo(t *testing.T, engine *gin.Engine, content string) {
	t.Helper()
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/create", map[string]string{
		"name": "demo", "content": content,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
}

func TestConditionalComposeSaveRejectsStaleDraft(t *testing.T) {
	engine := newComposeTestEngine(t)
	file := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=demo", nil))
		if rec.Code != 200 {
			t.Fatalf("read: %d %s", rec.Code, rec.Body)
		}
		return rec
	}
	save := func(content, etag, path string) *http.Request {
		req := composeAuthRequest(t, http.MethodPost, path, map[string]string{"project": "demo", "content": content})
		if etag != "" {
			req.Header.Set("If-Match", etag)
		}
		return req
	}
	first := httptest.NewRecorder()
	engine.ServeHTTP(first, save("before", "", "/api/compose/save"))
	if first.Code != 200 {
		t.Fatalf("legacy save: %d", first.Code)
	}
	original := file()
	tag := original.Header().Get("ETag")
	if tag == "" || original.Body.String() != "before" {
		t.Fatal("missing original revision")
	}

	results := make(chan *httptest.ResponseRecorder, 2)
	for _, req := range []*http.Request{save("one", tag, "/api/compose/save"), save("two", tag, "/api/compose/file")} {
		go func() { rec := httptest.NewRecorder(); engine.ServeHTTP(rec, req); results <- rec }()
	}
	winner, loser := <-results, <-results
	if winner.Code != 200 {
		winner, loser = loser, winner
	}
	if winner.Code != 200 || loser.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 200/412, got %d/%d", winner.Code, loser.Code)
	}
	current := file()
	if current.Header().Get("ETag") == tag || current.Header().Get("ETag") != winner.Header().Get("ETag") {
		t.Fatal("new revision not returned")
	}
	if current.Body.String() != "one" && current.Body.String() != "two" {
		t.Fatalf("unexpected content: %s", current.Body)
	}

	// A proxy may drop the request header even when the GET returned an ETag.
	stripped := httptest.NewRecorder()
	engine.ServeHTTP(stripped, composeAuthRequest(t, http.MethodPost, "/api/compose/save", map[string]string{
		"project": "demo", "content": "overwrite", "base_revision": tag,
	}))
	if stripped.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale body revision: %d", stripped.Code)
	}

	for _, stale := range []string{"before", ""} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/save", map[string]string{
			"project": "demo", "content": "overwrite", "base_content": stale,
		}))
		if rec.Code != http.StatusPreconditionFailed {
			t.Fatalf("stale fallback %q: %d", stale, rec.Code)
		}
	}
	if file().Body.String() != current.Body.String() {
		t.Fatal("stale write changed the file")
	}

	deleted := httptest.NewRecorder()
	engine.ServeHTTP(deleted, save("resurrect", tag, "/api/compose/save?project=missing"))
	if deleted.Code != http.StatusPreconditionFailed {
		t.Fatalf("missing project was recreated: %d", deleted.Code)
	}
}

func TestComposeFileReturnsProxySafeRevisionHeader(t *testing.T) {
	engine := newComposeTestEngine(t)
	createComposeDemo(t, engine, "services: {}\n")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=demo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("read: %d %s", rec.Code, rec.Body)
	}
	etag := rec.Header().Get("ETag")
	revision := rec.Header().Get("X-Compose-Revision")
	if etag == "" || revision != etag {
		t.Fatalf("etag=%q x-compose-revision=%q", etag, revision)
	}
	if rec.Body.String() != "services: {}\n" {
		t.Fatalf("body=%q", rec.Body.String())
	}
}

func TestComposeSaveAcceptsWeakETagValidators(t *testing.T) {
	engine := newComposeTestEngine(t)
	createComposeDemo(t, engine, "before")

	read := httptest.NewRecorder()
	engine.ServeHTTP(read, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=demo", nil))
	etag := read.Header().Get("ETag")
	save := func(body map[string]string, ifMatch string) *httptest.ResponseRecorder {
		req := composeAuthRequest(t, http.MethodPost, "/api/compose/save", body)
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	savedRevision := func(t *testing.T, rec *httptest.ResponseRecorder) string {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("save: %d %s", rec.Code, rec.Body)
		}
		var payload struct {
			Status   string `json:"status"`
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode save response %q: %v", rec.Body, err)
		}
		headerRevision := rec.Header().Get("X-Compose-Revision")
		if payload.Status != "success" || payload.Revision == "" || payload.Revision != headerRevision || rec.Header().Get("ETag") != headerRevision {
			t.Fatalf("save response headers=%v body=%s", rec.Header(), rec.Body)
		}
		return payload.Revision
	}

	first := savedRevision(t, save(map[string]string{"project": "demo", "content": "after"}, "W/"+etag))
	if first == etag {
		t.Fatal("revision did not change after save")
	}

	second := savedRevision(t, save(map[string]string{"project": "demo", "content": "third", "base_revision": first}, ""))
	if second == first {
		t.Fatal("revision did not change on consecutive save")
	}

	// Lowercase weak validators and whitespace-only If-Match fallback are accepted.
	savedRevision(t, save(map[string]string{
		"project": "demo", "content": "fourth", "base_revision": "w/" + second,
	}, "   "))
}

func TestComposeSaveRejectsMalformedWeakETagValidators(t *testing.T) {
	engine := newComposeTestEngine(t)
	createComposeDemo(t, engine, "before")

	cases := []struct {
		name         string
		ifMatch      string
		baseRevision string
	}{
		{"If-Match empty weak", "W/", ""},
		{"If-Match lowercase empty weak", "w/", ""},
		{"If-Match wrong hash", `W/"bad"`, ""},
		{"If-Match wildcard", "*", ""},
		{"If-Match blank only without fallback", "   ", ""},
		{"base_revision empty weak", "", "W/"},
		{"base_revision wrong hash", "", `W/"bad"`},
		{"base_revision blank only without fallback", "", "   "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]string{"project": "demo", "content": "overwrite"}
			if tc.baseRevision != "" {
				body["base_revision"] = tc.baseRevision
			}
			req := composeAuthRequest(t, http.MethodPost, "/api/compose/save", body)
			if tc.ifMatch != "" {
				req.Header.Set("If-Match", tc.ifMatch)
			}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusPreconditionFailed {
				t.Fatalf("save: %d %s", rec.Code, rec.Body)
			}
		})
	}

	t.Run("duplicate If-Match headers with blank first and stale second", func(t *testing.T) {
		req := composeAuthRequest(t, http.MethodPost, "/api/compose/save", map[string]string{
			"project": "demo", "content": "overwrite",
		})
		req.Header.Add("If-Match", "   ")
		req.Header.Add("If-Match", `"stale"`)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusPreconditionFailed {
			t.Fatalf("duplicate headers: %d %s", rec.Code, rec.Body)
		}
	})

	t.Run("multiple distinct If-Match headers rejected", func(t *testing.T) {
		read := httptest.NewRecorder()
		engine.ServeHTTP(read, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=demo", nil))
		req := composeAuthRequest(t, http.MethodPost, "/api/compose/save", map[string]string{
			"project": "demo", "content": "overwrite",
		})
		req.Header.Add("If-Match", read.Header().Get("ETag"))
		req.Header.Add("If-Match", `"other"`)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusPreconditionFailed {
			t.Fatalf("multiple distinct headers: %d %s", rec.Code, rec.Body)
		}
	})

	read := httptest.NewRecorder()
	engine.ServeHTTP(read, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=demo", nil))
	if read.Body.String() != "before" {
		t.Fatalf("malformed validator overwrote file: %q", read.Body.String())
	}
}

func TestComposeEnvGetMissingEnvReturnsInitialRevision(t *testing.T) {
	engine := newComposeTestEngine(t)
	createComposeDemo(t, engine, "services: {}\n")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/env?project=demo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("read env: %d %s", rec.Code, rec.Body)
	}
	var payload struct {
		Content  string `json:"content"`
		Exists   bool   `json:"exists"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode env response %q: %v", rec.Body, err)
	}
	wantRevision := servicecompose.EnvFileETag("", false)
	if payload.Content != "" || payload.Exists || payload.Revision != wantRevision {
		t.Fatalf("payload=%+v, want empty content, exists=false, revision=%q", payload, wantRevision)
	}
	if rec.Header().Get("ETag") != wantRevision || rec.Header().Get("X-Compose-Revision") != wantRevision {
		t.Fatalf("revision headers=%v", rec.Header())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control=%q", cc)
	}
}

func TestComposeEnvGetMissingProjectReturns404(t *testing.T) {
	engine := newComposeTestEngine(t)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/env?project=missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing project env: %d %s", rec.Code, rec.Body)
	}
}

func TestComposeEnvGetRejectsInvalidProjectName(t *testing.T) {
	engine := newComposeTestEngine(t)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/env?project=..%2fx", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid project env: %d %s", rec.Code, rec.Body)
	}
}

func TestComposeEnvSaveEnforcesConditionalRevision(t *testing.T) {
	engine := newComposeTestEngine(t)
	createComposeDemo(t, engine, "services: {}\n")

	readEnv := func(t *testing.T) (string, bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/env?project=demo", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("read env: %d %s", rec.Code, rec.Body)
		}
		var payload struct {
			Content  string `json:"content"`
			Exists   bool   `json:"exists"`
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode env response %q: %v", rec.Body, err)
		}
		return payload.Content, payload.Exists
	}
	saveEnv := func(body map[string]any, ifMatch string) *httptest.ResponseRecorder {
		req := composeAuthRequest(t, http.MethodPost, "/api/compose/env", body)
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	expectSaved := func(t *testing.T, rec *httptest.ResponseRecorder, content string) string {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("save env: %d %s", rec.Code, rec.Body)
		}
		var payload struct {
			Status   string `json:"status"`
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode save env response %q: %v", rec.Body, err)
		}
		want := servicecompose.FileETag(content)
		if payload.Status != "success" || payload.Revision != want {
			t.Fatalf("payload=%+v, want success/%q", payload, want)
		}
		if rec.Header().Get("ETag") != want || rec.Header().Get("X-Compose-Revision") != want {
			t.Fatalf("revision headers=%v", rec.Header())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
			t.Fatalf("Cache-Control=%q", cc)
		}
		return payload.Revision
	}

	// Initial creation uses EnvFileETag("", false) as the revision of a missing .env.
	initialTag := servicecompose.EnvFileETag("", false)
	first := expectSaved(t, saveEnv(map[string]any{
		"project": "demo", "content": "A=1\n",
	}, initialTag), "A=1\n")
	if content, exists := readEnv(t); !exists || content != "A=1\n" {
		t.Fatalf("env after create content=%q exists=%v", content, exists)
	}

	// Stale If-Match (including the old initial tag) is rejected with 412.
	stale := saveEnv(map[string]any{"project": "demo", "content": "stale\n"}, initialTag)
	if stale.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match: %d %s", stale.Code, stale.Body)
	}
	if content, _ := readEnv(t); content != "A=1\n" {
		t.Fatalf("stale save changed env to %q", content)
	}

	// Weak proxy ETag is accepted.
	expectSaved(t, saveEnv(map[string]any{
		"project": "demo", "content": "B=2\n",
	}, "W/"+first), "B=2\n")

	// base_revision fallback works when proxies strip If-Match.
	secondTag := servicecompose.FileETag("B=2\n")
	expectSaved(t, saveEnv(map[string]any{
		"project": "demo", "content": "C=3\n", "base_revision": secondTag,
	}, ""), "C=3\n")

	// base_content fallback works as well.
	expectSaved(t, saveEnv(map[string]any{
		"project": "demo", "content": "D=4\n", "base_content": "C=3\n",
	}, ""), "D=4\n")

	// Invalid / blank / duplicate preconditions fail closed with 412.
	currentTag := servicecompose.FileETag("D=4\n")
	for _, tc := range []struct {
		name    string
		ifMatch string
		body    map[string]any
	}{
		{"blank If-Match", "   ", map[string]any{"project": "demo", "content": "x"}},
		{"empty weak If-Match", "W/", map[string]any{"project": "demo", "content": "x"}},
		{"wrong If-Match", `W/"bad"`, map[string]any{"project": "demo", "content": "x"}},
		{"stale base_revision", "", map[string]any{"project": "demo", "content": "x", "base_revision": initialTag}},
		{"blank base_revision", "", map[string]any{"project": "demo", "content": "x", "base_revision": "   "}},
		{"stale base_content", "", map[string]any{"project": "demo", "content": "x", "base_content": "old"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := saveEnv(tc.body, tc.ifMatch)
			if rec.Code != http.StatusPreconditionFailed {
				t.Fatalf("code=%d body=%s, want 412", rec.Code, rec.Body)
			}
		})
	}

	t.Run("duplicate If-Match headers rejected", func(t *testing.T) {
		req := composeAuthRequest(t, http.MethodPost, "/api/compose/env", map[string]any{
			"project": "demo", "content": "x",
		})
		req.Header.Add("If-Match", currentTag)
		req.Header.Add("If-Match", `"other"`)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusPreconditionFailed {
			t.Fatalf("code=%d body=%s, want 412", rec.Code, rec.Body)
		}
	})
	if content, _ := readEnv(t); content != "D=4\n" {
		t.Fatalf("failed preconditions changed env to %q", content)
	}

	t.Run("invalid project name rejected", func(t *testing.T) {
		rec := saveEnv(map[string]any{"project": "../evil", "content": "x"}, currentTag)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code=%d body=%s, want 400", rec.Code, rec.Body)
		}
	})
}
