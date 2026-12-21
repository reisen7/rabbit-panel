package update

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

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

func TestApplyPreparedUpdateRejectsActiveTaskAndConcurrentCalls(t *testing.T) {
	for _, status := range []string{"running", "applying"} {
		t.Run(status, func(t *testing.T) {
			svc := isolatedUpdateService(t, "binary", "v2.3.10")
			svc.stateMu.Lock()
			var err error
			if status == "running" {
				err = svc.beginDownloadLocked(&binaryDownload{})
			} else {
				err = svc.writeRuntimeUpdateState(runtimeUpdateState{Status: status, OwnerPID: os.Getpid(), LastUpdateTime: time.Now().Format(time.RFC3339)})
			}
			svc.stateMu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := svc.ApplyPreparedUpdate(); !errors.Is(err, errUpdateTaskActive) {
						t.Errorf("ApplyPreparedUpdate=%v", err)
					}
				}()
			}
			wg.Wait()
			if st, ok := svc.readRuntimeUpdateState(); !ok || st.Status != status {
				t.Fatalf("active state changed: %+v %t", st, ok)
			}
		})
	}
	svc := isolatedUpdateService(t, "binary", "v2.3.10")
	svc.mu.Lock()
	defer svc.mu.Unlock()
	complete := make(chan error, 1)
	go func() { complete <- svc.ApplyPreparedUpdate() }()
	select {
	case err := <-complete:
		if !errors.Is(err, errUpdateTaskActive) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent apply blocked instead of rejecting")
	}
}
