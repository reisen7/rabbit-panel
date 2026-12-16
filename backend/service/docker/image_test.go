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
