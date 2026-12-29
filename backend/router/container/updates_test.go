package container

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/registry"
	"github.com/docker/docker/errdefs"
	"github.com/gin-gonic/gin"
	"github.com/opencontainers/go-digest"

	"rabbit-panel/config"
	model "rabbit-panel/model/container"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	containerservice "rabbit-panel/service/container"
	dockerservice "rabbit-panel/service/docker"
)

type upgradeRouterDocker struct {
	dockerrepo.Repository
	list               []types.Container
	inspects           map[string]types.ContainerJSON
	images             map[string]types.ImageInspect
	imageErrs          map[string]error
	pullStream         string
	pullErr            error
	pullCalls          int
	replacementID      string
	events             []string
	inspectedImages    []string
	createdImage       string
	createdContainerID string
	createdImageID     string
	distributions      map[string]registry.DistributionInspect
	distributionErrs   map[string]error
	distributionMu     sync.Mutex
	distributionImages []string
	distributionAuths  []string
}

func (d *upgradeRouterDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return d.list, nil
}

func (d *upgradeRouterDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	if d.createdContainerID != "" && id == d.createdContainerID {
		return types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{ID: id, Image: d.createdImageID, State: &types.ContainerState{}},
			Config:            &container.Config{Image: d.createdImage},
		}, nil
	}
	if info, ok := d.inspects[id]; ok {
		return info, nil
	}
	return types.ContainerJSON{}, errdefs.NotFound(errors.New("No such container: " + id))
}

func (d *upgradeRouterDocker) ImageInspectWithRaw(_ context.Context, imageID string) (types.ImageInspect, []byte, error) {
	d.inspectedImages = append(d.inspectedImages, imageID)
	if err := d.imageErrs[imageID]; err != nil {
		return types.ImageInspect{}, nil, err
	}
	if image, ok := d.images[imageID]; ok {
		return image, nil, nil
	}
	return types.ImageInspect{}, nil, errors.New("No such image: " + imageID)
}

func (d *upgradeRouterDocker) DistributionInspect(_ context.Context, image, encodedRegistryAuth string) (registry.DistributionInspect, error) {
	d.distributionMu.Lock()
	d.distributionImages = append(d.distributionImages, image)
	d.distributionAuths = append(d.distributionAuths, encodedRegistryAuth)
	d.distributionMu.Unlock()
	if err := d.distributionErrs[image]; err != nil {
		return registry.DistributionInspect{}, err
	}
	if distribution, ok := d.distributions[image]; ok {
		return distribution, nil
	}
	return registry.DistributionInspect{}, errors.New("No such image: " + image)
}

func (d *upgradeRouterDocker) ImagePull(_ context.Context, ref string, _ types.ImagePullOptions) (io.ReadCloser, error) {
	d.pullCalls++
	d.events = append(d.events, "pull:"+ref)
	if d.pullErr != nil {
		return nil, d.pullErr
	}
	stream := d.pullStream
	if stream == "" {
		stream = `{"status":"Status: Downloaded newer image for ` + ref + `"}`
	}
	return io.NopCloser(strings.NewReader(stream)), nil
}

func (d *upgradeRouterDocker) ContainerRename(_ context.Context, id string, name string) error {
	d.events = append(d.events, "rename:"+id)
	return nil
}

func (d *upgradeRouterDocker) ContainerStop(_ context.Context, id string, _ *int) error {
	d.events = append(d.events, "stop:"+id)
	return nil
}

func (d *upgradeRouterDocker) ContainerStart(_ context.Context, id string, _ container.StartOptions) error {
	d.events = append(d.events, "start:"+id)
	return nil
}

func (d *upgradeRouterDocker) ContainerCreate(_ context.Context, cfg *container.Config, _ *container.HostConfig, _ *network.NetworkingConfig, _ interface{}, name string) (container.CreateResponse, error) {
	d.events = append(d.events, "create:"+name)
	d.createdImage = cfg.Image
	id := d.replacementID
	if id == "" {
		id = "replacement-id"
	}
	d.createdContainerID = id
	if image, ok := d.images[cfg.Image]; ok {
		d.createdImageID = image.ID
	}
	return container.CreateResponse{ID: id}, nil
}

func (d *upgradeRouterDocker) ContainerRemove(_ context.Context, id string, _ container.RemoveOptions) error {
	d.events = append(d.events, "remove:"+id)
	return nil
}

func newUpdatesRouterEngine(t *testing.T, docker *upgradeRouterDocker) *gin.Engine {
	t.Helper()
	cache := cacherepo.New()
	app := &config.App{
		DockerRepo:       docker,
		CacheRepo:        cache,
		ContainerService: containerservice.New(docker, cache),
		ImageService:     dockerservice.NewImageService(docker, cache),
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterRead(engine.Group("/api"), app)
	RegisterOperations(engine.Group("/api"), app)
	return engine
}

func routerUpdateContainer(id, name, image, imageID string) types.ContainerJSON {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID:         id,
			Name:       "/" + name,
			Image:      imageID,
			State:      &types.ContainerState{Status: "exited", Running: false},
			HostConfig: &container.HostConfig{},
		},
		Config: &container.Config{Image: image},
	}
}

func TestContainerUpdatesRouteListsAllSingleAndNotFound(t *testing.T) {
	docker := &upgradeRouterDocker{
		list: []types.Container{
			{ID: "c1", Names: []string{"/web"}, Image: "nginx:latest"},
			{ID: "c2", Names: []string{"/api"}, Image: "redis:7"},
		},
		inspects: map[string]types.ContainerJSON{
			"c1": routerUpdateContainer("c1", "web", "nginx:latest", "img-1"),
			"c2": routerUpdateContainer("c2", "api", "redis:7", "img-2"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: nil},
			"img-2": {Os: "linux", Architecture: "amd64", RepoDigests: nil},
		},
	}
	engine := newUpdatesRouterEngine(t, docker)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/updates", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("all updates status=%d body=%s", rec.Code, rec.Body)
	}
	var all model.ContainerUpdatesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Items) != 2 || all.Summary.Skipped != 2 {
		t.Fatalf("unexpected all response: %+v", all)
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/updates?id=c1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("single updates status=%d body=%s", rec.Code, rec.Body)
	}
	var single model.ContainerUpdatesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	if len(single.Items) != 1 || single.Items[0].ContainerID != "c1" {
		t.Fatalf("unexpected single response: %+v", single)
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/updates?id=missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing id status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestContainerUpdatesRouteComparesDistributionDigest(t *testing.T) {
	localDigest := "sha256:" + strings.Repeat("a", 64)
	remoteDigest := "sha256:" + strings.Repeat("b", 64)
	var upToDate registry.DistributionInspect
	upToDate.Descriptor.Digest = digest.Digest(localDigest)
	var updateAvailable registry.DistributionInspect
	updateAvailable.Descriptor.Digest = digest.Digest(remoteDigest)
	docker := &upgradeRouterDocker{
		list: []types.Container{
			{ID: "c1", Names: []string{"/web"}, Image: "nginx:latest"},
			{ID: "c2", Names: []string{"/api"}, Image: "redis:7"},
		},
		inspects: map[string]types.ContainerJSON{
			"c1": routerUpdateContainer("c1", "web", "nginx:latest", "img-1"),
			"c2": routerUpdateContainer("c2", "api", "redis:7", "img-2"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {ID: "img-1", Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + localDigest}},
			"img-2": {ID: "img-2", Os: "linux", Architecture: "amd64", RepoDigests: []string{"redis@" + localDigest}},
		},
		distributions: map[string]registry.DistributionInspect{
			"nginx:latest": upToDate,
			"redis:7":      updateAvailable,
		},
	}
	engine := newUpdatesRouterEngine(t, docker)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/updates", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("updates status=%d body=%s", rec.Code, rec.Body)
	}
	var response model.ContainerUpdatesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 2 || response.Summary.UpToDate != 1 || response.Summary.UpdateAvailable != 1 {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].Status != "up_to_date" || response.Items[0].RemoteDigest != localDigest {
		t.Fatalf("up to date item: %+v", response.Items[0])
	}
	if response.Items[1].Status != "update_available" || response.Items[1].RemoteDigest != remoteDigest {
		t.Fatalf("update available item: %+v", response.Items[1])
	}
	if len(docker.distributionImages) != 2 {
		t.Fatalf("DistributionInspect calls = %v, want 2", docker.distributionImages)
	}
	for _, auth := range docker.distributionAuths {
		if auth != "" {
			t.Fatalf("unexpected registry auth for anonymous images: %q", auth)
		}
	}
}

func postUpgrade(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/containers/upgrade", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestContainerUpgradeValidatesRequest(t *testing.T) {
	docker := &upgradeRouterDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": routerUpdateContainer("c1", "web", "nginx:latest", "img-1"),
		},
	}
	engine := newUpdatesRouterEngine(t, docker)

	for _, body := range []string{
		`{}`,
		`{"container_id":""}`,
		`{"container_id":"c1","recreation_checks":{"stability_seconds":-1}}`,
		`{"container_id":"c1","recreation_checks":{"health_timeout_seconds":121}}`,
		`not-json`,
	} {
		if rec := postUpgrade(engine, body); rec.Code != http.StatusBadRequest {
			t.Errorf("body %q returned %d %s", body, rec.Code, rec.Body)
		}
	}
	if docker.pullCalls != 0 || len(docker.events) != 0 {
		t.Fatalf("invalid request performed mutations: %v", docker.events)
	}
}

func TestContainerUpgradeRejectsPanelContainer(t *testing.T) {
	docker := &upgradeRouterDocker{
		inspects: map[string]types.ContainerJSON{
			"panel": routerUpdateContainer("panel", "rabbit-panel", "nginx:latest", "img-1"),
		},
	}
	engine := newUpdatesRouterEngine(t, docker)
	rec := postUpgrade(engine, `{"container_id":"panel"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("panel status=%d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "panel_container_protected" || body.Error == "" {
		t.Fatalf("unexpected panel response: %+v", body)
	}
	if docker.pullCalls != 0 || len(docker.events) != 0 {
		t.Fatalf("panel upgrade performed mutations: %v", docker.events)
	}
}

func TestContainerUpgradeRejectsPinnedAndLocalImageRefs(t *testing.T) {
	images := []string{
		"nginx@sha256:" + strings.Repeat("a", 64),
		"sha256:" + strings.Repeat("b", 64),
		"",
		"nginx:../latest",
	}
	for _, image := range images {
		t.Run(image, func(t *testing.T) {
			docker := &upgradeRouterDocker{
				inspects: map[string]types.ContainerJSON{
					"c1": routerUpdateContainer("c1", "web", image, "img-1"),
				},
			}
			engine := newUpdatesRouterEngine(t, docker)
			rec := postUpgrade(engine, `{"container_id":"c1"}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("image %q status=%d body=%s", image, rec.Code, rec.Body)
			}
			if docker.pullCalls != 0 || len(docker.events) != 0 {
				t.Fatalf("invalid image performed pull/recreate: %v", docker.events)
			}
		})
	}
}

func TestContainerUpgradeAlreadyUpToDateAvoidsDowntime(t *testing.T) {
	docker := &upgradeRouterDocker{
		inspects: map[string]types.ContainerJSON{
			"full-id": routerUpdateContainer("full-id", "web", "nginx:latest", "sha256:same"),
		},
		images: map[string]types.ImageInspect{
			"sha256:same":  {ID: "sha256:same", RepoDigests: []string{"nginx@sha256:" + strings.Repeat("a", 64)}},
			"nginx:latest": {ID: "sha256:same", Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@sha256:" + strings.Repeat("a", 64)}},
		},
		pullStream: `{"status":"Status: Image is up to date for nginx:latest"}`,
	}
	engine := newUpdatesRouterEngine(t, docker)
	rec := postUpgrade(engine, `{"container_id":"full-id"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Status      string `json:"status"`
		ContainerID string `json:"containerId"`
		Recreated   bool   `json:"recreated"`
		Updated     bool   `json:"updated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "up_to_date" || body.ContainerID != "full-id" || body.Recreated || body.Updated {
		t.Fatalf("unexpected response: %+v", body)
	}
	if docker.pullCalls != 1 || len(docker.events) != 1 || docker.events[0] != "pull:nginx:latest" {
		t.Fatalf("up-to-date upgrade mutated container: %v", docker.events)
	}
}

func TestContainerUpgradeRejectsLocalAndMismatchedRepoDigestBeforePull(t *testing.T) {
	for _, tc := range []struct {
		name        string
		imageRef    string
		repoDigests []string
	}{
		{
			name:        "locally built image with empty repo digests",
			imageRef:    "local/app:dev",
			repoDigests: nil,
		},
		{
			name:        "image with repo digest from another repository",
			imageRef:    "ghcr.io/org/app:v1",
			repoDigests: []string{"ghcr.io/other/app@sha256:" + strings.Repeat("b", 64)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &upgradeRouterDocker{
				inspects: map[string]types.ContainerJSON{
					"c1": routerUpdateContainer("c1", "app", tc.imageRef, "sha256:local"),
				},
				images: map[string]types.ImageInspect{
					"sha256:local": {ID: "sha256:local", RepoDigests: tc.repoDigests},
				},
			}
			engine := newUpdatesRouterEngine(t, docker)
			rec := postUpgrade(engine, `{"container_id":"c1"}`)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持在线升级") {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
			if docker.pullCalls != 0 || len(docker.events) != 0 {
				t.Fatalf("unverified image triggered pull or recreation: %v", docker.events)
			}
		})
	}
}

func TestContainerUpgradePullsAndRecreatesContainer(t *testing.T) {
	docker := &upgradeRouterDocker{
		inspects: map[string]types.ContainerJSON{
			"orig-id": routerUpdateContainer("orig-id", "web", "nginx:latest", "sha256:old"),
		},
		images: map[string]types.ImageInspect{
			"sha256:old":   {ID: "sha256:old", RepoDigests: []string{"nginx@sha256:" + strings.Repeat("a", 64)}},
			"nginx:latest": {ID: "sha256:new", Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@sha256:" + strings.Repeat("b", 64)}},
		},
		pullStream:    `{"status":"Status: Downloaded newer image for nginx:latest"}`,
		replacementID: "replacement-id",
	}
	engine := newUpdatesRouterEngine(t, docker)
	rec := postUpgrade(engine, `{"container_id":"orig-id","recreation_checks":{"stability_seconds":1}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Status      string `json:"status"`
		ContainerID string `json:"containerId"`
		Recreated   bool   `json:"recreated"`
		Updated     bool   `json:"updated"`
		Warning     string `json:"warning"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "success" || body.ContainerID != "replacement-id" || !body.Recreated || !body.Updated || body.Warning != "" {
		t.Fatalf("unexpected response: %+v", body)
	}
	if docker.pullCalls != 1 || docker.createdImage != "nginx:latest" {
		t.Fatalf("pull=%d createdImage=%q", docker.pullCalls, docker.createdImage)
	}
	wantEvents := []string{"pull:nginx:latest", "rename:orig-id", "create:", "remove:orig-id"}
	if len(docker.events) != len(wantEvents) {
		t.Fatalf("events = %v, want %v", docker.events, wantEvents)
	}
	for i, want := range wantEvents {
		if docker.events[i] != want && !(i == 2 && strings.HasPrefix(docker.events[i], "create:")) && !(i == 0 && docker.events[i] == want) {
			t.Fatalf("event[%d] = %q, want %q (all=%v)", i, docker.events[i], want, docker.events)
		}
	}
}

func TestContainerUpgradeDigestPullInspectsImmutableReference(t *testing.T) {
	pulledDigest := "sha256:" + strings.Repeat("c", 64)
	immutableRef := "nginx@" + pulledDigest
	docker := &upgradeRouterDocker{
		inspects: map[string]types.ContainerJSON{
			"orig-id": routerUpdateContainer("orig-id", "web", "nginx:latest", "sha256:old"),
		},
		images: map[string]types.ImageInspect{
			"sha256:old":   {ID: "sha256:old", RepoDigests: []string{"nginx@sha256:" + strings.Repeat("a", 64)}},
			"nginx:latest": {ID: "sha256:new", Os: "linux", Architecture: "amd64", RepoDigests: []string{immutableRef}},
			immutableRef:   {ID: "sha256:new", Os: "linux", Architecture: "amd64", RepoDigests: []string{immutableRef}},
		},
		pullStream:    `{"status":"Digest: ` + pulledDigest + `"}` + "\n" + `{"status":"Status: Downloaded newer image for nginx:latest"}`,
		replacementID: "replacement-id",
	}
	engine := newUpdatesRouterEngine(t, docker)
	rec := postUpgrade(engine, `{"container_id":"orig-id","recreation_checks":{"stability_seconds":1}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Status      string `json:"status"`
		ContainerID string `json:"containerId"`
		Recreated   bool   `json:"recreated"`
		Updated     bool   `json:"updated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "success" || body.ContainerID != "replacement-id" || !body.Recreated || !body.Updated {
		t.Fatalf("unexpected response: %+v", body)
	}
	foundImmutableInspect := false
	for _, ref := range docker.inspectedImages {
		if ref == immutableRef {
			foundImmutableInspect = true
		}
	}
	if !foundImmutableInspect {
		t.Fatalf("immutable digest reference %q was not inspected: %v", immutableRef, docker.inspectedImages)
	}
	if docker.createdImage != "nginx:latest" || docker.createdImageID == "" {
		t.Fatalf("created image=%q id=%q", docker.createdImage, docker.createdImageID)
	}
}
