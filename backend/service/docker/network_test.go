package docker

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
)

type networkFakeRepository struct {
	dockerrepo.Repository

	networks        []types.NetworkResource
	listErr         error
	listCalled      bool
	containers      []types.Container
	containerErr    error
	containerAll    bool
	inspectResp     types.NetworkResource
	inspectErr      error
	inspectID       string
	inspectVerbose  bool
	createName      string
	createOpts      *types.NetworkCreate
	createErr       error
	removeID        string
	removeErr       error
	pruneFilters    filters.Args
	pruneReport     types.NetworksPruneReport
	pruneErr        error
	pruneCalled     bool
	connectArgs     []string
	connectErr      error
	disconnectArgs  []string
	disconnectForce bool
	disconnectErr   error
}

func (r *networkFakeRepository) NetworkList(_ context.Context, _ types.NetworkListOptions) ([]types.NetworkResource, error) {
	r.listCalled = true
	return r.networks, r.listErr
}

func (r *networkFakeRepository) ContainerList(_ context.Context, opts types.ContainerListOptions) ([]types.Container, error) {
	r.containerAll = opts.All
	return r.containers, r.containerErr
}

func (r *networkFakeRepository) NetworkInspect(_ context.Context, id string, opts types.NetworkInspectOptions) (types.NetworkResource, error) {
	r.inspectID = id
	r.inspectVerbose = opts.Verbose
	return r.inspectResp, r.inspectErr
}

func (r *networkFakeRepository) NetworkCreate(_ context.Context, name string, opts types.NetworkCreate) (types.NetworkCreateResponse, error) {
	r.createName = name
	r.createOpts = &opts
	return types.NetworkCreateResponse{}, r.createErr
}

func (r *networkFakeRepository) NetworkRemove(_ context.Context, id string) error {
	r.removeID = id
	return r.removeErr
}

func (r *networkFakeRepository) NetworksPrune(_ context.Context, pruneFilters filters.Args) (types.NetworksPruneReport, error) {
	r.pruneCalled = true
	r.pruneFilters = pruneFilters
	return r.pruneReport, r.pruneErr
}

func (r *networkFakeRepository) NetworkConnect(_ context.Context, networkID, containerID string, _ *network.EndpointSettings) error {
	r.connectArgs = []string{networkID, containerID}
	return r.connectErr
}

func (r *networkFakeRepository) NetworkDisconnect(_ context.Context, networkID, containerID string, force bool) error {
	r.disconnectArgs = []string{networkID, containerID}
	r.disconnectForce = force
	return r.disconnectErr
}

func TestListNetworksMapsMetadataUsageAndSortsContainers(t *testing.T) {
	repo := &networkFakeRepository{
		networks: []types.NetworkResource{
			{
				ID: "aaaaaaaaaaaa1111bbbb", Name: "app-net", Driver: "bridge", Scope: "local",
				Internal: false, Attachable: true, Created: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
				IPAM: network.IPAM{Config: []network.IPAMConfig{
					{Subnet: "172.18.0.0/16", Gateway: "172.18.0.1"},
					{Subnet: "10.0.0.0/24", Gateway: "10.0.0.1"},
				}},
			},
			{
				ID: "cccccccccccc2222dddd", Name: "empty-net", Driver: "overlay", Scope: "swarm",
				Internal: true, Created: time.Date(2024, 2, 3, 4, 5, 6, 0, time.UTC),
			},
		},
		containers: []types.Container{
			{ID: "bbbbbbbbbbbb2222cccc", NetworkSettings: &types.SummaryNetworkSettings{Networks: map[string]*network.EndpointSettings{"app-net": {}, "other-net": {}}}},
			{ID: "aaaaaaaaaaaa1111eeee", NetworkSettings: &types.SummaryNetworkSettings{Networks: map[string]*network.EndpointSettings{"app-net": {}}}},
			{ID: "shortid", NetworkSettings: &types.SummaryNetworkSettings{Networks: map[string]*network.EndpointSettings{"app-net": {}}}},
			{ID: "nil-settings", NetworkSettings: nil},
		},
	}
	got, err := NewNetworkService(repo).ListNetworks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !repo.listCalled || !repo.containerAll {
		t.Fatalf("listCalled=%v containerAll=%v", repo.listCalled, repo.containerAll)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d; want 2", len(got))
	}
	app := got[0]
	if app.ID != "aaaaaaaaaaaa" || app.Name != "app-net" || app.Driver != "bridge" ||
		app.Scope != "local" || app.Internal || !app.Attachable ||
		app.Subnet != "172.18.0.0/16" || app.Gateway != "172.18.0.1" ||
		app.Created != "2024-01-02 03:04:05" {
		t.Fatalf("unexpected app-net info: %+v", app)
	}
	if app.ContainerCount != 3 || !app.InUse ||
		!reflect.DeepEqual(app.Containers, []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb", "shortid"}) {
		t.Fatalf("unexpected app-net containers: %+v", app)
	}
	empty := got[1]
	if empty.ID != "cccccccccccc" || !empty.Internal || empty.Subnet != "" || empty.Gateway != "" ||
		empty.ContainerCount != 0 || empty.InUse || len(empty.Containers) != 0 || empty.Created != "2024-02-03 04:05:06" {
		t.Fatalf("unexpected empty-net info: %+v", empty)
	}
}

func TestListNetworksIgnoresContainerLookupFailureAndPropagatesListError(t *testing.T) {
	repo := &networkFakeRepository{
		networks: []types.NetworkResource{{
			ID: "aaaaaaaaaaaa1111bbbb", Name: "solo", Driver: "bridge", Scope: "local",
			Created: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
		}},
		containerErr: errors.New("containers unavailable"),
	}
	got, err := NewNetworkService(repo).ListNetworks(context.Background())
	if err != nil || len(got) != 1 || got[0].Name != "solo" || got[0].ContainerCount != 0 || got[0].InUse {
		t.Fatalf("got=%+v err=%v", got, err)
	}

	listCause := errors.New("network list unavailable")
	got, err = NewNetworkService(&networkFakeRepository{listErr: listCause}).ListNetworks(context.Background())
	if !errors.Is(err, listCause) || got != nil {
		t.Fatalf("list error: got=%v err=%v", got, err)
	}
}

func TestCreateNetworkForwardsDriverAndOptionalIPAM(t *testing.T) {
	repo := &networkFakeRepository{}
	svc := NewNetworkService(repo)
	req := &model.CreateNetworkRequest{
		Name: "vlan", Driver: "macvlan", Subnet: "192.168.50.0/24", Gateway: "192.168.50.1",
		Internal: true, Attachable: true, Labels: map[string]string{"env": "test"},
	}
	if err := svc.CreateNetwork(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if repo.createName != "vlan" || repo.createOpts == nil || repo.createOpts.Driver != "macvlan" ||
		!repo.createOpts.Internal || !repo.createOpts.Attachable ||
		!reflect.DeepEqual(repo.createOpts.Labels, req.Labels) || repo.createOpts.IPAM == nil ||
		len(repo.createOpts.IPAM.Config) != 1 ||
		repo.createOpts.IPAM.Config[0].Subnet != "192.168.50.0/24" ||
		repo.createOpts.IPAM.Config[0].Gateway != "192.168.50.1" {
		t.Fatalf("create opts = %+v", repo.createOpts)
	}

	repo = &networkFakeRepository{}
	if err := NewNetworkService(repo).CreateNetwork(context.Background(), &model.CreateNetworkRequest{
		Name: "plain", Driver: "bridge", Gateway: "172.20.0.1",
	}); err != nil {
		t.Fatal(err)
	}
	if repo.createOpts == nil || repo.createOpts.Driver != "bridge" || repo.createOpts.IPAM != nil {
		t.Fatalf("gateway without subnet must not set IPAM: %+v", repo.createOpts)
	}

	createCause := errors.New("network already exists")
	if err := NewNetworkService(&networkFakeRepository{createErr: createCause}).CreateNetwork(context.Background(), req); !errors.Is(err, createCause) {
		t.Fatalf("create err = %v", err)
	}
}

func TestPruneAndRemoveNetworkForwardOptionsAndErrors(t *testing.T) {
	repo := &networkFakeRepository{
		pruneReport: types.NetworksPruneReport{NetworksDeleted: []string{"old-net"}},
	}
	got, err := NewNetworkService(repo).PruneNetworks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !repo.pruneCalled || repo.pruneFilters.Len() != 0 {
		t.Fatalf("prune filters = %+v", repo.pruneFilters)
	}
	if !reflect.DeepEqual(got.NetworksDeleted, []string{"old-net"}) {
		t.Fatalf("prune result = %+v", got)
	}

	repo = &networkFakeRepository{}
	got, err = NewNetworkService(repo).PruneNetworks(context.Background())
	if err != nil || got.NetworksDeleted == nil || len(got.NetworksDeleted) != 0 {
		t.Fatalf("nil report normalized: got=%+v err=%v", got, err)
	}

	pruneCause := errors.New("prune failed")
	if got, err := NewNetworkService(&networkFakeRepository{pruneErr: pruneCause}).PruneNetworks(context.Background()); !errors.Is(err, pruneCause) || got != nil {
		t.Fatalf("prune error: got=%v err=%v", got, err)
	}

	repo = &networkFakeRepository{}
	if err := NewNetworkService(repo).RemoveNetwork(context.Background(), "net-1"); err != nil {
		t.Fatal(err)
	}
	if repo.removeID != "net-1" {
		t.Fatalf("remove id = %q", repo.removeID)
	}

	removeCause := errors.New("network has active endpoints")
	if err := NewNetworkService(&networkFakeRepository{removeErr: removeCause}).RemoveNetwork(context.Background(), "net-1"); !errors.Is(err, removeCause) {
		t.Fatalf("remove err = %v", err)
	}
}

func TestInspectNetworkMapsDetailAndConnectedContainers(t *testing.T) {
	repo := &networkFakeRepository{
		inspectResp: types.NetworkResource{
			ID: "full-network-id-123456", Name: "app-net", Driver: "bridge", Scope: "local",
			Internal: true, Attachable: true, Created: time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC),
			IPAM:    network.IPAM{Config: []network.IPAMConfig{{Subnet: "172.18.0.0/16", Gateway: "172.18.0.1"}}},
			Options: map[string]string{"com.docker.network.bridge.name": "br0"},
			Labels:  map[string]string{"app": "demo"},
			Containers: map[string]types.EndpointResource{
				"ffffffffffff3333aaaa": {Name: "/web", IPv4Address: "172.18.0.2/16", MacAddress: "02:42:ac:12:00:02"},
				"aaaaaaaaaaaa1111bbbb": {Name: "/api", IPv4Address: "172.18.0.3/16", MacAddress: "02:42:ac:12:00:03"},
				"cccccccccccc2222dddd": {Name: "", IPv4Address: "172.18.0.4/16", MacAddress: "02:42:ac:12:00:04"},
			},
		},
	}
	got, err := NewNetworkService(repo).InspectNetwork(context.Background(), "app-net")
	if err != nil {
		t.Fatal(err)
	}
	if repo.inspectID != "app-net" || !repo.inspectVerbose {
		t.Fatalf("inspect args id=%q verbose=%v", repo.inspectID, repo.inspectVerbose)
	}
	if got.ID != "full-network-id-123456" || got.Name != "app-net" || got.Driver != "bridge" ||
		got.Subnet != "172.18.0.0/16" || got.Gateway != "172.18.0.1" ||
		got.Created != "2024-03-04 05:06:07" || !got.Internal || !got.Attachable {
		t.Fatalf("unexpected detail: %+v", got)
	}
	if !reflect.DeepEqual(got.Options, map[string]string{"com.docker.network.bridge.name": "br0"}) ||
		!reflect.DeepEqual(got.Labels, map[string]string{"app": "demo"}) || got.IPAM == nil {
		t.Fatalf("unexpected detail metadata: %+v", got)
	}
	if got.ContainerCount != 3 || !got.InUse ||
		!reflect.DeepEqual(got.Containers, []string{"aaaaaaaaaaaa", "cccccccccccc", "ffffffffffff"}) {
		t.Fatalf("unexpected detail containers: %+v", got.Containers)
	}
	wantConnected := []model.ConnectedContainer{
		{ID: "aaaaaaaaaaaa", Name: "api", IPAddress: "172.18.0.3/16", MacAddress: "02:42:ac:12:00:03"},
		{ID: "cccccccccccc", Name: "cccccccccccc", IPAddress: "172.18.0.4/16", MacAddress: "02:42:ac:12:00:04"},
		{ID: "ffffffffffff", Name: "web", IPAddress: "172.18.0.2/16", MacAddress: "02:42:ac:12:00:02"},
	}
	if !reflect.DeepEqual(got.ConnectedContainers, wantConnected) {
		t.Fatalf("connected containers = %+v; want %+v", got.ConnectedContainers, wantConnected)
	}

	empty := &networkFakeRepository{
		inspectResp: types.NetworkResource{
			ID: "full-network-id-123456", Name: "empty", Driver: "bridge", Scope: "local",
			Created: time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC),
		},
	}
	emptyDetail, err := NewNetworkService(empty).InspectNetwork(context.Background(), "empty")
	if err != nil || emptyDetail.ContainerCount != 0 || emptyDetail.InUse ||
		len(emptyDetail.Containers) != 0 || len(emptyDetail.ConnectedContainers) != 0 ||
		emptyDetail.Subnet != "" || emptyDetail.Gateway != "" {
		t.Fatalf("empty detail = %+v err=%v", emptyDetail, err)
	}

	inspectCause := errors.New("network not found")
	if got, err := NewNetworkService(&networkFakeRepository{inspectErr: inspectCause}).InspectNetwork(context.Background(), "missing"); !errors.Is(err, inspectCause) || got != nil {
		t.Fatalf("inspect error: got=%v err=%v", got, err)
	}
}

func TestConnectAndDisconnectNetworkForwardArgumentsAndErrors(t *testing.T) {
	repo := &networkFakeRepository{}
	svc := NewNetworkService(repo)
	if err := svc.ConnectNetwork(context.Background(), "net-1", "container-1"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(repo.connectArgs, []string{"net-1", "container-1"}) {
		t.Fatalf("connect args = %v", repo.connectArgs)
	}

	connectCause := errors.New("endpoint exists")
	if err := NewNetworkService(&networkFakeRepository{connectErr: connectCause}).ConnectNetwork(context.Background(), "net-1", "container-1"); !errors.Is(err, connectCause) {
		t.Fatalf("connect err = %v", err)
	}

	if err := svc.DisconnectNetwork(context.Background(), "net-1", "container-1", true); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(repo.disconnectArgs, []string{"net-1", "container-1"}) || !repo.disconnectForce {
		t.Fatalf("disconnect args=%v force=%v", repo.disconnectArgs, repo.disconnectForce)
	}

	disconnectCause := errors.New("not connected")
	if err := NewNetworkService(&networkFakeRepository{disconnectErr: disconnectCause}).DisconnectNetwork(context.Background(), "net-1", "container-1", false); !errors.Is(err, disconnectCause) {
		t.Fatalf("disconnect err = %v", err)
	}
}
