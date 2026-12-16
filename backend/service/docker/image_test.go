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
	closed bool
}

func (r *pullRepository) ImagePull(context.Context, string, types.ImagePullOptions) (io.ReadCloser, error) {
	return r, nil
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
