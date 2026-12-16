package docker

import (
	"fmt"
	"sync"
	"testing"

	filerepo "rabbit-panel/repository/file"
)

func TestRegistryServiceConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)

	fileRepo := filerepo.New()
	svc := NewRegistryService(fileRepo)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				url := fmt.Sprintf("registry-%d-%d.example.com", id, j)
				_ = svc.SaveRegistry(&filerepo.RegistryRecord{
					Name:     url,
					URL:      url,
					Username: "admin",
					Password: "secret",
				}, "")
				_ = svc.PullOptions(url + "/app:latest")
				if j%3 == 0 {
					_ = svc.DeleteRegistry(url)
				}
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				if _, err := svc.ListRegistries(); err != nil {
					t.Errorf("ListRegistries failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
