package compose

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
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
