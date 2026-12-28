package docker

// DiskUsageCategory aggregates one Docker resource category's disk footprint.
type DiskUsageCategory struct {
	Count           int   `json:"count"`
	ActiveCount     int   `json:"activeCount"`
	TotalSize       int64 `json:"totalSize"`
	ReclaimableSize int64 `json:"reclaimableSize"`
}

// DiskUsageSummary aggregates Docker disk usage across resource categories.
type DiskUsageSummary struct {
	Images          DiskUsageCategory `json:"images"`
	Containers      DiskUsageCategory `json:"containers"`
	Volumes         DiskUsageCategory `json:"volumes"`
	BuildCache      DiskUsageCategory `json:"buildCache"`
	TotalSize       int64             `json:"totalSize"`
	ReclaimableSize int64             `json:"reclaimableSize"`
}

// BuildCachePruneRequest is the optional body for POST /api/docker/build-cache/prune.
type BuildCachePruneRequest struct {
	All bool `json:"all"`
}

// BuildCachePruneReport reports build cache entries removed by prune.
type BuildCachePruneReport struct {
	CachesDeleted  []string `json:"cachesDeleted"`
	SpaceReclaimed uint64   `json:"spaceReclaimed"`
}
