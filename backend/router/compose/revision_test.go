package compose

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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
