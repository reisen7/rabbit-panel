package node

import "testing"

func TestScheduleRequestsFollowTargetNode(t *testing.T) {
	for _, path := range []string{"/api/schedules", "/api/schedules/preview", "/api/schedules/2", "/api/schedules/2/run", "/api/schedules/2/history"} {
		if !isNodeProxyPath(path) {
			t.Errorf("expected node routing for %s", path)
		}
	}
	if isNodeProxyPath("/api/schedules-other") {
		t.Error("unrelated route must stay local")
	}
}
