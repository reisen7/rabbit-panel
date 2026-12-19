package container

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"

	model "rabbit-panel/model/container"
	dockerrepo "rabbit-panel/repository/docker"
)

type configDocker struct {
	dockerrepo.Repository
	inspect types.ContainerJSON
	events  []string
	fail    []string
	update  container.UpdateConfig
	config  *container.Config
	host    *container.HostConfig
	net     *network.NetworkingConfig
}

func configFixture() *configDocker {
	host := &container.HostConfig{
		NetworkMode:   "frontend",
		Binds:         []string{"/srv:/app:ro,z"},
		RestartPolicy: container.RestartPolicy{Name: "on-failure", MaximumRetryCount: 3},
		Mounts: []mount.Mount{{
			Type: mount.TypeVolume, Source: "data", Target: "/data",
			VolumeOptions: &mount.VolumeOptions{NoCopy: true},
		}},
		Resources:    container.Resources{Memory: 128 << 20, CPUPeriod: 50000, CPUQuota: 75000},
		PortBindings: nat.PortMap{"53/udp": {{HostIP: "127.0.0.1", HostPort: "5353"}}},
	}
	return &configDocker{inspect: types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID: "original", Name: "/web", State: &types.ContainerState{Running: true}, HostConfig: host,
		},
		Config: &container.Config{
			Image: "fixture:1", Tty: true, Cmd: []string{"a b"},
			Env: []string{"A=a=b"}, Labels: map[string]string{"test": "kept"},
		},
		NetworkSettings: &types.NetworkSettings{Networks: map[string]*network.EndpointSettings{
			"frontend": {Aliases: []string{"app"}, EndpointID: "dynamic"},
		}},
	}}
}

func (d *configDocker) event(e string) error {
	d.events = append(d.events, e)
	if slices.Contains(d.fail, e) {
		return errors.New(e)
	}
	return nil
}

func (d *configDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	if id == "replacement" {
		if err := d.event("inspect:replacement"); err != nil {
			return types.ContainerJSON{}, err
		}
	}
	return d.inspect, nil
}

func (d *configDocker) ImageInspectWithRaw(context.Context, string) (types.ImageInspect, []byte, error) {
	return types.ImageInspect{}, nil, nil
}

func (d *configDocker) ContainerRename(_ context.Context, id, name string) error {
	if strings.Contains(name, "-backup-") {
		name = "backup"
	}
	return d.event("rename:" + name)
}

func (d *configDocker) ContainerStart(_ context.Context, id string, _ container.StartOptions) error {
	return d.event("start:" + id)
}

func (d *configDocker) ContainerStop(_ context.Context, id string, _ *int) error {
	return d.event("stop:" + id)
}

func (d *configDocker) ContainerRemove(_ context.Context, id string, o container.RemoveOptions) error {
	if o.RemoveVolumes {
		panic("volumes must not be removed")
	}
	return d.event("remove:" + id)
}

func (d *configDocker) ContainerCreate(_ context.Context, c *container.Config, h *container.HostConfig, n *network.NetworkingConfig, _ interface{}, name string) (container.CreateResponse, error) {
	d.config, d.host, d.net = c, h, n
	if err := d.event("create:" + name); err != nil {
		return container.CreateResponse{}, err
	}
	return container.CreateResponse{ID: "replacement"}, nil
}

func (d *configDocker) ContainerUpdate(_ context.Context, id string, u container.UpdateConfig) (container.ContainerUpdateOKBody, error) {
	d.update = u
	return container.ContainerUpdateOKBody{}, d.event("update")
}

func (d *configDocker) save(p model.ContainerChanges, confirm bool) (model.ConfigResult, error) {
	req := model.ContainerConfigRequest{ContainerID: d.inspect.ID, Revision: ConfigRevision(d.inspect), Changes: p, ConfirmRecreate: confirm}
	return New(d, nil).SaveConfig(context.Background(), req, SaveChanges, nil)
}

func TestConfig_LiveUpdateUsesExistingCPUPeriodAndConvertsMiB(t *testing.T) {
	d := configFixture()
	if ConfigCPUs(d.inspect.HostConfig) != 1.5 {
		t.Fatal("quota not reflected")
	}
	name, mem, cpu := "edited", int64(256), 0.75
	p := model.ContainerChanges{Name: &name, Memory: &mem, CPUs: &cpu}
	r, err := d.save(p, false)
	if err != nil || r.Recreated || !slices.Equal(d.events, []string{"rename:edited", "update"}) || d.update.Memory != 256<<20 || d.update.CPUQuota != 37500 || d.update.RestartPolicy.Name != "" {
		t.Fatalf("%v %v %+v", err, d.events, d.update)
	}
}

func TestConfig_LiveUpdateFailureUndoesRename(t *testing.T) {
	d := configFixture()
	name, mem := "edited", int64(256)
	p := model.ContainerChanges{Name: &name, Memory: &mem}
	d.fail = []string{"update"}
	if _, err := d.save(p, false); err == nil || !slices.Equal(d.events, []string{"rename:edited", "update", "rename:web"}) {
		t.Fatalf("%v %v", err, d.events)
	}
}

func TestConfig_LiveUpdatePreservesNanoCPUFormat(t *testing.T) {
	d := configFixture()
	cpu := 0.75
	p := model.ContainerChanges{CPUs: &cpu}
	d.inspect.HostConfig.Resources = container.Resources{NanoCPUs: 1e9}
	if _, err := d.save(p, false); err != nil || d.update.NanoCPUs != 750000000 || d.update.CPUQuota != 0 {
		t.Fatal("NanoCPUs not preserved")
	}
}

func TestConfig_RejectsUnconfirmedOrInvalidChangesBeforeMutation(t *testing.T) {
	zero := int64(0)
	for _, p := range []model.ContainerChanges{{Memory: &zero}, {Env: []model.EnvVar{}}, {Cmd: []string{}}, {Ports: []model.PortMapping{}}} {
		d := configFixture()
		if _, err := d.save(p, false); err == nil || len(d.events) != 0 {
			t.Fatal("missing confirmation")
		}
	}
	for _, p := range []model.ContainerChanges{
		{Ports: []model.PortMapping{{Container: "81/tcp", Host: "99999"}}},
		{Ports: []model.PortMapping{{Container: "81/udp", HostIP: "bad"}}},
		{Volumes: []model.VolumeMapping{{Host: "/a", Container: "/a"}, {Host: "/b", Container: "/a"}}},
		{Env: []model.EnvVar{{Key: "A"}, {Key: "A"}}},
	} {
		d := configFixture()
		if _, err := d.save(p, true); err == nil || len(d.events) != 0 {
			t.Fatal("invalid data not rejected")
		}
	}
}

func TestConfig_BothSaveModesRejectPanelRecreation(t *testing.T) {
	d := configFixture()
	d.inspect.Config.Image = "reisen7/rabbit-panel:latest"
	if _, err := d.save(model.ContainerChanges{Cmd: []string{"test"}}, true); err == nil || len(d.events) != 0 {
		t.Fatal("self rebuild")
	}
	req := model.ContainerConfigRequest{ContainerID: d.inspect.ID, ConfirmRecreate: true}
	if _, err := New(d, nil).SaveConfig(context.Background(), req, LegacyRecreate, nil); err == nil || len(d.events) != 0 {
		t.Fatal("legacy self rebuild")
	}
}

func TestConfig_StaleRevisionFailsBeforeMutation(t *testing.T) {
	d := configFixture()
	req := model.ContainerConfigRequest{ContainerID: d.inspect.ID, Revision: "stale"}
	if _, err := New(d, nil).SaveConfig(context.Background(), req, SaveChanges, nil); err == nil || !strings.Contains(err.Error(), "重新打开") || len(d.events) != 0 {
		t.Fatal("stale revision accepted")
	}
}

func TestConfig_RecreationPreservesStoppedStateAndUnchangedSettings(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	d.inspect.Mounts = []types.MountPoint{{Type: mount.TypeVolume, Name: "anonymous", Destination: "/logs", RW: true}}
	zero := int64(0)
	r, err := d.save(model.ContainerChanges{Memory: &zero, Env: []model.EnvVar{}, Ports: []model.PortMapping{
		{Container: "53/udp", HostIP: "127.0.0.1", Host: "5353"}, {Container: "53/udp", HostIP: "::1", Host: "5354"},
	}}, true)
	if err != nil || !r.Recreated || !slices.Equal(d.events, []string{"rename:backup", "create:web", "remove:original"}) {
		t.Fatalf("%v %v", err, d.events)
	}
	h, c, n := d.host, d.config, d.net.EndpointsConfig["frontend"]
	if h.Memory != 0 || h.RestartPolicy.MaximumRetryCount != 3 || h.Binds[0] != "/srv:/app:ro,z" || h.Mounts[1].Source != "anonymous" || !h.Mounts[0].VolumeOptions.NoCopy {
		t.Fatalf("lost host config %+v", h)
	}
	if !c.Tty || c.Cmd[0] != "a b" || c.Labels["test"] != "kept" || !slices.Equal(c.Env, []string{"A"}) || n.Aliases[0] != "app" || n.EndpointID != "" {
		t.Fatal("config not preserved")
	}
	if len(h.PortBindings["53/udp"]) != 2 || h.PortBindings["53/udp"][1].HostIP != "::1" || len(d.inspect.HostConfig.PortBindings["53/udp"]) != 1 {
		t.Fatal("lost or mutated binding")
	}
}

func TestConfig_AppliesExplicitMountCommandAndSecurityEdits(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	vols, err := ConfigVolumes(d.inspect)
	if err != nil {
		t.Fatal(err)
	}
	vols[0].Mode = "rw"
	vols[1].Mode = "ro"
	flag := true
	p := model.ContainerChanges{Volumes: vols, Privileged: &flag, CapDrop: []string{"ALL"}, Cmd: []string{"echo", "hello world"}, Ports: []model.PortMapping{}}
	_, err = d.save(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if !d.host.Privileged || d.host.CapDrop[0] != "ALL" || d.config.Cmd[1] != "hello world" || len(d.host.PortBindings) != 0 {
		t.Fatal("security, command or port changes lost")
	}
	if d.host.Binds[0] != "/srv:/app:z" || !d.host.Mounts[0].ReadOnly || !d.host.Mounts[0].VolumeOptions.NoCopy {
		t.Fatalf("edits not applied: %v %+v", err, d.host)
	}
}

func TestConfig_RecreationRestoresNameAndRunningStateOnFailure(t *testing.T) {
	for _, tc := range []struct{ fail, expected string }{
		{"rename:backup", "stop:original rename:backup start:original"},
		{"create:web", "stop:original rename:backup create:web rename:web start:original"},
		{"start:replacement", "stop:original rename:backup create:web start:replacement remove:replacement rename:web start:original"},
		{"inspect:replacement", "stop:original rename:backup create:web start:replacement inspect:replacement remove:replacement rename:web start:original"},
	} {
		d := configFixture()
		d.fail = []string{tc.fail}
		_, err := d.save(model.ContainerChanges{Cmd: []string{"new"}}, true)
		if err == nil || !strings.Contains(err.Error(), "已恢复") || strings.Join(d.events, " ") != tc.expected {
			t.Fatalf("%s: %v %v", tc.fail, err, d.events)
		}
	}
}

func TestConfig_ReportsFailureToRestartOriginal(t *testing.T) {
	d := configFixture()
	d.fail = []string{"create:web", "start:original"}
	if _, err := d.save(model.ContainerChanges{Cmd: []string{"new"}}, true); err == nil || !strings.Contains(err.Error(), "回滚未完成") {
		t.Fatal("rollback failure hidden")
	}
}

func TestConfig_EmptyPatchDoesNotMutateContainer(t *testing.T) {
	d := configFixture()
	if _, err := d.save(model.ContainerChanges{}, false); err == nil || len(d.events) > 0 {
		t.Fatalf("expected no mutations: %v %v", err, d.events)
	}
}

func TestConfig_RecreationClearsCPUWithoutChangingMemory(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	zero := 0.0
	_, err := d.save(model.ContainerChanges{CPUs: &zero}, true)
	if err != nil {
		t.Fatal(err)
	}
	if d.host.CPUQuota != 0 || d.host.CPUPeriod != 0 || d.host.NanoCPUs != 0 || d.host.Memory != d.inspect.HostConfig.Memory {
		t.Fatalf("recreated resources: %+v", d.host.Resources)
	}
}

func TestConfig_StoppedContainerRemainsStoppedWhenCreationFails(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	d.fail = []string{"create:web"}
	_, err := d.save(model.ContainerChanges{Cmd: []string{"new"}}, true)
	if err == nil || !slices.Equal(d.events, []string{"rename:backup", "create:web", "rename:web"}) {
		t.Fatalf("unexpected rollback: %v %v", err, d.events)
	}
}

func TestConfig_BackupCleanupFailureWarnsWithoutRemovingReplacement(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	d.fail = []string{"remove:original"}
	result, err := d.save(model.ContainerChanges{Cmd: []string{"new"}}, true)
	if err != nil || !result.Recreated || result.ContainerID != "replacement" || result.Warning == "" ||
		!slices.Equal(d.events, []string{"rename:backup", "create:web", "remove:original"}) {
		t.Fatalf("unexpected cleanup: %v %+v %v", err, result, d.events)
	}
}

func TestConfig_LegacyRecreationPreservesBindingAddressAndProtocol(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	req := model.ContainerConfigRequest{
		ContainerID: d.inspect.ID, ConfirmRecreate: true,
		Changes: model.ContainerChanges{Ports: []model.PortMapping{{Host: "5353", Container: "53"}}},
	}
	result, err := New(d, nil).SaveConfig(context.Background(), req, LegacyRecreate, nil)
	if err != nil || !result.Recreated {
		t.Fatalf("legacy request: %v %+v", err, result)
	}
	bindings := d.host.PortBindings["53/udp"]
	if len(bindings) != 1 || bindings[0].HostIP != "127.0.0.1" {
		t.Fatalf("unexpected port bindings: %+v", d.host.PortBindings)
	}
}

func TestConfig_RenameAloneDoesNotUpdateOrStop(t *testing.T) {
	d := configFixture()
	name := "edited"
	result, err := d.save(model.ContainerChanges{Name: &name}, false)
	if err != nil || result.Recreated || !slices.Equal(d.events, []string{"rename:edited"}) {
		t.Fatalf("unexpected live operations: %v %v", err, d.events)
	}
}

func TestConfig_ResizingMemoryPreservesDisabledSwap(t *testing.T) {
	d := configFixture()
	d.inspect.HostConfig.MemorySwap = d.inspect.HostConfig.Memory
	limitMiB := int64(64)
	_, err := d.save(model.ContainerChanges{Memory: &limitMiB}, false)
	if err != nil || d.update.MemorySwap != 64<<20 || d.update.Memory != 64<<20 {
		t.Fatalf("unexpected memory update: %v %+v", err, d.update)
	}
}

func TestConfig_VerifiesRunningReplacementBeforeDeletingBackup(t *testing.T) {
	d := configFixture()
	result, err := d.save(model.ContainerChanges{Cmd: []string{"new"}}, true)
	expected := []string{"stop:original", "rename:backup", "create:web", "start:replacement", "inspect:replacement", "remove:original"}
	if err != nil || !result.Recreated || !slices.Equal(d.events, expected) {
		t.Fatalf("unexpected lifecycle: %v %+v %v", err, result, d.events)
	}
}

func TestConfig_RecreationMigratesSchedulesOnlyAfterReplacementSucceeds(t *testing.T) {
	for _, tc := range []struct {
		name, fail string
		migrateErr error
		wantCalled bool
	}{
		{name: "success", wantCalled: true},
		{name: "migration and cleanup warnings", fail: "remove:original", migrateErr: errors.New("database unavailable"), wantCalled: true},
		{name: "startup rollback", fail: "start:replacement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := configFixture()
			d.fail = []string{tc.fail}
			svc := New(d, nil)
			called := false
			svc.SetScheduleMigration(func(ctx context.Context, oldID, newID string) (int, error) {
				called = true
				if oldID != "original" || newID != "replacement" || ctx.Err() != nil ||
					!slices.Contains(d.events, "inspect:replacement") {
					t.Fatalf("migration before verified replacement: %s -> %s, %v", oldID, newID, d.events)
				}
				return 1, tc.migrateErr
			})
			result, err := svc.SaveConfig(context.Background(), model.ContainerConfigRequest{
				ContainerID: d.inspect.ID, Revision: ConfigRevision(d.inspect), ConfirmRecreate: true,
				Changes: model.ContainerChanges{Cmd: []string{"new"}},
			}, SaveChanges, nil)
			if called != tc.wantCalled {
				t.Fatalf("callback called=%t, err=%v", called, err)
			}
			if !tc.wantCalled {
				if err == nil || result.Recreated || !slices.Contains(d.events, "start:original") {
					t.Fatalf("rollback: %+v, %v, %v", result, err, d.events)
				}
				return
			}
			if err != nil || !result.Recreated || result.ContainerID != "replacement" {
				t.Fatalf("recreation: %+v, %v", result, err)
			}
			if tc.migrateErr != nil && (!strings.Contains(result.Warning, "database unavailable") || !strings.Contains(result.Warning, "remove:original")) {
				t.Fatalf("missing warnings: %s", result.Warning)
			}
		})
	}
}
