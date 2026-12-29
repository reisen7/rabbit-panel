package container

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/registry"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
	dockerservice "rabbit-panel/service/docker"
)

type updatesTestRegistryRepo struct {
	filerepo.Repository
	records map[string]*filerepo.RegistryRecord
}

func (r *updatesTestRegistryRepo) LoadRegistries() (map[string]*filerepo.RegistryRecord, error) {
	result := make(map[string]*filerepo.RegistryRecord, len(r.records))
	for key, record := range r.records {
		copied := *record
		result[key] = &copied
	}
	return result, nil
}

func (r *updatesTestRegistryRepo) SaveRegistries(registries map[string]*filerepo.RegistryRecord) error {
	r.records = make(map[string]*filerepo.RegistryRecord, len(registries))
	for key, record := range registries {
		copied := *record
		r.records[key] = &copied
	}
	return nil
}

type updatesTestDocker struct {
	dockerrepo.Repository
	info             types.Info
	infoErr          error
	infoCalls        atomic.Int32
	list             []types.Container
	inspects         map[string]types.ContainerJSON
	inspectErrs      map[string]error
	images           map[string]types.ImageInspect
	imageErrs        map[string]error
	listErr          error
	inspectCalls     atomic.Int32
	distributions    map[string]registry.DistributionInspect
	distributionErrs map[string]error
	distributionErr  error
	distributionFn   func(ctx context.Context, image, auth string) (registry.DistributionInspect, error)
	distributionMu   sync.Mutex
	distributionAuth map[string]string
	distributionSeen []string
	distributionCall atomic.Int32
}

func (d *updatesTestDocker) Info(context.Context) (types.Info, error) {
	d.infoCalls.Add(1)
	if d.infoErr != nil {
		return types.Info{}, d.infoErr
	}
	return d.info, nil
}

func (d *updatesTestDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	if d.listErr != nil {
		return nil, d.listErr
	}
	return d.list, nil
}

func (d *updatesTestDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	d.inspectCalls.Add(1)
	if err := d.inspectErrs[id]; err != nil {
		return types.ContainerJSON{}, err
	}
	info, ok := d.inspects[id]
	if !ok {
		return types.ContainerJSON{}, errors.New("No such container")
	}
	return info, nil
}

func (d *updatesTestDocker) ImageInspectWithRaw(_ context.Context, imageID string) (types.ImageInspect, []byte, error) {
	if err := d.imageErrs[imageID]; err != nil {
		return types.ImageInspect{}, nil, err
	}
	image, ok := d.images[imageID]
	if !ok {
		return types.ImageInspect{}, nil, errors.New("No such image")
	}
	return image, nil, nil
}

func (d *updatesTestDocker) DistributionInspect(ctx context.Context, image, encodedRegistryAuth string) (registry.DistributionInspect, error) {
	d.distributionCall.Add(1)
	d.distributionMu.Lock()
	if d.distributionAuth == nil {
		d.distributionAuth = map[string]string{}
	}
	d.distributionAuth[image] = encodedRegistryAuth
	d.distributionSeen = append(d.distributionSeen, image)
	d.distributionMu.Unlock()
	if d.distributionFn != nil {
		return d.distributionFn(ctx, image, encodedRegistryAuth)
	}
	if err := d.distributionErrs[image]; err != nil {
		return registry.DistributionInspect{}, err
	}
	if d.distributionErr != nil {
		return registry.DistributionInspect{}, d.distributionErr
	}
	distribution, ok := d.distributions[image]
	if !ok {
		return registry.DistributionInspect{}, errors.New("No such image")
	}
	return distribution, nil
}

func (d *updatesTestDocker) authFor(image string) string {
	d.distributionMu.Lock()
	defer d.distributionMu.Unlock()
	return d.distributionAuth[image]
}

func testDistribution(digestText string) registry.DistributionInspect {
	var distribution registry.DistributionInspect
	distribution.Descriptor.Digest = digest.Digest(digestText)
	return distribution
}

func testDigest(fill string) string {
	return "sha256:" + strings.Repeat(fill, 64)
}

func testContainerInfo(id, name, image, imageID string) types.ContainerJSON {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID:         id,
			Name:       "/" + name,
			Image:      imageID,
			State:      &types.ContainerState{},
			HostConfig: &container.HostConfig{},
		},
		Config: &container.Config{Image: image},
	}
}

func TestParseRegistryImageRefNormalizesAndRejectsInvalidRefs(t *testing.T) {
	valid := []struct {
		raw  string
		host string
		repo string
		tag  string
	}{
		{"nginx", "registry-1.docker.io", "library/nginx", "latest"},
		{"nginx:1.25", "registry-1.docker.io", "library/nginx", "1.25"},
		{"user/app:v1", "registry-1.docker.io", "user/app", "v1"},
		{"docker.io/nginx", "registry-1.docker.io", "library/nginx", "latest"},
		{"index.docker.io/user/app:tag", "registry-1.docker.io", "user/app", "tag"},
		{"ghcr.io/org/app:tag", "ghcr.io", "org/app", "tag"},
		{"localhost:5000/app:dev", "localhost:5000", "app", "dev"},
		{"registry.example.com:5000/org/app", "registry.example.com:5000", "org/app", "latest"},
	}
	for _, tc := range valid {
		ref, err := parseRegistryImageRef(tc.raw)
		if err != nil {
			t.Fatalf("%q: unexpected error %v", tc.raw, err)
		}
		if ref.host != tc.host || ref.repository != tc.repo || ref.tag != tc.tag || ref.pinnedDigest {
			t.Fatalf("%q: got %+v", tc.raw, ref)
		}
	}

	pinned, err := parseRegistryImageRef("nginx@sha256:" + strings.Repeat("a", 64))
	if err != nil || !pinned.pinnedDigest {
		t.Fatalf("pinned reference rejected: %+v %v", pinned, err)
	}

	invalid := []string{
		"",
		" ",
		"sha256:" + strings.Repeat("a", 64),
		"nginx:latest?x=1",
		"nginx#tag",
		"../nginx",
		"nginx:../evil",
		"ghcr.io/Org/App:tag",
		"nginx:",
		"nginx@sha512:abc",
		"nginx@sha256:",
		"http://ghcr.io/org/app:tag",
		"nginx latest",
		"nginx:latest\n",
		"ghcr.io/org//app",
		"ghcr.io/org/app:../tag",
	}
	for _, raw := range invalid {
		if _, err := parseRegistryImageRef(raw); err == nil {
			t.Fatalf("%q: expected parse error", raw)
		}
	}
}

func TestRepoDigestHelpers(t *testing.T) {
	if !HasMatchingRepoDigest([]string{"docker.io/library/nginx@" + testDigest("a")}, "nginx:latest") {
		t.Fatal("normalized Docker Hub repo digest did not match")
	}
	if HasMatchingRepoDigest([]string{"ghcr.io/other/app@" + testDigest("a")}, "ghcr.io/org/app:v1") {
		t.Fatal("mismatched repository digest matched")
	}
	ref, ok := DigestReference("ghcr.io/org/app:v1", testDigest("b"))
	if !ok || ref != "ghcr.io/org/app@"+testDigest("b") {
		t.Fatalf("DigestReference = %q, %v", ref, ok)
	}
	if _, ok := DigestReference("ghcr.io/org/app:v1", "invalid"); ok {
		t.Fatal("invalid digest accepted")
	}
	if err := ValidateUpgradeImageRef("nginx:latest"); err != nil {
		t.Fatalf("valid ref rejected: %v", err)
	}
	if err := ValidateUpgradeImageRef("nginx@sha256:" + strings.Repeat("a", 64)); err == nil {
		t.Fatal("pinned digest accepted for upgrade")
	}
}

func TestCheckContainerUpdatesSkipsLocalPinnedAndInvalidWithoutDistributionInspect(t *testing.T) {
	info := testContainerInfo("local", "local", "nginx:latest", "img-local")
	pinned := testContainerInfo("pinned", "pinned", "nginx@sha256:"+strings.Repeat("b", 64), "img-pinned")
	invalid := testContainerInfo("invalid", "invalid", "sha256:"+strings.Repeat("c", 64), "img-invalid")

	docker := &updatesTestDocker{
		list: []types.Container{
			{ID: "local", Names: []string{"/local"}, Image: "nginx:latest"},
			{ID: "pinned", Names: []string{"/pinned"}, Image: pinned.Config.Image},
			{ID: "invalid", Names: []string{"/invalid"}, Image: invalid.Config.Image},
		},
		inspects: map[string]types.ContainerJSON{
			"local":   info,
			"pinned":  pinned,
			"invalid": invalid,
		},
		images: map[string]types.ImageInspect{
			"img-local": {Os: "linux", Architecture: "amd64", RepoDigests: nil},
		},
	}
	svc := New(docker, nil)

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if docker.distributionCall.Load() != 0 {
		t.Fatalf("local-only scan called DistributionInspect %d times", docker.distributionCall.Load())
	}
	if len(response.Items) != 3 || response.Summary.Skipped != 3 || response.Summary.UpdateAvailable != 0 {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].Status != "skipped" || response.Items[0].Reason != "local_image" || response.Items[0].LocalDigest != "" {
		t.Fatalf("local item: %+v", response.Items[0])
	}
	if response.Items[1].Status != "skipped" || response.Items[1].Reason != "pinned_digest" {
		t.Fatalf("pinned item: %+v", response.Items[1])
	}
	if response.Items[2].Status != "skipped" || response.Items[2].Reason != "invalid_ref" {
		t.Fatalf("invalid item: %+v", response.Items[2])
	}
	if response.CheckedAt == "" || response.Items[0].CheckedAt != response.CheckedAt {
		t.Fatalf("checkedAt missing: %+v", response)
	}
}

func TestCheckContainerUpdatesComparesDistributionDigest(t *testing.T) {
	localDigest := testDigest("a")
	remoteDigest := testDigest("b")
	for _, tc := range []struct {
		name       string
		remote     string
		wantStatus string
	}{
		{"matching digest is up to date", localDigest, updateStatusUpToDate},
		{"different digest reports update", remoteDigest, updateStatusUpdateAvailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &updatesTestDocker{
				inspects: map[string]types.ContainerJSON{
					"c1": testContainerInfo("c1", "web", "nginx:latest", "img-1"),
				},
				images: map[string]types.ImageInspect{
					"img-1": {ID: "img-1", Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + localDigest}},
				},
				distributions: map[string]registry.DistributionInspect{
					"nginx:latest": testDistribution(tc.remote),
				},
			}
			response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Items) != 1 || response.Items[0].Status != tc.wantStatus {
				t.Fatalf("unexpected response: %+v", response)
			}
			item := response.Items[0]
			if item.RemoteDigest != tc.remote || item.LocalDigest != localDigest {
				t.Fatalf("digests: %+v", item)
			}
			if tc.wantStatus == updateStatusUpToDate && (response.Summary.UpToDate != 1 || response.Summary.UpdateAvailable != 0) {
				t.Fatalf("unexpected summary: %+v", response.Summary)
			}
			if tc.wantStatus == updateStatusUpdateAvailable && (response.Summary.UpdateAvailable != 1 || response.Summary.UpToDate != 0) {
				t.Fatalf("unexpected summary: %+v", response.Summary)
			}
			if docker.authFor("nginx:latest") != "" {
				t.Fatalf("unexpected auth for anonymous image lookup")
			}
		})
	}
}

func TestCheckContainerUpdatesInvalidRemoteDigestReturnsError(t *testing.T) {
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "web", "ghcr.io/org/app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", RepoDigests: []string{"ghcr.io/org/app@" + testDigest("a")}},
		},
		distributions: map[string]registry.DistributionInspect{
			"ghcr.io/org/app:v1": testDistribution(""),
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError || response.Items[0].Error == "" {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Summary.Failed != 1 {
		t.Fatalf("unexpected summary: %+v", response.Summary)
	}
}

func TestCheckContainerUpdatesSyntheticContainerdLocalImageIsSkipped(t *testing.T) {
	for _, tc := range []struct {
		name    string
		image   string
		imageID string
		errText string
	}{
		{
			name:    "denied unqualified image with synthetic digest",
			image:   "wjx-wjx",
			imageID: testDigest("d"),
			errText: "Error response from daemon: denied: requested access to the resource is denied",
		},
		{
			name:    "not found unqualified tagged image with synthetic digest",
			image:   "studentinformation:1.0.0",
			imageID: testDigest("e"),
			errText: "Error response from daemon: manifest for studentinformation:1.0.0 not found: manifest unknown",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &updatesTestDocker{
				inspects: map[string]types.ContainerJSON{
					"c1": testContainerInfo("c1", "app", tc.image, tc.imageID),
				},
				images: map[string]types.ImageInspect{
					tc.imageID: {ID: tc.imageID, RepoDigests: []string{tc.image + "@" + tc.imageID}},
				},
				distributionErrs: map[string]error{
					tc.image: errors.New(tc.errText),
				},
			}
			response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Items) != 1 || response.Items[0].Status != updateStatusSkipped || response.Items[0].Reason != updateReasonLocalImage {
				t.Fatalf("unexpected response: %+v", response)
			}
			if response.Items[0].Error != "" || response.Summary.Skipped != 1 {
				t.Fatalf("unexpected item/summary: %+v %+v", response.Items[0], response.Summary)
			}
		})
	}
}

func TestCheckContainerUpdatesSyntheticLocalDetectionDoesNotHideRealErrors(t *testing.T) {
	officialDigest := testDigest("a")
	for _, tc := range []struct {
		name       string
		image      string
		imageID    string
		repoDigest string
		err        error
		auth       bool
	}{
		{
			name:       "official image denied is still an error",
			image:      "postgres:16-alpine",
			imageID:    testDigest("f"),
			repoDigest: "postgres@" + officialDigest,
			err:        errors.New("denied: requested access to the resource is denied"),
		},
		{
			name:       "unqualified image network timeout is an error",
			image:      "wjx-wjx",
			imageID:    testDigest("d"),
			repoDigest: "wjx-wjx@" + testDigest("d"),
			err:        context.DeadlineExceeded,
		},
		{
			name:       "unqualified image with registry credentials is an error",
			image:      "wjx-wjx",
			imageID:    testDigest("d"),
			repoDigest: "wjx-wjx@" + testDigest("d"),
			err:        errors.New("unauthorized: authentication required"),
			auth:       true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registrySvc := dockerservice.NewRegistryService(&updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
				"https://index.docker.io/v1/": {URL: "https://index.docker.io/v1/", Username: "user", Password: "secret-pass"},
			}})
			docker := &updatesTestDocker{
				info: types.Info{RegistryConfig: &registry.ServiceConfig{}},
				inspects: map[string]types.ContainerJSON{
					"c1": testContainerInfo("c1", "app", tc.image, tc.imageID),
				},
				images: map[string]types.ImageInspect{
					tc.imageID: {ID: tc.imageID, RepoDigests: []string{tc.repoDigest}},
				},
				distributionErrs: map[string]error{tc.image: tc.err},
			}
			var providedRegistry *dockerservice.RegistryService
			if tc.auth {
				providedRegistry = registrySvc
			}
			response, err := New(docker, nil).CheckContainerUpdates(context.Background(), providedRegistry, "c1", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Items) != 1 || response.Items[0].Status != updateStatusError || response.Items[0].Error == "" {
				t.Fatalf("unexpected response: %+v", response)
			}
			if strings.Contains(response.Items[0].Error, "secret-pass") {
				t.Fatalf("error leaked secret: %q", response.Items[0].Error)
			}
		})
	}
}

func TestCheckContainerUpdatesPrivateRegistryPassesEncodedAuth(t *testing.T) {
	localDigest := testDigest("c")
	registryRepo := &updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
		"https://ghcr.io": {URL: "https://ghcr.io", Username: "robot", Password: "s3cret-pass"},
	}}
	registrySvc := dockerservice.NewRegistryService(registryRepo)
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "app", "ghcr.io/org/app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", RepoDigests: []string{"ghcr.io/org/app@" + localDigest}},
		},
		distributions: map[string]registry.DistributionInspect{
			"ghcr.io/org/app:v1": testDistribution(localDigest),
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusUpToDate {
		t.Fatalf("unexpected response: %+v", response)
	}
	encoded := docker.authFor("ghcr.io/org/app:v1")
	if encoded == "" {
		t.Fatal("DistributionInspect was not given encoded registry auth")
	}
	if encoded != registrySvc.PullOptions("ghcr.io/org/app:v1").RegistryAuth {
		t.Fatal("encoded auth did not come from RegistryService.PullOptions")
	}
	raw, err := base64.URLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]string
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["username"] != "robot" || payload["password"] != "s3cret-pass" || payload["serveraddress"] != "ghcr.io" {
		t.Fatalf("unexpected auth payload: %+v", payload)
	}
	stored, _ := registryRepo.LoadRegistries()
	if stored["https://ghcr.io"].Password != "s3cret-pass" {
		t.Fatal("auth lookup mutated stored secret")
	}
}

func TestCheckContainerUpdatesCacheRefreshInvalidationAndDedup(t *testing.T) {
	localDigest := testDigest("a")
	remoteDigest := testDigest("b")
	docker := &updatesTestDocker{
		list: []types.Container{
			{ID: "c1", Names: []string{"/one"}, Image: "nginx:latest"},
			{ID: "c2", Names: []string{"/two"}, Image: "docker.io/library/nginx:latest"},
		},
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "one", "nginx:latest", "img-1"),
			"c2": testContainerInfo("c2", "two", "docker.io/library/nginx:latest", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", RepoDigests: []string{"nginx@" + localDigest}},
		},
		distributions: map[string]registry.DistributionInspect{
			"nginx:latest": testDistribution(remoteDigest),
		},
	}
	svc := New(docker, nil)

	first, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if docker.distributionCall.Load() != 1 || len(first.Items) != 2 || first.Summary.UpdateAvailable != 2 {
		t.Fatalf("first scan: calls=%d summary=%+v items=%+v", docker.distributionCall.Load(), first.Summary, first.Items)
	}
	for _, item := range first.Items {
		if item.Status != "update_available" || item.RemoteDigest != remoteDigest || item.LocalDigest != localDigest {
			t.Fatalf("first scan item: %+v", item)
		}
	}

	second, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil || docker.distributionCall.Load() != 1 || second.Summary.UpdateAvailable != 2 {
		t.Fatalf("cache hit: err=%v calls=%d summary=%+v", err, docker.distributionCall.Load(), second.Summary)
	}
	third, err := svc.CheckContainerUpdates(context.Background(), nil, "", true)
	if err != nil || docker.distributionCall.Load() != 2 || third.Summary.UpdateAvailable != 2 {
		t.Fatalf("refresh bypass: err=%v calls=%d summary=%+v", err, docker.distributionCall.Load(), third.Summary)
	}
	svc.InvalidateImageUpdateCache("docker.io/library/nginx:latest")
	fourth, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil || docker.distributionCall.Load() != 3 || fourth.Summary.UpdateAvailable != 2 {
		t.Fatalf("cache invalidation: err=%v calls=%d summary=%+v", err, docker.distributionCall.Load(), fourth.Summary)
	}
}

func TestImageUpdateCacheTTLAndMaxEntries(t *testing.T) {
	svc := New(&updatesTestDocker{}, nil)
	now := time.Now()
	svc.setUpdateCache("expired", imageUpdateCacheEntry{digest: testDigest("a")}, now)
	svc.updateCacheMu.Lock()
	entry := svc.updateCache["expired"]
	entry.expiresAt = now.Add(-time.Second)
	svc.updateCache["expired"] = entry
	svc.updateCacheMu.Unlock()
	if _, ok := svc.getUpdateCache("expired", now); ok {
		t.Fatal("expired cache entry was returned")
	}

	for i := 0; i < imageUpdateCacheMaxEntries+25; i++ {
		svc.setUpdateCache(fmt.Sprintf("image-%d", i), imageUpdateCacheEntry{digest: testDigest("b")}, now.Add(time.Duration(i)*time.Second))
	}
	svc.updateCacheMu.Lock()
	defer svc.updateCacheMu.Unlock()
	if len(svc.updateCache) > imageUpdateCacheMaxEntries {
		t.Fatalf("cache size = %d, want <= %d", len(svc.updateCache), imageUpdateCacheMaxEntries)
	}
}

func TestCheckContainerUpdatesBoundedWorkersAndScanCap(t *testing.T) {
	t.Run("worker pool is bounded to four", func(t *testing.T) {
		const containerCount = 8
		list := make([]types.Container, 0, containerCount)
		inspects := map[string]types.ContainerJSON{}
		images := map[string]types.ImageInspect{}
		digestsByImage := map[string]string{}
		for i := 0; i < containerCount; i++ {
			id := fmt.Sprintf("c%d", i)
			imageID := fmt.Sprintf("img-%d", i)
			repo := fmt.Sprintf("ghcr.io/org/app%d", i)
			imageRef := repo + ":v1"
			localDigest := fmt.Sprintf("sha256:%064x", i+1)
			list = append(list, types.Container{ID: id, Names: []string{"/app"}, Image: imageRef})
			inspects[id] = testContainerInfo(id, "app", imageRef, imageID)
			images[imageID] = types.ImageInspect{ID: imageID, Os: "linux", Architecture: "amd64", RepoDigests: []string{repo + "@" + localDigest}}
			digestsByImage[imageRef] = localDigest
		}
		var current, peak atomic.Int32
		docker := &updatesTestDocker{
			list:     list,
			inspects: inspects,
			images:   images,
		}
		docker.distributionFn = func(_ context.Context, image, _ string) (registry.DistributionInspect, error) {
			now := current.Add(1)
			for {
				seen := peak.Load()
				if now <= seen || peak.CompareAndSwap(seen, now) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			current.Add(-1)
			return testDistribution(digestsByImage[image]), nil
		}
		svc := New(docker, nil)
		response, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(response.Items) != containerCount || response.Summary.UpToDate != containerCount {
			t.Fatalf("unexpected response: %+v", response)
		}
		if peak.Load() > maxImageUpdateWorkers {
			t.Fatalf("worker peak = %d, want <= %d", peak.Load(), maxImageUpdateWorkers)
		}
	})

	t.Run("scan is capped at one hundred containers", func(t *testing.T) {
		list := make([]types.Container, 0, 105)
		inspects := map[string]types.ContainerJSON{}
		for i := 0; i < 105; i++ {
			id := fmt.Sprintf("c%d", i)
			list = append(list, types.Container{ID: id, Names: []string{"/app"}, Image: "nginx:latest"})
			inspects[id] = testContainerInfo(id, "app", "nginx:latest", "shared-img")
		}
		docker := &updatesTestDocker{
			list:     list,
			inspects: inspects,
			images: map[string]types.ImageInspect{
				"shared-img": {Os: "linux", Architecture: "amd64", RepoDigests: nil},
			},
		}
		response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(response.Items) != maxContainerUpdateScan || docker.inspectCalls.Load() != maxContainerUpdateScan {
			t.Fatalf("scanned %d items, %d inspects", len(response.Items), docker.inspectCalls.Load())
		}
	})
}

func TestCheckContainerUpdatesTimeoutAndSanitizedErrors(t *testing.T) {
	t.Run("per-call timeout is fifteen seconds and timeout propagates as error", func(t *testing.T) {
		localDigest := testDigest("a")
		var observedDeadline time.Time
		docker := &updatesTestDocker{
			inspects: map[string]types.ContainerJSON{
				"c1": testContainerInfo("c1", "app", "ghcr.io/org/app:v1", "img-1"),
			},
			images: map[string]types.ImageInspect{
				"img-1": {ID: "img-1", RepoDigests: []string{"ghcr.io/org/app@" + localDigest}},
			},
		}
		docker.distributionFn = func(ctx context.Context, _, _ string) (registry.DistributionInspect, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("DistributionInspect context had no deadline")
			}
			observedDeadline = deadline
			return registry.DistributionInspect{}, context.DeadlineExceeded
		}
		response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
			t.Fatalf("unexpected response: %+v", response)
		}
		if response.Items[0].Error != "registry request timed out" {
			t.Fatalf("unexpected error: %q", response.Items[0].Error)
		}
		remaining := time.Until(observedDeadline)
		if remaining <= 14*time.Second || remaining > 15*time.Second {
			t.Fatalf("DistributionInspect deadline remaining = %v, want ~15s", remaining)
		}
	})

	t.Run("daemon errors are sanitized and never leak credentials", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			errText string
			want    string
		}{
			{
				name:    "denied error with token and password",
				errText: "denied: requested access to the resource is denied token=leaked-token password=top-secret-password",
				want:    "registry authentication failed",
			},
			{
				name:    "not found error",
				errText: "manifest unknown: manifest for ghcr.io/org/app:v1 not found",
				want:    "registry image not found",
			},
			{
				name:    "network error",
				errText: "dial tcp 10.0.0.5:443: connect: connection refused user=secret-user pass=top-secret-password",
				want:    "registry request failed: network error",
			},
			{
				name:    "raw daemon noise",
				errText: "Error response from daemon: unexpected internal failure stack trace token=leaked-token-xyz",
				want:    "registry request failed",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				localDigest := testDigest("a")
				docker := &updatesTestDocker{
					inspects: map[string]types.ContainerJSON{
						"c1": testContainerInfo("c1", "app", "ghcr.io/org/app:v1", "img-1"),
					},
					images: map[string]types.ImageInspect{
						"img-1": {ID: "img-1", RepoDigests: []string{"ghcr.io/org/app@" + localDigest}},
					},
					distributionErrs: map[string]error{
						"ghcr.io/org/app:v1": errors.New(tc.errText),
					},
				}
				response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
				if err != nil {
					t.Fatal(err)
				}
				if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
					t.Fatalf("unexpected response: %+v", response)
				}
				if response.Items[0].Error != tc.want {
					t.Fatalf("error = %q, want %q", response.Items[0].Error, tc.want)
				}
				for _, secret := range []string{"leaked-token", "top-secret-password", "secret-user"} {
					if strings.Contains(response.Items[0].Error, secret) {
						t.Fatalf("error leaked secret: %q", response.Items[0].Error)
					}
				}
			})
		}
	})
}

func TestCheckContainerUpdatesMissingSingleContainerReturnsNotFound(t *testing.T) {
	docker := &updatesTestDocker{}
	_, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "missing", false)
	if !errors.Is(err, ErrContainerNotFound) {
		t.Fatalf("err = %v, want ErrContainerNotFound", err)
	}
}

type updatesTestNetError struct {
	message   string
	timeout   bool
	temporary bool
}

func (e updatesTestNetError) Error() string   { return e.message }
func (e updatesTestNetError) Timeout() bool   { return e.timeout }
func (e updatesTestNetError) Temporary() bool { return e.temporary }

func TestIsNetworkOrTimeoutErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"context canceled", context.Canceled, false},
		{"wrapped context canceled", fmt.Errorf("lookup: %w", context.Canceled), false},
		{"context deadline exceeded", context.DeadlineExceeded, true},
		{"wrapped deadline exceeded", fmt.Errorf("lookup: %w", context.DeadlineExceeded), true},
		{"net error timeout", updatesTestNetError{message: "network op failed", timeout: true}, true},
		{"net error temporary", updatesTestNetError{message: "network op failed", temporary: true}, true},
		{"plain net error", updatesTestNetError{message: "network op failed"}, false},
		{"dial tcp timeout", errors.New("dial tcp 10.0.0.5:443: i/o timeout"), true},
		{"proxy connect eof", errors.New("Get https://registry-1.docker.io/v2/: proxyconnect tcp: EOF"), true},
		{"tls handshake failure", errors.New("remote error: tls: tls handshake failure"), true},
		{"network unreachable", errors.New("connect: network is unreachable"), true},
		{"connection reset", errors.New("read tcp: connection reset by peer"), true},
		{"no such host", errors.New("dial tcp: lookup registry-1.docker.io: no such host"), true},
		{"connection refused", errors.New("dial tcp 10.0.0.5:443: connect: connection refused"), true},
		{"denied even with timeout token", errors.New("denied: requested access timeout"), false},
		{"unauthorized", errors.New("unauthorized: authentication required"), false},
		{"not found", errors.New("manifest for postgres:16-alpine not found"), false},
		{"manifest unknown", errors.New("manifest unknown"), false},
		{"name unknown", errors.New("name unknown"), false},
		{"unrelated error", errors.New("unexpected internal failure"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNetworkOrTimeoutError(tc.err); got != tc.want {
				t.Fatalf("isNetworkOrTimeoutError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestCheckContainerUpdatesFallsBackToDockerHubMirrorForPublicImage(t *testing.T) {
	localDigest := testDigest("a")
	remoteDigest := testDigest("b")
	mirrorRef := "docker.1ms.run/library/postgres:16-alpine"
	var mirrorHadDeadline bool
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "db", "postgres:16-alpine", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", RepoDigests: []string{"postgres@" + localDigest}},
		},
	}
	docker.distributionFn = func(ctx context.Context, image, _ string) (registry.DistributionInspect, error) {
		if image == "postgres:16-alpine" {
			return registry.DistributionInspect{}, context.DeadlineExceeded
		}
		_, mirrorHadDeadline = ctx.Deadline()
		return testDistribution(remoteDigest), nil
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusUpdateAvailable || response.Items[0].RemoteDigest != remoteDigest {
		t.Fatalf("unexpected response: %+v", response)
	}
	if docker.distributionCall.Load() != 2 {
		t.Fatalf("DistributionInspect calls = %d, want 2", docker.distributionCall.Load())
	}
	docker.distributionMu.Lock()
	seen := append([]string(nil), docker.distributionSeen...)
	docker.distributionMu.Unlock()
	if len(seen) != 2 || seen[0] != "postgres:16-alpine" || seen[1] != mirrorRef {
		t.Fatalf("DistributionInspect calls = %v, want [postgres:16-alpine %s]", seen, mirrorRef)
	}
	if auth := docker.authFor(mirrorRef); auth != "" {
		t.Fatalf("mirror received auth %q, want empty", auth)
	}
	if !mirrorHadDeadline {
		t.Fatal("mirror DistributionInspect context had no deadline")
	}
}

func TestCheckContainerUpdatesMirrorFailureKeepsOriginalNetworkError(t *testing.T) {
	localDigest := testDigest("a")
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "db", "postgres:16-alpine", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", RepoDigests: []string{"postgres@" + localDigest}},
		},
	}
	docker.distributionFn = func(_ context.Context, image, _ string) (registry.DistributionInspect, error) {
		if image == "postgres:16-alpine" {
			return registry.DistributionInspect{}, context.DeadlineExceeded
		}
		return registry.DistributionInspect{}, errors.New("no such host")
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].Error != "registry request timed out" {
		t.Fatalf("error = %q, want registry request timed out", response.Items[0].Error)
	}
	if docker.distributionCall.Load() != 2 {
		t.Fatalf("DistributionInspect calls = %d, want 2", docker.distributionCall.Load())
	}
}

func TestCheckContainerUpdatesDockerHubWithCredentialsNeverFallsBackToMirror(t *testing.T) {
	localDigest := testDigest("a")
	registrySvc := dockerservice.NewRegistryService(&updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
		"https://index.docker.io/v1/": {URL: "https://index.docker.io/v1/", Username: "user", Password: "secret-pass"},
	}})
	docker := &updatesTestDocker{
		info: types.Info{RegistryConfig: &registry.ServiceConfig{}},
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "db", "postgres:16-alpine", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", RepoDigests: []string{"postgres@" + localDigest}},
		},
		distributionErrs: map[string]error{
			"postgres:16-alpine": context.DeadlineExceeded,
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if docker.distributionCall.Load() != 1 {
		t.Fatalf("DistributionInspect calls = %d, want 1", docker.distributionCall.Load())
	}
	docker.distributionMu.Lock()
	seen := append([]string(nil), docker.distributionSeen...)
	docker.distributionMu.Unlock()
	for _, image := range seen {
		if strings.HasPrefix(image, defaultDockerHubMirror+"/") {
			t.Fatalf("credentialed Docker Hub lookup fell back to mirror: %v", seen)
		}
	}
	if docker.authFor("postgres:16-alpine") == "" {
		t.Fatal("DistributionInspect did not receive saved Docker Hub credentials")
	}
}

func TestCheckContainerUpdatesAuthOrNotFoundErrorsNeverFallBackToMirror(t *testing.T) {
	localDigest := testDigest("a")
	for _, tc := range []struct {
		name    string
		errText string
	}{
		{"denied", "denied: requested access to the resource is denied"},
		{"manifest unknown", "manifest unknown: manifest for postgres:16-alpine not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &updatesTestDocker{
				inspects: map[string]types.ContainerJSON{
					"c1": testContainerInfo("c1", "db", "postgres:16-alpine", "img-1"),
				},
				images: map[string]types.ImageInspect{
					"img-1": {ID: "img-1", RepoDigests: []string{"postgres@" + localDigest}},
				},
				distributionErrs: map[string]error{
					"postgres:16-alpine": errors.New(tc.errText),
				},
			}
			response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
				t.Fatalf("unexpected response: %+v", response)
			}
			if docker.distributionCall.Load() != 1 {
				t.Fatalf("DistributionInspect calls = %d, want 1", docker.distributionCall.Load())
			}
		})
	}
}

func TestCheckContainerUpdatesDockerHubMirrorsNeverReceiveCredentials(t *testing.T) {
	localDigest := testDigest("a")
	registrySvc := dockerservice.NewRegistryService(&updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
		"https://index.docker.io/v1/": {URL: "https://index.docker.io/v1/", Username: "user", Password: "secret-pass"},
	}})
	docker := &updatesTestDocker{
		info: types.Info{RegistryConfig: &registry.ServiceConfig{Mirrors: []string{"https://mirror.example.com"}}},
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "db", "postgres:16-alpine", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", Os: "linux", Architecture: "amd64", RepoDigests: []string{"postgres@" + localDigest}},
		},
		distributions: map[string]registry.DistributionInspect{
			"postgres:16-alpine": testDistribution(localDigest),
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusUpToDate {
		t.Fatalf("unexpected response: %+v", response)
	}
	if auth := docker.authFor("postgres:16-alpine"); auth != "" {
		t.Fatalf("DistributionInspect received credentials despite configured mirrors: %q", auth)
	}
}

func TestCheckContainerUpdatesDockerHubInfoErrorFailsClosed(t *testing.T) {
	localDigest := testDigest("a")
	registrySvc := dockerservice.NewRegistryService(&updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
		"https://index.docker.io/v1/": {URL: "https://index.docker.io/v1/", Username: "user", Password: "secret-pass"},
	}})
	docker := &updatesTestDocker{
		infoErr: errors.New("daemon info failed"),
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "db", "postgres:16-alpine", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", Os: "linux", Architecture: "amd64", RepoDigests: []string{"postgres@" + localDigest}},
		},
		distributionErrs: map[string]error{
			"postgres:16-alpine": errors.New("denied: requested access to the resource is denied"),
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].Error != errDockerHubCredentialMirrorIsolation.Error() {
		t.Fatalf("error = %q, want %q", response.Items[0].Error, errDockerHubCredentialMirrorIsolation.Error())
	}
	if auth := docker.authFor("postgres:16-alpine"); auth != "" {
		t.Fatalf("DistributionInspect received credentials when daemon info failed: %q", auth)
	}
	if docker.distributionCall.Load() != 1 {
		t.Fatalf("DistributionInspect calls = %d, want 1", docker.distributionCall.Load())
	}
}

func TestCheckContainerUpdatesNilRegistryConfigFailsClosed(t *testing.T) {
	localDigest := testDigest("a")
	registrySvc := dockerservice.NewRegistryService(&updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
		"https://index.docker.io/v1/": {URL: "https://index.docker.io/v1/", Username: "user", Password: "secret-pass"},
	}})
	docker := &updatesTestDocker{
		info: types.Info{RegistryConfig: nil},
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "db", "postgres:16-alpine", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", Os: "linux", Architecture: "amd64", RepoDigests: []string{"postgres@" + localDigest}},
		},
		distributionErrs: map[string]error{
			"postgres:16-alpine": errors.New("denied: requested access to the resource is denied"),
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].Error != errDockerHubCredentialMirrorIsolation.Error() {
		t.Fatalf("error = %q, want %q", response.Items[0].Error, errDockerHubCredentialMirrorIsolation.Error())
	}
	if auth := docker.authFor("postgres:16-alpine"); auth != "" {
		t.Fatalf("DistributionInspect received credentials when registry config was nil: %q", auth)
	}
	if docker.distributionCall.Load() != 1 {
		t.Fatalf("DistributionInspect calls = %d, want 1", docker.distributionCall.Load())
	}
}

func TestCheckContainerUpdatesUserRepositoryNeverFallsBackToMirror(t *testing.T) {
	localDigest := testDigest("a")
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "app", "myorg/private-app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", Os: "linux", Architecture: "amd64", RepoDigests: []string{"myorg/private-app@" + localDigest}},
		},
		distributionErrs: map[string]error{
			"myorg/private-app:v1": context.DeadlineExceeded,
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if docker.distributionCall.Load() != 1 {
		t.Fatalf("DistributionInspect calls = %d, want 1", docker.distributionCall.Load())
	}
	docker.distributionMu.Lock()
	seen := append([]string(nil), docker.distributionSeen...)
	docker.distributionMu.Unlock()
	for _, image := range seen {
		if strings.HasPrefix(image, defaultDockerHubMirror+"/") {
			t.Fatalf("user repository lookup fell back to mirror: %v", seen)
		}
	}
}

func TestCheckContainerUpdatesMultiArchIndexPreventsFalsePositive(t *testing.T) {
	localDigest := testDigest("a")
	indexDigest := testDigest("b")
	armDigest := testDigest("c")
	dist := testDistribution(indexDigest)
	dist.Platforms = []ocispec.Platform{
		{OS: "linux", Architecture: "amd64"},
		{OS: "linux", Architecture: "arm64"},
	}
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "web", "nginx:latest", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + localDigest}},
		},
		distributions: map[string]registry.DistributionInspect{
			"nginx:latest": dist,
		},
	}
	svc := New(docker, nil)
	var resolvedCalls atomic.Int32
	svc.platformDigestResolver = func(_ context.Context, ref registryImageRef, remoteDigest, localOS, localArch, encodedAuth string) (string, error) {
		resolvedCalls.Add(1)
		if ref.host != "registry-1.docker.io" || ref.repository != "library/nginx" {
			t.Fatalf("unexpected ref: %+v", ref)
		}
		if remoteDigest != indexDigest || localOS != "linux" || localArch != "amd64" || encodedAuth != "" {
			t.Fatalf("unexpected resolver args: remote=%s os=%s arch=%s auth=%q", remoteDigest, localOS, localArch, encodedAuth)
		}
		return localDigest, nil
	}
	response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusUpToDate {
		t.Fatalf("unexpected response: %+v", response)
	}
	item := response.Items[0]
	if item.RemoteDigest != indexDigest || item.LocalDigest != localDigest {
		t.Fatalf("unexpected digests: %+v", item)
	}
	if resolvedCalls.Load() != 1 {
		t.Fatalf("platform resolver calls = %d, want 1", resolvedCalls.Load())
	}
	if response.Summary.UpToDate != 1 || response.Summary.UpdateAvailable != 0 {
		t.Fatalf("unexpected summary: %+v", response.Summary)
	}
	// Cached platform digests must keep the next scan up to date without another lookup.
	second, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 1 || second.Items[0].Status != updateStatusUpToDate {
		t.Fatalf("unexpected cached response: %+v", second)
	}
	if docker.distributionCall.Load() != 1 || resolvedCalls.Load() != 1 {
		t.Fatalf("cache miss: distribution=%d resolver=%d", docker.distributionCall.Load(), resolvedCalls.Load())
	}
	_ = armDigest
}

func TestCheckContainerUpdatesNonDockerHubImagesNeverFallBackToMirror(t *testing.T) {
	localDigest := testDigest("a")
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "app", "ghcr.io/org/app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", RepoDigests: []string{"ghcr.io/org/app@" + localDigest}},
		},
		distributionErrs: map[string]error{
			"ghcr.io/org/app:v1": context.DeadlineExceeded,
		},
	}
	response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if docker.distributionCall.Load() != 1 {
		t.Fatalf("DistributionInspect calls = %d, want 1", docker.distributionCall.Load())
	}
	if response.Items[0].Error != "registry request timed out" {
		t.Fatalf("error = %q, want registry request timed out", response.Items[0].Error)
	}
}
