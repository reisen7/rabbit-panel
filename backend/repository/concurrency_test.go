package repository

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"rabbit-panel/model"
)

func TestFileRepositoryRegistriesConcurrentReadWrite(t *testing.T) {
	dir := t.TempDir()
	repo := &FileRepository{
		composeBaseDir: filepath.Join(dir, "compose"),
		registriesFile: filepath.Join(dir, "registries.json"),
		updateFile:     filepath.Join(dir, "system_update.json"),
	}

	if err := repo.SaveRegistries(map[string]*RegistryRecord{
		"https://registry.example.com": {ID: "1", URL: "https://registry.example.com", Username: "u", Password: "p"},
	}); err != nil {
		t.Fatalf("seed SaveRegistries: %v", err)
	}

	var wg sync.WaitGroup
	// 并发读者修改返回的 map 不得影响内部缓存，也不得与并发写触发 concurrent map read/write panic
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				m, err := repo.LoadRegistries()
				if err != nil {
					t.Errorf("LoadRegistries failed: %v", err)
					return
				}
				for _, rec := range m {
					rec.Password = "mutated-by-reader"
				}
				m[fmt.Sprintf("reader-%d-%d", id, j)] = &RegistryRecord{URL: "x"}
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				key := fmt.Sprintf("https://reg-%d-%d.example.com", id, j)
				if err := repo.SaveRegistries(map[string]*RegistryRecord{
					key: {ID: key, URL: key, Username: "u", Password: "secret"},
				}); err != nil {
					t.Errorf("SaveRegistries failed: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestFileRepositoryUpdateSettingsColdLoadReturnsCopy(t *testing.T) {
	dir := t.TempDir()
	repo := &FileRepository{
		composeBaseDir: filepath.Join(dir, "compose"),
		registriesFile: filepath.Join(dir, "registries.json"),
		updateFile:     filepath.Join(dir, "system_update.json"),
	}

	if err := repo.SaveUpdateSettings(&UpdateSettingsRecord{IgnoredVersion: "v1.0.0"}); err != nil {
		t.Fatalf("SaveUpdateSettings: %v", err)
	}

	// 新实例模拟冷加载
	coldRepo := &FileRepository{
		composeBaseDir: filepath.Join(dir, "compose"),
		registriesFile: filepath.Join(dir, "registries.json"),
		updateFile:     filepath.Join(dir, "system_update.json"),
	}
	first, err := coldRepo.LoadUpdateSettings()
	if err != nil {
		t.Fatalf("cold LoadUpdateSettings: %v", err)
	}
	first.IgnoredVersion = "tampered"

	second, err := coldRepo.LoadUpdateSettings()
	if err != nil {
		t.Fatalf("second LoadUpdateSettings: %v", err)
	}
	if second.IgnoredVersion != "v1.0.0" {
		t.Fatalf("cold load returned aliased internal pointer: got %q", second.IgnoredVersion)
	}
}

func TestCacheRepositoryEmptySliceHitsAndClones(t *testing.T) {
	cache := NewCacheRepository()

	// 空容器/镜像列表也应命中缓存，避免空主机每次穿透 Docker API
	cache.SetContainers([]model.ContainerInfo{})
	gotC, _, hit := cache.GetContainers()
	if !hit || len(gotC) != 0 {
		t.Fatalf("expected cache hit for empty container slice, hit=%v len=%d", hit, len(gotC))
	}

	cache.SetImages([]model.ImageInfo{})
	gotI, _, hit := cache.GetImages()
	if !hit || len(gotI) != 0 {
		t.Fatalf("expected cache hit for empty image slice, hit=%v len=%d", hit, len(gotI))
	}

	// 调用方修改返回切片不得污染内部缓存
	cache.SetContainers([]model.ContainerInfo{{ID: "abc", Name: "web"}})
	slice1, _, hit := cache.GetContainers()
	if !hit || len(slice1) != 1 {
		t.Fatalf("expected hit with 1 container")
	}
	slice1[0].Name = "mutated"

	slice2, _, hit := cache.GetContainers()
	if !hit || slice2[0].Name != "web" {
		t.Fatalf("cache slice was mutated by caller: got %q", slice2[0].Name)
	}

	// 并发读写测试
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				cache.SetContainers([]model.ContainerInfo{{ID: fmt.Sprintf("c-%d-%d", id, j)}})
				if s, _, ok := cache.GetContainers(); ok && len(s) > 0 {
					s[0].Name = "x"
				}
				if j%10 == 0 {
					cache.InvalidateContainers()
				}
			}
		}(i)
	}
	wg.Wait()
}
