package repository

import (
	"sync"
	"time"

	"rabbit-panel/model"
)

// ICacheRepository 内存缓存接口
type ICacheRepository interface {
	// Container cache
	GetContainers() ([]model.ContainerInfo, time.Time, bool)
	SetContainers([]model.ContainerInfo)
	InvalidateContainers()

	// Image cache
	GetImages() ([]model.ImageInfo, time.Time, bool)
	SetImages([]model.ImageInfo)
	InvalidateImages()

	// CPU stats cache
	GetCPUUsage() (float64, time.Time, bool)
	SetCPUUsage(float64, []uint64)
}

// CacheRepository 内存缓存实现
type CacheRepository struct {
	containersCache struct {
		sync.RWMutex
		data      []model.ContainerInfo
		lastFetch time.Time
	}
	imagesCache struct {
		sync.RWMutex
		data      []model.ImageInfo
		lastFetch time.Time
	}
	cpuStatsCache struct {
		sync.RWMutex
		lastCPU  []uint64
		lastTime time.Time
		cpuUsage float64
	}
	cacheTTL time.Duration
}

// NewCacheRepository 创建缓存仓库
func NewCacheRepository() *CacheRepository {
	return &CacheRepository{cacheTTL: 2 * time.Second}
}

// === Container Cache ===

func cloneContainers(src []model.ContainerInfo) []model.ContainerInfo {
	if src == nil {
		return []model.ContainerInfo{}
	}
	dst := make([]model.ContainerInfo, len(src))
	copy(dst, src)
	return dst
}

func cloneImages(src []model.ImageInfo) []model.ImageInfo {
	if src == nil {
		return []model.ImageInfo{}
	}
	dst := make([]model.ImageInfo, len(src))
	copy(dst, src)
	return dst
}

// GetContainers 获取容器缓存（返回副本，且空列表同样可命中缓存避免穿透）
func (r *CacheRepository) GetContainers() ([]model.ContainerInfo, time.Time, bool) {
	r.containersCache.RLock()
	defer r.containersCache.RUnlock()
	if !r.containersCache.lastFetch.IsZero() && time.Since(r.containersCache.lastFetch) < r.cacheTTL {
		return cloneContainers(r.containersCache.data), r.containersCache.lastFetch, true
	}
	return nil, time.Time{}, false
}

// SetContainers 设置容器缓存
func (r *CacheRepository) SetContainers(containers []model.ContainerInfo) {
	copied := cloneContainers(containers)
	r.containersCache.Lock()
	r.containersCache.data = copied
	r.containersCache.lastFetch = time.Now()
	r.containersCache.Unlock()
}

// InvalidateContainers 使容器缓存失效
func (r *CacheRepository) InvalidateContainers() {
	r.containersCache.Lock()
	r.containersCache.lastFetch = time.Time{}
	r.containersCache.Unlock()
}

// === Image Cache ===

// GetImages 获取镜像缓存（返回副本，且空列表同样可命中缓存避免穿透）
func (r *CacheRepository) GetImages() ([]model.ImageInfo, time.Time, bool) {
	r.imagesCache.RLock()
	defer r.imagesCache.RUnlock()
	// Images cache TTL is longer (4s)
	if !r.imagesCache.lastFetch.IsZero() && time.Since(r.imagesCache.lastFetch) < 4*time.Second {
		return cloneImages(r.imagesCache.data), r.imagesCache.lastFetch, true
	}
	return nil, time.Time{}, false
}

// SetImages 设置镜像缓存
func (r *CacheRepository) SetImages(images []model.ImageInfo) {
	copied := cloneImages(images)
	r.imagesCache.Lock()
	r.imagesCache.data = copied
	r.imagesCache.lastFetch = time.Now()
	r.imagesCache.Unlock()
}

// InvalidateImages 使镜像缓存失效
func (r *CacheRepository) InvalidateImages() {
	r.imagesCache.Lock()
	r.imagesCache.lastFetch = time.Time{}
	r.imagesCache.Unlock()
}

// === CPU Stats Cache ===

// GetCPUUsage 获取 CPU 使用率缓存
func (r *CacheRepository) GetCPUUsage() (float64, time.Time, bool) {
	r.cpuStatsCache.RLock()
	defer r.cpuStatsCache.RUnlock()
	if !r.cpuStatsCache.lastTime.IsZero() && time.Since(r.cpuStatsCache.lastTime) < 2*time.Second && len(r.cpuStatsCache.lastCPU) > 0 {
		return r.cpuStatsCache.cpuUsage, r.cpuStatsCache.lastTime, true
	}
	return 0, time.Time{}, false
}

// SetCPUUsage 设置 CPU 使用率缓存
func (r *CacheRepository) SetCPUUsage(usage float64, lastCPU []uint64) {
	copied := append([]uint64(nil), lastCPU...)
	r.cpuStatsCache.Lock()
	r.cpuStatsCache.cpuUsage = usage
	r.cpuStatsCache.lastCPU = copied
	r.cpuStatsCache.lastTime = time.Now()
	r.cpuStatsCache.Unlock()
}