package stream

import (
	"net/http/httptest"
	"testing"
)

func TestSetSSEHeadersSetsEventStreamHeaders(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")

	SetSSEHeaders(w)

	for name, want := range map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-cache",
		"Connection":        "keep-alive",
		"X-Accel-Buffering": "no",
	} {
		values := w.Header().Values(name)
		if len(values) != 1 || values[0] != want {
			t.Errorf("%s = %q, want one value %q", name, values, want)
		}
	}
}
