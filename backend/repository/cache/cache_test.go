package cache

import (
	"fmt"
	"sync"
	"testing"

	containermodel "rabbit-panel/model/container"
	dockermodel "rabbit-panel/model/docker"
)

func TestCacheRepositoryEmptySliceHitsAndClones(t *testing.T) {
	cache := New()

	// 空容器/镜像列表也应命中缓存，避免空主机每次穿透 Docker API
	cache.SetContainers([]containermodel.ContainerInfo{})
	gotC, _, hit := cache.GetContainers()
	if !hit || len(gotC) != 0 {
		t.Fatalf("expected cache hit for empty container slice, hit=%v len=%d", hit, len(gotC))
	}

	cache.SetImages([]dockermodel.ImageInfo{})
	gotI, _, hit := cache.GetImages()
	if !hit || len(gotI) != 0 {
		t.Fatalf("expected cache hit for empty image slice, hit=%v len=%d", hit, len(gotI))
	}

	// 调用方修改返回切片不得污染内部缓存
	cache.SetContainers([]containermodel.ContainerInfo{{ID: "abc", Name: "web"}})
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
				cache.SetContainers([]containermodel.ContainerInfo{{ID: fmt.Sprintf("c-%d-%d", id, j)}})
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
