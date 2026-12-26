package docker

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/docker/docker/api/types"

	"rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

type pullRepository struct {
	dockerrepo.Repository
	io.Reader
	closed     bool
	inspected  string
	digests    []string
	inspectErr error
}

func (r *pullRepository) ImagePull(context.Context, string, types.ImagePullOptions) (io.ReadCloser, error) {
	return r, nil
}

func (r *pullRepository) ImageInspectWithRaw(_ context.Context, name string) (types.ImageInspect, []byte, error) {
	r.inspected = name
	return types.ImageInspect{RepoDigests: r.digests}, nil, r.inspectErr
}

func (r *pullRepository) Close() error {
	r.closed = true
	return nil
}

func TestPullImageChecksDockerStreamAndClosesIt(t *testing.T) {
	for _, tt := range []struct {
		name, stream, wantError string
	}{
		{"downloaded", "{\"status\":\"Pulling\"}\n{\"status\":\"Status: Downloaded newer image for app\"}", ""},
		{"cached", "{\"status\":\"Status: Image is up to date for app\"}", ""},
		{"late error", "{\"status\":\"Pulling\"}\n{\"error\":\"disk full\"}", "disk full"},
		{"detail only", "{\"errorDetail\":{\"message\":\"layer failed\"}}", "layer failed"},
		{"error after status", "{\"status\":\"Status: Image is up to date for app\"}\n{\"error\":\"late failure\"}", "late failure"},
		{"layer only", "{\"status\":\"Pull complete\",\"id\":\"layer\"}", "拉取"},
		{"empty", "", "拉取"},
		{"progress only", "{\"status\":\"Downloading\",\"id\":\"layer\"}", "拉取"},
		{"truncated JSON", "{\"status\":", "unexpected EOF"},
		{"invalid JSON", "<html>", "invalid character"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &pullRepository{Reader: iotest.OneByteReader(strings.NewReader(tt.stream))}
			c := cache.New()
			c.SetImages(nil)
			err := NewImageService(repo, c).PullImage(context.Background(), "app", types.ImagePullOptions{})
			if (tt.wantError == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.wantError)) {
				t.Errorf("got %v; expected error containing %q", err, tt.wantError)
			}
			if !repo.closed {
				t.Error("pull stream was not closed")
			}
			if _, _, ok := c.GetImages(); ok {
				t.Error("image cache was not invalidated")
			}
		})
	}
}

func TestPullImagePropagatesReadFailure(t *testing.T) {
	cause := errors.New("lost connection")
	repo := &pullRepository{Reader: iotest.ErrReader(cause)}
	err := NewImageService(repo, cache.New()).PullImage(context.Background(), "app", types.ImagePullOptions{})
	if !errors.Is(err, cause) || !repo.closed {
		t.Fatalf("err=%v closed=%v", err, repo.closed)
	}
}

func TestPullImageVerifiesWholeImageDigestWhenStatusIsMissing(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	old := "sha256:" + strings.Repeat("b", 64)
	ref := "registry.example/app:v2"
	status := `{"status":"Digest: ` + digest + `"}`
	inspectErr := errors.New("inspect unavailable")
	for _, tt := range []struct {
		name, stream, local string
		inspectErr          error
		inspect, success    bool
	}{
		{"digest matches tag", status, digest, nil, true, true},
		{"structured digest", `{"aux":{"Digest":"` + digest + `"}}`, digest, nil, true, true},
		{"same name but old image", status, old, nil, true, false},
		{"inspect unavailable", status, digest, inspectErr, true, false},
		{"layer digest", `{"id":"layer","status":"Digest: ` + digest + `"}`, digest, nil, false, false},
		{"invalid digest", `{"status":"Digest: sha256:1234"}`, "sha256:1234", nil, false, false},
		{"unrecognized status", `{"status":"Status: failed"}`, digest, nil, false, false},
		{"late error", status + `{"errorDetail":{"message":"late failure"}}`, digest, nil, false, false},
		{"incomplete stream", status + `{"status":`, digest, nil, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &pullRepository{
				Reader:     strings.NewReader(tt.stream),
				digests:    []string{"registry.example/app@" + tt.local},
				inspectErr: tt.inspectErr,
			}
			err := NewImageService(repo, cache.New()).PullImage(context.Background(), ref, types.ImagePullOptions{})
			if (err == nil) != tt.success || !repo.closed {
				t.Fatalf("err=%v closed=%v", err, repo.closed)
			}
			wantRef := ""
			if tt.inspect {
				wantRef = ref
			}
			if repo.inspected != wantRef {
				t.Fatalf("unexpected inspect target %q", repo.inspected)
			}
			if tt.inspectErr != nil && !errors.Is(err, tt.inspectErr) {
				t.Fatalf("inspect error lost: %v", err)
			}
		})
	}
}

type transferRepository struct {
	dockerrepo.Repository
	saveIDs   []string
	saveBody  io.ReadCloser
	saveErr   error
	loadInput []byte
	loadQuiet bool
	loadResp  types.ImageLoadResponse
	loadErr   error
}

func (r *transferRepository) ImageSave(_ context.Context, imageIDs []string) (io.ReadCloser, error) {
	r.saveIDs = append([]string(nil), imageIDs...)
	if r.saveErr != nil {
		return nil, r.saveErr
	}
	return r.saveBody, nil
}

func (r *transferRepository) ImageLoad(_ context.Context, input io.Reader, quiet bool) (types.ImageLoadResponse, error) {
	r.loadQuiet = quiet
	data, err := io.ReadAll(input)
	if err != nil {
		return types.ImageLoadResponse{}, err
	}
	r.loadInput = data
	return r.loadResp, r.loadErr
}

func TestExportImageRejectsEmptyRef(t *testing.T) {
	repo := &transferRepository{}
	reader, err := NewImageService(repo, cache.New()).ExportImage(context.Background(), "   ")
	if reader != nil {
		reader.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("expected empty ref error, got %v", err)
	}
	if len(repo.saveIDs) != 0 {
		t.Fatalf("unexpected ImageSave call: %v", repo.saveIDs)
	}
}

func TestExportImageReturnsDockerStream(t *testing.T) {
	archive := []byte("tar-archive-bytes")
	repo := &transferRepository{saveBody: io.NopCloser(strings.NewReader(string(archive)))}
	reader, err := NewImageService(repo, cache.New()).ExportImage(context.Background(), "  nginx:latest  ")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(archive) {
		t.Fatalf("got %q", got)
	}
	if len(repo.saveIDs) != 1 || repo.saveIDs[0] != "nginx:latest" {
		t.Fatalf("unexpected save ids %v", repo.saveIDs)
	}
}

func TestImportImageParsesJSONLinesAndInvalidatesCache(t *testing.T) {
	body := strings.Join([]string{
		`{"stream":"Loaded image: app:latest\n"}`,
		``,
		`{"status":"Loading layer"}`,
		`{"stream":"Loaded image ID: sha256:abcd\n"}`,
	}, "\n")
	repo := &transferRepository{
		loadResp: types.ImageLoadResponse{Body: io.NopCloser(strings.NewReader(body))},
	}
	c := cache.New()
	c.SetImages(nil)
	messages, err := NewImageService(repo, c).ImportImage(context.Background(), strings.NewReader("tar-input"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Loaded image: app:latest", "Loading layer", "Loaded image ID: sha256:abcd"}
	if strings.Join(messages, "|") != strings.Join(want, "|") {
		t.Fatalf("messages=%v want=%v", messages, want)
	}
	if string(repo.loadInput) != "tar-input" || repo.loadQuiet {
		t.Fatalf("input=%q quiet=%v", repo.loadInput, repo.loadQuiet)
	}
	if _, _, ok := c.GetImages(); ok {
		t.Fatal("image cache was not invalidated")
	}
}

func TestImportImageReturnsDockerErrorPayload(t *testing.T) {
	for _, tt := range []struct {
		name, body, wantErr string
	}{
		{"error field", `{"stream":"Loading"}` + "\n" + `{"error":"invalid tar header"}`, "invalid tar header"},
		{"error detail", `{"errorDetail":{"message":"layer checksum mismatch"}}`, "layer checksum mismatch"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &transferRepository{
				loadResp: types.ImageLoadResponse{Body: io.NopCloser(strings.NewReader(tt.body))},
			}
			c := cache.New()
			c.SetImages(nil)
			messages, err := NewImageService(repo, c).ImportImage(context.Background(), strings.NewReader("x"))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err=%v messages=%v", err, messages)
			}
			if _, _, ok := c.GetImages(); ok {
				t.Fatal("image cache was not invalidated")
			}
		})
	}
}

func TestImportImageHandlesPlainTextResponse(t *testing.T) {
	repo := &transferRepository{
		loadResp: types.ImageLoadResponse{Body: io.NopCloser(strings.NewReader("Loaded image: app\nLoading layer: 1\n\n"))},
	}
	messages, err := NewImageService(repo, cache.New()).ImportImage(context.Background(), strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(messages, "|") != "Loaded image: app|Loading layer: 1" {
		t.Fatalf("messages=%v", messages)
	}
}

func TestImportImageRejectsNilInput(t *testing.T) {
	repo := &transferRepository{}
	messages, err := NewImageService(repo, cache.New()).ImportImage(context.Background(), nil)
	if err == nil || messages != nil {
		t.Fatalf("messages=%v err=%v", messages, err)
	}
}
