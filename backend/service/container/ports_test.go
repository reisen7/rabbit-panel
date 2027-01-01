package container

import (
	"context"
	"slices"
	"testing"

	"github.com/docker/docker/api/types"

	dockerrepo "rabbit-panel/repository/docker"
)

type portListDocker struct {
	dockerrepo.Repository
	containers []types.Container
}

func (d *portListDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return d.containers, nil
}

func TestListPortMappingsEmptyReturnsNonNilSlice(t *testing.T) {
	svc := New(&portListDocker{}, nil)
	got, err := svc.ListPortMappings(context.Background())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("ports=%#v err=%v", got, err)
	}
}

func TestListPortMappingsClassifiesVisibilitySkipsUnpublishedAndDeduplicates(t *testing.T) {
	docker := &portListDocker{containers: []types.Container{
		{
			ID:    "1234567890abcdef",
			Names: []string{"/web"},
			Image: "nginx:latest",
			State: "running",
			Ports: []types.Port{
				{IP: "0.0.0.0", PublicPort: 8080, PrivatePort: 80, Type: "TCP"},
				{IP: "0.0.0.0", PublicPort: 8080, PrivatePort: 80, Type: "TCP"},
				{IP: "::", PublicPort: 8080, PrivatePort: 80, Type: "tcp"},
				{IP: "127.0.0.1", PublicPort: 5432, PrivatePort: 5432, Type: "tcp"},
				{IP: "10.0.0.2", PublicPort: 8443, PrivatePort: 443, Type: ""},
				{IP: "", PublicPort: 9000, PrivatePort: 9000, Type: "udp"},
				{IP: "0.0.0.0", PublicPort: 0, PrivatePort: 80, Type: "tcp"},
			},
		},
	}}
	got, err := New(docker, nil).ListPortMappings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		hostIP   string
		hostPort uint16
		protocol string
		public   bool
	}{
		{"127.0.0.1", 5432, "tcp", false},
		{"0.0.0.0", 8080, "tcp", true},
		{"::", 8080, "tcp", true},
		{"10.0.0.2", 8443, "tcp", false},
		{"", 9000, "udp", true},
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d mappings, got %d: %+v", len(want), len(got), got)
	}
	for i, w := range want {
		g := got[i]
		if g.HostIP != w.hostIP || g.HostPort != w.hostPort || g.Protocol != w.protocol || g.Public != w.public {
			t.Fatalf("mapping[%d] = %+v, want %+v", i, g, w)
		}
		if g.ContainerID != "1234567890ab" || g.ContainerName != "web" || g.ContainerState != "running" || g.Image != "nginx:latest" {
			t.Fatalf("mapping[%d] container fields = %+v", i, g)
		}
	}
}

func TestListPortMappingsSortsDeterministicallyAndFallsBackToContainerID(t *testing.T) {
	docker := &portListDocker{containers: []types.Container{
		{
			ID:    "bbbbbbbbbbbb",
			Names: []string{"/zeta"},
			Ports: []types.Port{{IP: "0.0.0.0", PublicPort: 80, PrivatePort: 8080, Type: "tcp"}},
		},
		{
			ID:    "aaaaaaaaaaaa",
			Names: nil,
			Ports: []types.Port{{IP: "127.0.0.1", PublicPort: 80, PrivatePort: 8080, Type: "tcp"}},
		},
	}}
	got, err := New(docker, nil).ListPortMappings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(got))
	for _, item := range got {
		names = append(names, item.ContainerName)
	}
	if !slices.Equal(names, []string{"aaaaaaaaaaaa", "zeta"}) {
		t.Fatalf("container order = %v", names)
	}
}
