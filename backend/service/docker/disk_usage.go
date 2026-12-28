package docker

import (
	"context"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
)

// GetDiskUsage fetches Docker disk usage and summarizes it by category.
func GetDiskUsage(ctx context.Context, repo dockerrepo.Repository) (model.DiskUsageSummary, error) {
	usage, err := repo.DiskUsage(ctx, types.DiskUsageOptions{})
	if err != nil {
		return model.DiskUsageSummary{}, err
	}
	return SummarizeDiskUsage(usage), nil
}

// SummarizeDiskUsage converts raw Docker disk usage into per-category totals.
func SummarizeDiskUsage(usage types.DiskUsage) model.DiskUsageSummary {
	images := summarizeImages(usage.Images, usage.LayersSize)
	containers := summarizeContainers(usage.Containers)
	volumes := summarizeVolumes(usage.Volumes)
	buildCache := summarizeBuildCache(usage.BuildCache)

	return model.DiskUsageSummary{
		Images:          images,
		Containers:      containers,
		Volumes:         volumes,
		BuildCache:      buildCache,
		TotalSize:       images.TotalSize + containers.TotalSize + volumes.TotalSize + buildCache.TotalSize,
		ReclaimableSize: images.ReclaimableSize + containers.ReclaimableSize + volumes.ReclaimableSize + buildCache.ReclaimableSize,
	}
}

func positiveOrZero(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func summarizeImages(images []*image.Summary, layersSize int64) model.DiskUsageCategory {
	category := model.DiskUsageCategory{Count: len(images)}
	var uniqueLayersSize, maxSharedSize int64
	var unusedCount int
	var activeGrossSum, unusedUniqueSum int64
	for _, img := range images {
		if img == nil {
			continue
		}
		if img.Containers > 0 {
			category.ActiveCount++
		}
		size := positiveOrZero(img.Size)
		shared := positiveOrZero(img.SharedSize)
		unique := size - shared
		if unique < 0 {
			unique = 0
		}
		uniqueLayersSize += unique
		if shared > maxSharedSize {
			maxSharedSize = shared
		}
		if img.Containers > 0 {
			activeGrossSum += size
		}
		if img.Containers == 0 {
			unusedCount++
			unusedUniqueSum += unique
		}
	}
	if layersSize > 0 {
		category.TotalSize = layersSize
	} else {
		category.TotalSize = uniqueLayersSize + maxSharedSize
		if category.TotalSize < 0 {
			category.TotalSize = 0
		}
	}
	if unusedCount == 0 {
		category.ReclaimableSize = 0
		return category
	}
	if category.ActiveCount == 0 {
		category.ReclaimableSize = category.TotalSize
		return category
	}
	category.ReclaimableSize = unusedUniqueSum
	if layersSize > 0 {
		// With real layer totals, everything not held by active images is
		// guaranteed reclaimable even when unused images share layers.
		guaranteedReclaimable := category.TotalSize - activeGrossSum
		if guaranteedReclaimable > category.ReclaimableSize {
			category.ReclaimableSize = guaranteedReclaimable
		}
	}
	if category.ReclaimableSize > category.TotalSize {
		category.ReclaimableSize = category.TotalSize
	}
	if category.ReclaimableSize < 0 {
		category.ReclaimableSize = 0
	}
	return category
}

func summarizeContainers(containers []*types.Container) model.DiskUsageCategory {
	category := model.DiskUsageCategory{Count: len(containers)}
	for _, c := range containers {
		if c == nil {
			continue
		}
		if c.State == "running" {
			category.ActiveCount++
		}
		size := positiveOrZero(c.SizeRw)
		category.TotalSize += size
		if c.State != "running" {
			category.ReclaimableSize += size
		}
	}
	return category
}

func summarizeVolumes(volumes []*volume.Volume) model.DiskUsageCategory {
	category := model.DiskUsageCategory{Count: len(volumes)}
	for _, v := range volumes {
		if v == nil || v.UsageData == nil {
			continue
		}
		if v.UsageData.RefCount > 0 {
			category.ActiveCount++
		}
		if v.UsageData.Size > 0 {
			category.TotalSize += v.UsageData.Size
			if v.UsageData.RefCount == 0 {
				category.ReclaimableSize += v.UsageData.Size
			}
		}
	}
	return category
}

func summarizeBuildCache(entries []*types.BuildCache) model.DiskUsageCategory {
	category := model.DiskUsageCategory{Count: len(entries)}
	for _, bc := range entries {
		if bc == nil {
			continue
		}
		if bc.InUse {
			category.ActiveCount++
		}
		if bc.Size > 0 {
			category.TotalSize += bc.Size
			if !bc.InUse {
				category.ReclaimableSize += bc.Size
			}
		}
	}
	return category
}

// PruneBuildCache removes Docker build cache entries and normalizes the report.
func PruneBuildCache(ctx context.Context, repo dockerrepo.Repository, all bool) (*model.BuildCachePruneReport, error) {
	report, err := repo.BuildCachePrune(ctx, types.BuildCachePruneOptions{All: all})
	if err != nil {
		return nil, err
	}
	if report == nil {
		return &model.BuildCachePruneReport{CachesDeleted: []string{}}, nil
	}
	deleted := report.CachesDeleted
	if deleted == nil {
		deleted = []string{}
	}
	return &model.BuildCachePruneReport{
		CachesDeleted:  deleted,
		SpaceReclaimed: report.SpaceReclaimed,
	}, nil
}
