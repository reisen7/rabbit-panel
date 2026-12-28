package docker

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
)

type diskUsageFakeRepository struct {
	dockerrepo.Repository

	usage       types.DiskUsage
	diskErr     error
	diskCalled  bool
	pruneOpts   *types.BuildCachePruneOptions
	pruneReport *types.BuildCachePruneReport
	pruneErr    error
}

func (r *diskUsageFakeRepository) DiskUsage(_ context.Context, opts types.DiskUsageOptions) (types.DiskUsage, error) {
	r.diskCalled = true
	return r.usage, r.diskErr
}

func (r *diskUsageFakeRepository) BuildCachePrune(_ context.Context, opts types.BuildCachePruneOptions) (*types.BuildCachePruneReport, error) {
	r.pruneOpts = &opts
	if r.pruneErr != nil {
		return nil, r.pruneErr
	}
	return r.pruneReport, nil
}

func TestSummarizeDiskUsageAggregatesCategoriesAndSkipsNilUsageData(t *testing.T) {
	usage := types.DiskUsage{
		Images: []*image.Summary{
			{Containers: 1, Size: 1000, SharedSize: 200},
			{Containers: 0, Size: 600, SharedSize: 100},
			{Containers: 0, Size: 100, SharedSize: 250},
			{Containers: -1, Size: -50, SharedSize: 10},
		},
		Containers: []*types.Container{
			{State: "running", SizeRw: 300},
			{State: "exited", SizeRw: 120},
			{State: "created", SizeRw: -10},
		},
		Volumes: []*volume.Volume{
			{UsageData: &volume.UsageData{RefCount: 1, Size: 500}},
			{UsageData: &volume.UsageData{RefCount: 0, Size: 250}},
			{UsageData: &volume.UsageData{RefCount: 0, Size: -5}},
			{UsageData: nil},
			nil,
		},
		BuildCache: []*types.BuildCache{
			{InUse: true, Size: 100},
			{InUse: false, Size: 50},
			{InUse: false, Size: -20},
			nil,
		},
	}

	got := SummarizeDiskUsage(usage)

	wantImages := model.DiskUsageCategory{Count: 4, ActiveCount: 1, TotalSize: 1550, ReclaimableSize: 500}
	wantContainers := model.DiskUsageCategory{Count: 3, ActiveCount: 1, TotalSize: 420, ReclaimableSize: 120}
	wantVolumes := model.DiskUsageCategory{Count: 5, ActiveCount: 1, TotalSize: 750, ReclaimableSize: 250}
	wantBuildCache := model.DiskUsageCategory{Count: 4, ActiveCount: 1, TotalSize: 150, ReclaimableSize: 50}
	if got.Images != wantImages || got.Containers != wantContainers || got.Volumes != wantVolumes || got.BuildCache != wantBuildCache {
		t.Fatalf("unexpected categories: %+v", got)
	}
	if got.TotalSize != 2870 || got.ReclaimableSize != 920 {
		t.Fatalf("totals = %d/%d; want 2870/920", got.TotalSize, got.ReclaimableSize)
	}
}

func TestSummarizeDiskUsageEmptyAndBoundaryInputs(t *testing.T) {
	got := SummarizeDiskUsage(types.DiskUsage{})
	if got.TotalSize != 0 || got.ReclaimableSize != 0 || got.Images.Count != 0 || got.BuildCache.Count != 0 {
		t.Fatalf("empty usage not zeroed: %+v", got)
	}

	sharedClamp := SummarizeDiskUsage(types.DiskUsage{
		Images: []*image.Summary{
			{Containers: 0, Size: 100, SharedSize: -50},
			{Containers: 0, Size: 80, SharedSize: 500},
		},
	})
	if sharedClamp.Images.TotalSize != 600 || sharedClamp.Images.ReclaimableSize != 600 {
		t.Fatalf("shared size handling: %+v", sharedClamp.Images)
	}
}

func TestSummarizeDiskUsageUsesDeduplicatedLayersSize(t *testing.T) {
	const mib int64 = 1024 * 1024
	const layersSize = 1148 * mib
	images := func(firstContainers, secondContainers int64) []*image.Summary {
		return []*image.Summary{
			{Containers: firstContainers, Size: 1024 * mib, SharedSize: 900 * mib},
			{Containers: secondContainers, Size: 1024 * mib, SharedSize: 900 * mib},
		}
	}
	cases := []struct {
		name           string
		containers     [2]int64
		reclaimableMiB int64
	}{
		{name: "both active", containers: [2]int64{1, 1}, reclaimableMiB: 0},
		{name: "both unused", containers: [2]int64{0, 0}, reclaimableMiB: 1148},
		{name: "one active one unused", containers: [2]int64{1, 0}, reclaimableMiB: 124},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SummarizeDiskUsage(types.DiskUsage{
				Images:     images(tc.containers[0], tc.containers[1]),
				LayersSize: layersSize,
			})
			if got.Images.TotalSize != layersSize {
				t.Errorf("totalSize = %d; want %d", got.Images.TotalSize, layersSize)
			}
			wantReclaimable := tc.reclaimableMiB * mib
			if got.Images.ReclaimableSize != wantReclaimable {
				t.Errorf("reclaimableSize = %d; want %d", got.Images.ReclaimableSize, wantReclaimable)
			}
		})
	}
}

func TestSummarizeDiskUsageMixedImageReclaimableSpace(t *testing.T) {
	const mib int64 = 1024 * 1024
	cases := []struct {
		name               string
		images             []*image.Summary
		layersSize         int64
		wantReclaimableMiB int64
	}{
		{
			name: "unused shared images plus unrelated active image",
			images: []*image.Summary{
				{Containers: 0, Size: 1024 * mib, SharedSize: 900 * mib},
				{Containers: 0, Size: 1024 * mib, SharedSize: 900 * mib},
				{Containers: 1, Size: 100 * mib, SharedSize: 0},
			},
			layersSize:         1248 * mib,
			wantReclaimableMiB: 1148,
		},
		{
			name: "active and unused images sharing the same layers",
			images: []*image.Summary{
				{Containers: 1, Size: 1024 * mib, SharedSize: 900 * mib},
				{Containers: 1, Size: 1024 * mib, SharedSize: 900 * mib},
				{Containers: 0, Size: 1024 * mib, SharedSize: 900 * mib},
			},
			layersSize:         1272 * mib,
			wantReclaimableMiB: 124,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SummarizeDiskUsage(types.DiskUsage{
				Images:     tc.images,
				LayersSize: tc.layersSize,
			})
			if got.Images.TotalSize != tc.layersSize {
				t.Errorf("totalSize = %d; want %d", got.Images.TotalSize, tc.layersSize)
			}
			wantReclaimable := tc.wantReclaimableMiB * mib
			if got.Images.ReclaimableSize != wantReclaimable {
				t.Errorf("reclaimableSize = %d; want %d", got.Images.ReclaimableSize, wantReclaimable)
			}
		})
	}
}

func TestGetDiskUsageSummarizesRepositoryResponseAndPropagatesErrors(t *testing.T) {
	repo := &diskUsageFakeRepository{usage: types.DiskUsage{
		Containers: []*types.Container{{State: "running", SizeRw: 64}},
	}}
	got, err := GetDiskUsage(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if !repo.diskCalled || got.Containers.TotalSize != 64 || got.TotalSize != 64 {
		t.Fatalf("got=%+v called=%v", got, repo.diskCalled)
	}

	cause := errors.New("daemon unavailable")
	if _, err := GetDiskUsage(context.Background(), &diskUsageFakeRepository{diskErr: cause}); !errors.Is(err, cause) {
		t.Fatalf("lost error: %v", err)
	}
}

func TestPruneBuildCacheNormalizesReportAndPassesAllFlag(t *testing.T) {
	repo := &diskUsageFakeRepository{pruneReport: &types.BuildCachePruneReport{
		CachesDeleted:  []string{"cache-1"},
		SpaceReclaimed: 4096,
	}}
	report, err := PruneBuildCache(context.Background(), repo, true)
	if err != nil {
		t.Fatal(err)
	}
	if repo.pruneOpts == nil || !repo.pruneOpts.All {
		t.Fatalf("expected all=true, got %+v", repo.pruneOpts)
	}
	if len(report.CachesDeleted) != 1 || report.CachesDeleted[0] != "cache-1" || report.SpaceReclaimed != 4096 {
		t.Fatalf("unexpected report: %+v", report)
	}

	repo = &diskUsageFakeRepository{pruneReport: &types.BuildCachePruneReport{CachesDeleted: nil}}
	report, err = PruneBuildCache(context.Background(), repo, false)
	if err != nil {
		t.Fatal(err)
	}
	if repo.pruneOpts.All {
		t.Fatal("expected all=false")
	}
	if report.CachesDeleted == nil || len(report.CachesDeleted) != 0 {
		t.Fatalf("nil CachesDeleted not normalized: %#v", report.CachesDeleted)
	}

	repo = &diskUsageFakeRepository{pruneReport: nil}
	report, err = PruneBuildCache(context.Background(), repo, false)
	if err != nil || report == nil || report.CachesDeleted == nil {
		t.Fatalf("nil report handling: report=%+v err=%v", report, err)
	}

	cause := errors.New("prune failed")
	if _, err := PruneBuildCache(context.Background(), &diskUsageFakeRepository{pruneErr: cause}, false); !errors.Is(err, cause) {
		t.Fatalf("lost error: %v", err)
	}
}
