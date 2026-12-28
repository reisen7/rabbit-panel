package docker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/errdefs"
	"github.com/docker/go-connections/nat"

	"rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

type inspectFakeRepository struct {
	dockerrepo.Repository

	inspect    types.ImageInspect
	inspectErr error
	history    []image.HistoryResponseItem
	historyErr error
	inspected  string
	historyID  string
	historyHit bool
}

func (r *inspectFakeRepository) ImageInspectWithRaw(_ context.Context, imageID string) (types.ImageInspect, []byte, error) {
	r.inspected = imageID
	if r.inspectErr != nil {
		return types.ImageInspect{}, nil, r.inspectErr
	}
	return r.inspect, nil, nil
}

func (r *inspectFakeRepository) ImageHistory(_ context.Context, imageID string) ([]image.HistoryResponseItem, error) {
	r.historyID = imageID
	r.historyHit = true
	if r.historyErr != nil {
		return nil, r.historyErr
	}
	return r.history, nil
}

func TestInspectImageMapsInspectAndHistory(t *testing.T) {
	repo := &inspectFakeRepository{
		inspect: types.ImageInspect{
			ID:            "sha256:abc",
			RepoTags:      []string{"app:latest"},
			RepoDigests:   []string{"app@sha256:def"},
			Created:       "2024-01-02T03:04:05Z",
			Size:          12345,
			Architecture:  "amd64",
			Os:            "linux",
			Author:        "tester",
			DockerVersion: "25.0.6",
			Comment:       "image comment",
			Config: &container.Config{
				WorkingDir: "/app",
				User:       "1000",
				Entrypoint: []string{"/entrypoint.sh"},
				Cmd:        []string{"serve", "--verbose"},
				Env:        []string{"A=1", "B=2"},
				Labels:     map[string]string{"team": "core"},
				ExposedPorts: nat.PortSet{
					"8080/tcp": {},
					"80/tcp":   {},
				},
				Volumes: map[string]struct{}{
					"/data":  {},
					"/cache": {},
				},
			},
		},
		history: []image.HistoryResponseItem{
			{ID: "", Size: 0, Created: 1, CreatedBy: "missing id", Comment: "c1"},
			{ID: "<missing>", Size: 0, Created: 2, CreatedBy: "missing tag", Comment: "c2"},
			{ID: "sha256:real", Size: 0, Created: 3, CreatedBy: "empty metadata", Comment: "c3"},
			{ID: "<missing>", Size: 10, Created: 4, CreatedBy: "non-empty", Comment: "c4"},
		},
	}

	detail, err := NewImageService(repo, cache.New()).InspectImage(context.Background(), "  nginx:latest  ")
	if err != nil {
		t.Fatal(err)
	}
	if repo.inspected != "nginx:latest" || !repo.historyHit || repo.historyID != "nginx:latest" {
		t.Fatalf("id not trimmed or history skipped: inspected=%q history=%q hit=%v", repo.inspected, repo.historyID, repo.historyHit)
	}
	if detail.ID != "sha256:abc" || detail.Size != 12345 || detail.OS != "linux" || detail.Architecture != "amd64" {
		t.Fatalf("unexpected inspect fields: %+v", detail)
	}
	if strings.Join(detail.RepoTags, ",") != "app:latest" || strings.Join(detail.RepoDigests, ",") != "app@sha256:def" {
		t.Fatalf("tags/digests lost: %+v", detail)
	}
	if detail.WorkingDir != "/app" || detail.User != "1000" {
		t.Fatalf("config fields lost: %+v", detail)
	}
	if strings.Join(detail.Entrypoint, "|") != "/entrypoint.sh" || strings.Join(detail.Cmd, "|") != "serve|--verbose" {
		t.Fatalf("entrypoint/cmd lost: %+v", detail)
	}
	if strings.Join(detail.Env, "|") != "A=1|B=2" || detail.Labels["team"] != "core" {
		t.Fatalf("env/labels lost: %+v", detail)
	}
	if strings.Join(detail.ExposedPorts, ",") != "80/tcp,8080/tcp" {
		t.Fatalf("exposed ports not sorted: %v", detail.ExposedPorts)
	}
	if strings.Join(detail.Volumes, ",") != "/cache,/data" {
		t.Fatalf("volumes not sorted: %v", detail.Volumes)
	}
	if len(detail.Layers) != 4 {
		t.Fatalf("layers=%d", len(detail.Layers))
	}
	wantEmpty := []bool{true, true, false, false}
	for i, want := range wantEmpty {
		if detail.Layers[i].EmptyLayer != want {
			t.Errorf("layer %d emptyLayer=%v want %v", i, detail.Layers[i].EmptyLayer, want)
		}
	}
	if detail.Layers[3].ID != "<missing>" || detail.Layers[3].Size != 10 || detail.Layers[3].CreatedBy != "non-empty" {
		t.Fatalf("layer mapping lost: %+v", detail.Layers[3])
	}
}

func TestInspectImageNormalizesNilConfigAndEmptyFields(t *testing.T) {
	repo := &inspectFakeRepository{inspect: types.ImageInspect{ID: "sha256:empty"}}
	detail, err := NewImageService(repo, cache.New()).InspectImage(context.Background(), "empty")
	if err != nil {
		t.Fatal(err)
	}
	if detail.RepoTags == nil || detail.RepoDigests == nil || detail.Entrypoint == nil || detail.Cmd == nil ||
		detail.ExposedPorts == nil || detail.Volumes == nil || detail.Env == nil || detail.Labels == nil || detail.Layers == nil {
		t.Fatalf("nil slices/maps not normalized: %+v", detail)
	}
	if len(detail.Layers) != 0 || len(detail.Labels) != 0 {
		t.Fatalf("expected empty collections: %+v", detail)
	}
}

func TestInspectImageRejectsEmptyIDAndPropagatesErrors(t *testing.T) {
	repo := &inspectFakeRepository{}
	if _, err := NewImageService(repo, cache.New()).InspectImage(context.Background(), "   "); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("expected empty id error, got %v", err)
	}
	if repo.inspected != "" || repo.historyHit {
		t.Fatalf("empty id reached repository: inspected=%q history=%v", repo.inspected, repo.historyHit)
	}

	inspectErr := errors.New("inspect failed")
	if _, err := NewImageService(&inspectFakeRepository{inspectErr: inspectErr}, cache.New()).InspectImage(context.Background(), "missing"); !errors.Is(err, inspectErr) {
		t.Fatalf("inspect error lost: %v", err)
	}

	historyRepo := &inspectFakeRepository{historyErr: errors.New("history failed")}
	if _, err := NewImageService(historyRepo, cache.New()).InspectImage(context.Background(), "broken"); err == nil || !strings.Contains(err.Error(), "history failed") {
		t.Fatalf("history error lost: %v", err)
	}

	notFound := &inspectFakeRepository{inspectErr: errdefs.NotFound(errors.New("No such image"))}
	if _, err := NewImageService(notFound, cache.New()).InspectImage(context.Background(), "missing"); !errors.Is(err, notFound.inspectErr) {
		t.Fatalf("not-found error lost: %v", err)
	}
}

func TestInspectImageSerializesEmptyCollectionsAsArrays(t *testing.T) {
	repo := &inspectFakeRepository{inspect: types.ImageInspect{
		ID:          "sha256:empty",
		RepoTags:    []string{},
		RepoDigests: []string{},
		Config: &container.Config{
			Entrypoint:   []string{},
			Cmd:          []string{},
			Env:          []string{},
			Labels:       map[string]string{},
			ExposedPorts: nat.PortSet{},
			Volumes:      map[string]struct{}{},
		},
	}}
	detail, err := NewImageService(repo, cache.New()).InspectImage(context.Background(), "empty")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	arrayFields := []string{"repoTags", "repoDigests", "entrypoint", "cmd", "exposedPorts", "volumes", "env", "layers"}
	for _, field := range arrayFields {
		if string(raw[field]) != "[]" {
			t.Errorf("%s serialized as %s, want []", field, string(raw[field]))
		}
	}
	if string(raw["labels"]) != "{}" {
		t.Errorf("labels serialized as %s, want {}", string(raw["labels"]))
	}
}
