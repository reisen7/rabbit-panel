package config

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"

	model "rabbit-panel/model/container"
	dockerrepo "rabbit-panel/repository/docker"
	containersvc "rabbit-panel/service/container"
)

type closeRecreationDocker struct {
	dockerrepo.Repository
	inspect types.ContainerJSON
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	settled atomic.Bool
}

func (d *closeRecreationDocker) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	return d.inspect, nil
}

func (d *closeRecreationDocker) ImageInspectWithRaw(context.Context, string) (types.ImageInspect, []byte, error) {
	return types.ImageInspect{ID: "sha256:old"}, nil, nil
}

func (d *closeRecreationDocker) ContainerRename(context.Context, string, string) error {
	return nil
}

func (d *closeRecreationDocker) ContainerCreate(ctx context.Context, _ *container.Config, _ *container.HostConfig, _ *network.NetworkingConfig, _ interface{}, _ string) (container.CreateResponse, error) {
	d.once.Do(func() { close(d.entered) })
	select {
	case <-ctx.Done():
		return container.CreateResponse{}, ctx.Err()
	case <-d.release:
		return container.CreateResponse{ID: "replacement"}, nil
	}
}

func (d *closeRecreationDocker) ContainerRemove(context.Context, string, container.RemoveOptions) error {
	d.settled.Store(true)
	return nil
}

type closeTrackingConn struct {
	net.Conn
	once    sync.Once
	onClose func()
}

func (c *closeTrackingConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.onClose)
	return err
}

// newCloseTrackingDockerClient returns a real Docker client with an idle
// connection to a stub server, plus a channel closed when that connection is
// released by Docker.Close.
func newCloseTrackingDockerClient(t *testing.T) (*client.Client, <-chan struct{}) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.44")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("OK"))
		}
	}))
	t.Cleanup(server.Close)

	closed := make(chan struct{})
	var closeOnce sync.Once
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &closeTrackingConn{Conn: conn, onClose: func() {
				closeOnce.Do(func() { close(closed) })
			}}, nil
		},
	}
	host := "tcp://" + strings.TrimPrefix(server.URL, "http://")
	cli, err := client.NewClientWithOpts(
		client.WithHost(host),
		client.WithHTTPClient(&http.Client{Transport: transport}),
		client.WithVersion("1.44"),
	)
	if err != nil {
		t.Fatalf("create docker client: %v", err)
	}
	if _, err := cli.Ping(context.Background()); err != nil {
		t.Fatalf("ping stub docker server: %v", err)
	}
	return cli, closed
}

func TestAppCloseWithExpiredContextStillWaitsForRecreationDrain(t *testing.T) {
	inspect := types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID:         "original",
			Name:       "/web",
			State:      &types.ContainerState{Running: false},
			HostConfig: &container.HostConfig{},
		},
		Config: &container.Config{Image: "fixture:1", Cmd: []string{"old"}},
	}
	inspect.Image = "sha256:old"
	docker := &closeRecreationDocker{
		inspect: inspect,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc := containersvc.New(docker, nil)

	recreationDone := make(chan error, 1)
	go func() {
		result, err := svc.SaveConfig(context.Background(), model.ContainerConfigRequest{
			ContainerID:     "original",
			Revision:        containersvc.ConfigRevision(inspect),
			ConfirmRecreate: true,
			Changes:         model.ContainerChanges{Cmd: []string{"new"}},
		}, containersvc.SaveChanges, nil)
		if err == nil && !result.Recreated {
			err = context.DeadlineExceeded
		}
		recreationDone <- err
	}()

	select {
	case <-docker.entered:
	case err := <-recreationDone:
		t.Fatalf("recreation finished before reaching creation gate: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("recreation did not reach creation gate")
	}

	dockerClient, dockerClosed := newCloseTrackingDockerClient(t)
	expiredCtx, cancel := context.WithCancel(context.Background())
	cancel()
	app := &App{ContainerService: svc, Docker: dockerClient}
	closeDone := make(chan struct{})
	go func() {
		app.Close(expiredCtx)
		close(closeDone)
	}()

	select {
	case <-closeDone:
		t.Fatal("App.Close returned before in-flight recreation drained")
	case <-dockerClosed:
		t.Fatal("Docker.Close ran before in-flight recreation finished")
	case <-time.After(50 * time.Millisecond):
	}

	close(docker.release)
	select {
	case err := <-recreationDone:
		if err != nil {
			t.Fatalf("recreation failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recreation did not finish after release")
	}
	if !docker.settled.Load() {
		t.Fatal("recreation finished without completing its cleanup phase")
	}
	select {
	case <-closeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("App.Close did not return after recreation drained")
	}
	select {
	case <-dockerClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("Docker.Close did not release the idle Docker connection after recreation drained")
	}
}
