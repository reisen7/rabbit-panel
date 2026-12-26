package docker

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/volume"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
)

type volumeFakeRepository struct {
	dockerrepo.Repository

	listResp      volume.ListResponse
	listErr       error
	listOpts      *volume.ListOptions
	containers    []types.Container
	containerErr  error
	containerOpts *container.ListOptions
	createOpts    *volume.CreateOptions
	createErr     error
	removeName    string
	removeForce   bool
	removeErr     error
	pruneFilters  filters.Args
	pruneReport   types.VolumesPruneReport
	pruneErr      error
	pruneCalled   bool
}

func (r *volumeFakeRepository) VolumeList(_ context.Context, opts volume.ListOptions) (volume.ListResponse, error) {
	r.listOpts = &opts
	return r.listResp, r.listErr
}

func (r *volumeFakeRepository) ContainerList(_ context.Context, opts container.ListOptions) ([]types.Container, error) {
	r.containerOpts = &opts
	return r.containers, r.containerErr
}

func (r *volumeFakeRepository) VolumeCreate(_ context.Context, opts volume.CreateOptions) (volume.Volume, error) {
	r.createOpts = &opts
	return volume.Volume{}, r.createErr
}

func (r *volumeFakeRepository) VolumeRemove(_ context.Context, volumeID string, force bool) error {
	r.removeName = volumeID
	r.removeForce = force
	return r.removeErr
}

func (r *volumeFakeRepository) VolumesPrune(_ context.Context, pruneFilters filters.Args) (types.VolumesPruneReport, error) {
	r.pruneCalled = true
	r.pruneFilters = pruneFilters
	return r.pruneReport, r.pruneErr
}

func TestListVolumesMapsMountpointUsageAndPruneKind(t *testing.T) {
	repo := &volumeFakeRepository{
		listResp: volume.ListResponse{Volumes: []*volume.Volume{
			{
				Name: "anon", Driver: "local", Mountpoint: "/var/lib/docker/volumes/anon/_data",
				CreatedAt: "2024-01-02T03:04:05Z", Scope: "local",
				Labels:  map[string]string{anonymousVolumeLabel: ""},
				Options: map[string]string{},
			},
			{
				Name: "named", Driver: "local", Mountpoint: "/var/lib/docker/volumes/named/_data",
				Scope: "local",
			},
			{
				Name: "busy", Driver: "local", Labels: map[string]string{anonymousVolumeLabel: ""},
			},
			{
				Name: "nfs", Driver: "local", Options: map[string]string{"type": "nfs"},
			},
			{
				Name: "remote", Driver: "plugin",
			},
		}},
		containers: []types.Container{
			{
				ID:    "cid1",
				Names: []string{"/web"},
				Mounts: []types.MountPoint{
					{Type: "volume", Name: "busy"},
					{Type: "bind", Name: "busy"},
					{Type: "volume", Name: ""},
				},
			},
			{
				ID: "cid2",
				Mounts: []types.MountPoint{
					{Type: "volume", Name: "busy"},
				},
			},
		},
	}
	svc := NewVolumeService(repo)

	got, err := svc.ListVolumes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if repo.listOpts == nil || repo.containerOpts == nil || !repo.containerOpts.All {
		t.Fatalf("expected all-container lookup, got listOpts=%+v containerOpts=%+v", repo.listOpts, repo.containerOpts)
	}
	if len(got) != 5 {
		t.Fatalf("len = %d; want 5", len(got))
	}
	byName := map[string]model.VolumeInfo{}
	for _, v := range got {
		byName[v.Name] = v
	}
	anon := byName["anon"]
	if anon.PruneKind != model.PruneAnonymous || anon.Mountpoint != "/var/lib/docker/volumes/anon/_data" ||
		anon.Created != "2024-01-02T03:04:05Z" || anon.Scope != "local" || anon.Driver != "local" ||
		anon.ContainerCount != 0 || anon.InUse || len(anon.Containers) != 0 {
		t.Fatalf("unexpected anon volume: %+v", anon)
	}
	if byName["named"].PruneKind != model.PruneNamed {
		t.Fatalf("named prune kind = %q", byName["named"].PruneKind)
	}
	busy := byName["busy"]
	if busy.PruneKind != "" || !busy.InUse || busy.ContainerCount != 2 {
		t.Fatalf("unexpected busy volume: %+v", busy)
	}
	sort.Strings(busy.Containers)
	if !reflect.DeepEqual(busy.Containers, []string{"cid2", "web"}) {
		t.Fatalf("busy containers = %v; want [cid2 web]", busy.Containers)
	}
	if byName["nfs"].PruneKind != "" || byName["remote"].PruneKind != "" {
		t.Fatalf("unexpected prune kinds: nfs=%q remote=%q", byName["nfs"].PruneKind, byName["remote"].PruneKind)
	}
}

func TestListVolumesPropagatesDockerErrors(t *testing.T) {
	listCause := errors.New("volume list unavailable")
	svc := NewVolumeService(&volumeFakeRepository{listErr: listCause})
	if got, err := svc.ListVolumes(context.Background()); !errors.Is(err, listCause) || got != nil {
		t.Fatalf("list error: got=%v err=%v", got, err)
	}

	containerCause := errors.New("container list unavailable")
	repo := &volumeFakeRepository{containerErr: containerCause, listResp: volume.ListResponse{Volumes: []*volume.Volume{{Name: "v"}}}}
	if got, err := NewVolumeService(repo).ListVolumes(context.Background()); !errors.Is(err, containerCause) || got != nil {
		t.Fatalf("container error: got=%v err=%v", got, err)
	}
}

func TestBuildVolumeUsageHandlesNamesAndMountTypes(t *testing.T) {
	usage := buildVolumeUsage([]types.Container{
		{
			ID:    "raw-id",
			Names: []string{"/alpha"},
			Mounts: []types.MountPoint{
				{Type: "volume", Name: "data"},
				{Type: "bind", Name: "ignored"},
			},
		},
		{
			ID:     "raw-id-2",
			Mounts: []types.MountPoint{{Type: "volume", Name: ""}},
		},
	})
	if !reflect.DeepEqual(usage, map[string][]string{"data": {"alpha"}}) {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestVolumePruneKindClassifiesLocalVolumesOnly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		vol    *volume.Volume
		usedBy []string
		want   model.PruneKind
	}{
		{name: "used anonymous volume", vol: &volume.Volume{Driver: "local", Labels: map[string]string{anonymousVolumeLabel: ""}}, usedBy: []string{"web"}, want: ""},
		{name: "unused anonymous volume", vol: &volume.Volume{Driver: "local", Labels: map[string]string{anonymousVolumeLabel: ""}}, want: model.PruneAnonymous},
		{name: "unused anonymous label with value", vol: &volume.Volume{Driver: "local", Labels: map[string]string{anonymousVolumeLabel: "true"}}, want: model.PruneAnonymous},
		{name: "unused named local volume", vol: &volume.Volume{Driver: "local"}, want: model.PruneNamed},
		{name: "non-local driver", vol: &volume.Volume{Driver: "plugin", Labels: map[string]string{anonymousVolumeLabel: ""}}, want: ""},
		{name: "local volume with options", vol: &volume.Volume{Driver: "local", Options: map[string]string{"type": "nfs"}}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := volumePruneKind(tc.vol, tc.usedBy); got != tc.want {
				t.Fatalf("prune kind = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestCreateAndRemoveVolumeForwardsOptionsAndErrors(t *testing.T) {
	repo := &volumeFakeRepository{}
	svc := NewVolumeService(repo)
	req := &model.CreateVolumeRequest{
		Name:       "data",
		Driver:     "local",
		DriverOpts: map[string]string{"type": "tmpfs"},
		Labels:     map[string]string{"env": "test"},
	}
	if err := svc.CreateVolume(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if repo.createOpts == nil || repo.createOpts.Name != "data" || repo.createOpts.Driver != "local" ||
		!reflect.DeepEqual(repo.createOpts.DriverOpts, req.DriverOpts) ||
		!reflect.DeepEqual(repo.createOpts.Labels, req.Labels) {
		t.Fatalf("create opts = %+v", repo.createOpts)
	}

	createCause := errors.New("volume exists")
	if err := NewVolumeService(&volumeFakeRepository{createErr: createCause}).CreateVolume(context.Background(), req); !errors.Is(err, createCause) {
		t.Fatalf("create err = %v", err)
	}

	if err := svc.RemoveVolume(context.Background(), "data"); err != nil {
		t.Fatal(err)
	}
	if repo.removeName != "data" || repo.removeForce {
		t.Fatalf("remove name=%q force=%v; want data false", repo.removeName, repo.removeForce)
	}

	removeCause := errors.New("volume in use")
	if err := NewVolumeService(&volumeFakeRepository{removeErr: removeCause}).RemoveVolume(context.Background(), "busy"); !errors.Is(err, removeCause) {
		t.Fatalf("remove err = %v", err)
	}
}

func TestPruneVolumesAppliesScopeFiltersAndNormalizesReport(t *testing.T) {
	for _, tc := range []struct {
		name         string
		includeNamed bool
		wantKey      string
		wantValue    string
	}{
		{name: "anonymous default", includeNamed: false, wantKey: "label", wantValue: anonymousVolumeLabel},
		{name: "include named", includeNamed: true, wantKey: "all", wantValue: "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &volumeFakeRepository{
				pruneReport: types.VolumesPruneReport{VolumesDeleted: []string{"anon"}, SpaceReclaimed: 4096},
			}
			got, err := NewVolumeService(repo).PruneVolumes(context.Background(), model.VolumePruneRequest{IncludeNamed: tc.includeNamed})
			if err != nil {
				t.Fatal(err)
			}
			if !repo.pruneCalled || repo.pruneFilters.Len() != 1 ||
				!repo.pruneFilters.ExactMatch(tc.wantKey, tc.wantValue) || len(repo.pruneFilters.Get(tc.wantKey)) != 1 {
				t.Fatalf("prune filters = %+v", repo.pruneFilters)
			}
			if !reflect.DeepEqual(got.VolumesDeleted, []string{"anon"}) || got.SpaceReclaimed != 4096 {
				t.Fatalf("prune result = %+v", got)
			}
		})
	}

	t.Run("nil deleted list normalized", func(t *testing.T) {
		repo := &volumeFakeRepository{pruneReport: types.VolumesPruneReport{VolumesDeleted: nil}}
		got, err := NewVolumeService(repo).PruneVolumes(context.Background(), model.VolumePruneRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if got.VolumesDeleted == nil || len(got.VolumesDeleted) != 0 || got.SpaceReclaimed != 0 {
			t.Fatalf("result = %+v", got)
		}
	})

	t.Run("docker error propagated", func(t *testing.T) {
		cause := errors.New("prune failed")
		repo := &volumeFakeRepository{pruneErr: cause}
		got, err := NewVolumeService(repo).PruneVolumes(context.Background(), model.VolumePruneRequest{})
		if !errors.Is(err, cause) || got != nil {
			t.Fatalf("got=%v err=%v", got, err)
		}
	})
}
