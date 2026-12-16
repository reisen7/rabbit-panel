package update

import (
	"fmt"
	"sync"
	"testing"

	filerepo "rabbit-panel/repository/file"
)

func TestUpdateServiceConcurrentStateMutations(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("RABBIT_UPDATE_DIR", dir)

	fileRepo := filerepo.New()
	svc := New(fileRepo, BuildInfo{Version: "v2.3.7"}, "")

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = svc.IgnoreVersion(fmt.Sprintf("v2.4.%d", j))
				svc.updateStatus("idle", "")
				if _, err := svc.GetTaskStatus(); err != nil {
					t.Errorf("GetTaskStatus failed: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}
