package container

import (
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"

	model "rabbit-panel/model/container"
)

func TestBuildExportDetailsHandlesNilConfigs(t *testing.T) {
	variants := []types.ContainerJSON{
		{},
		{ContainerJSONBase: &types.ContainerJSONBase{}},
		{ContainerJSONBase: &types.ContainerJSONBase{ID: "abc"}, Config: &container.Config{}},
	}
	for i, inspect := range variants {
		details := BuildExportDetails(inspect)
		if details == nil {
			t.Fatalf("variant %d returned nil details", i)
		}
		if details.Devices == nil || details.Networks == nil || details.Mounts == nil ||
			details.ExposedPorts == nil || details.VolumesFrom == nil || details.Tmpfs == nil {
			t.Fatalf("variant %d returned nil collections: %+v", i, details)
		}
		if len(details.Devices) != 0 || len(details.Networks) != 0 || len(details.Mounts) != 0 ||
			len(details.ExposedPorts) != 0 || len(details.VolumesFrom) != 0 || len(details.Tmpfs) != 0 {
			t.Fatalf("variant %d returned non-empty collections: %+v", i, details)
		}
		if details.Healthcheck != nil || details.PublishAllPorts || len(details.Warnings) != 0 {
			t.Fatalf("variant %d returned unexpected state: %+v", i, details)
		}
		if details.MemoryBytes != "0" || details.MemorySwapBytes != "0" || details.MemoryReservationBytes != "0" {
			t.Fatalf("variant %d memory defaults = %q/%q/%q", i, details.MemoryBytes, details.MemorySwapBytes, details.MemoryReservationBytes)
		}
	}
}

func TestBuildExportDetailsCopiesDevicesNetworksAndResources(t *testing.T) {
	const fullID = "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"
	const shortID = "abcdef123456"

	host := &container.HostConfig{
		Resources: container.Resources{
			Devices: []container.DeviceMapping{
				{PathOnHost: "/dev/kvm", PathInContainer: "/dev/kvm", CgroupPermissions: "rwm"},
				{PathOnHost: "/dev/sda", PathInContainer: "/dev/xvda", CgroupPermissions: "r"},
			},
			Memory:            8 << 30,
			MemorySwap:        -1,
			MemoryReservation: 1 << 30,
		},
		PublishAllPorts: true,
		VolumesFrom:     []string{"data:ro", "logs"},
		Tmpfs:           map[string]string{"/tmp": "rw,size=64m", "/run": "size=1m"},
	}
	inspect := types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{ID: fullID, HostConfig: host},
		Config: &container.Config{ExposedPorts: nat.PortSet{
			"8080/tcp": {}, "80/tcp": {}, "53/udp": {},
		}},
		NetworkSettings: &types.NetworkSettings{Networks: map[string]*network.EndpointSettings{
			"znet": {
				Aliases:           []string{"z-alias", fullID, "shared"},
				IPAddress:         "172.18.0.9",
				GlobalIPv6Address: "fd00::9",
				IPAMConfig:        nil,
			},
			"anet": {
				Aliases:   []string{shortID, "web", "api", "api"},
				IPAddress: "10.0.0.99",
				IPAMConfig: &network.EndpointIPAMConfig{
					IPv4Address: "10.0.0.12",
					IPv6Address: "fd00::12",
				},
			},
		}},
	}

	details := BuildExportDetails(inspect)

	if details.PublishAllPorts != true {
		t.Fatal("publishAllPorts not preserved")
	}
	if details.MemoryBytes != "8589934592" || details.MemorySwapBytes != "-1" || details.MemoryReservationBytes != "1073741824" {
		t.Fatalf("memory strings = %q/%q/%q", details.MemoryBytes, details.MemorySwapBytes, details.MemoryReservationBytes)
	}
	if len(details.Devices) != 2 {
		t.Fatalf("devices = %+v", details.Devices)
	}
	if details.Devices[0].HostPath != "/dev/kvm" || details.Devices[0].ContainerPath != "/dev/kvm" || details.Devices[0].Permissions != "rwm" {
		t.Fatalf("device[0] = %+v", details.Devices[0])
	}
	if details.Devices[1].HostPath != "/dev/sda" || details.Devices[1].ContainerPath != "/dev/xvda" || details.Devices[1].Permissions != "r" {
		t.Fatalf("device[1] = %+v", details.Devices[1])
	}

	if got := strings.Join(details.ExposedPorts, ","); got != "53/udp,80/tcp,8080/tcp" {
		t.Fatalf("exposedPorts = %q", got)
	}

	if len(details.Networks) != 2 || details.Networks[0].Name != "anet" || details.Networks[1].Name != "znet" {
		t.Fatalf("networks not sorted deterministically: %+v", details.Networks)
	}
	anet := details.Networks[0]
	if strings.Join(anet.Aliases, ",") != "api,web" {
		t.Fatalf("anet aliases = %v", anet.Aliases)
	}
	if anet.IPv4Address != "10.0.0.12" || anet.IPv6Address != "fd00::12" {
		t.Fatalf("explicit IPAM addresses lost: %+v", anet)
	}
	znet := details.Networks[1]
	if strings.Join(znet.Aliases, ",") != "shared,z-alias" {
		t.Fatalf("znet aliases = %v", znet.Aliases)
	}
	if znet.IPv4Address != "" || znet.IPv6Address != "" {
		t.Fatalf("dynamic addresses must not be copied: %+v", znet)
	}

	details.VolumesFrom[0] = "mutated"
	if host.VolumesFrom[0] != "data:ro" {
		t.Fatalf("volumesFrom not cloned: %v", host.VolumesFrom)
	}
	details.Tmpfs["/tmp"] = "mutated"
	if host.Tmpfs["/tmp"] != "rw,size=64m" {
		t.Fatalf("tmpfs not cloned: %v", host.Tmpfs)
	}
}

func TestBuildExportDetailsMountsDeduplicateAndClassify(t *testing.T) {
	host := &container.HostConfig{
		Binds: []string{
			"/srv/data:/data:ro,z,rshared",
			"namedvol:/var/lib/named:rw,Z,nocopy",
		},
		Mounts: []mount.Mount{
			{
				Type:          mount.TypeVolume,
				Source:        "cachevol",
				Target:        "/cache",
				ReadOnly:      true,
				VolumeOptions: &mount.VolumeOptions{NoCopy: true},
			},
			{
				Type:        mount.TypeBind,
				Source:      "/srv/conf",
				Target:      "/conf",
				ReadOnly:    true,
				BindOptions: &mount.BindOptions{Propagation: mount.PropagationRSlave},
			},
			{Type: mount.TypeVolume, Target: "/anonvol"},
		},
	}
	inspect := types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{ID: "c1", HostConfig: host},
		Mounts: []types.MountPoint{
			{
				Type:        mount.TypeBind,
				Source:      "/srv/data",
				Destination: "/data",
				RW:          false,
				Mode:        "ro,z",
				Propagation: mount.PropagationRShared,
			},
			{
				Type:        mount.TypeVolume,
				Name:        "namedvol",
				Source:      "/var/lib/docker/volumes/namedvol/_data",
				Destination: "/var/lib/named",
				RW:          true,
				Mode:        "z,nocopy",
			},
			{
				Type:        mount.TypeVolume,
				Name:        "data",
				Source:      "/var/lib/docker/volumes/data/_data",
				Destination: "/vol",
				RW:          true,
			},
			{
				Type:        mount.TypeVolume,
				Name:        "auto-vol",
				Source:      "/var/lib/docker/volumes/auto-vol/_data",
				Destination: "/anonvol",
				RW:          true,
			},
			{
				Type:        mount.TypeBind,
				Source:      "/srv/anon",
				Destination: "/anon",
				RW:          false,
				Mode:        "ro",
				Propagation: mount.PropagationRPrivate,
			},
			{
				Type:        mount.TypeTmpfs,
				Destination: "/tmpfs",
			},
		},
	}

	details := BuildExportDetails(inspect)
	if len(details.Mounts) != 8 {
		t.Fatalf("expected 8 deduplicated mounts, got %d: %+v", len(details.Mounts), details.Mounts)
	}
	byTarget := map[string]model.ExportMount{}
	order := make([]string, 0, len(details.Mounts))
	for _, m := range details.Mounts {
		order = append(order, m.Target)
		byTarget[m.Target] = m
	}
	wantOrder := []string{"/anon", "/anonvol", "/cache", "/conf", "/data", "/tmpfs", "/var/lib/named", "/vol"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("mount order = %v, want %v", order, wantOrder)
	}

	data := byTarget["/data"]
	if data.Type != "bind" || data.Source != "/srv/data" || !data.ReadOnly || data.Propagation != "rshared" || data.SELinux != "z" {
		t.Fatalf("/data = %+v", data)
	}
	named := byTarget["/var/lib/named"]
	if named.Type != "volume" || named.Source != "namedvol" || named.ReadOnly || named.SELinux != "Z" || !named.NoCopy {
		t.Fatalf("named volume misclassified: %+v", named)
	}
	if strings.Contains(named.Source, "_data") {
		t.Fatalf("named volume source leaked host _data path: %q", named.Source)
	}
	cache := byTarget["/cache"]
	if cache.Type != "volume" || cache.Source != "cachevol" || !cache.ReadOnly || !cache.NoCopy {
		t.Fatalf("/cache = %+v", cache)
	}
	conf := byTarget["/conf"]
	if conf.Type != "bind" || conf.Source != "/srv/conf" || !conf.ReadOnly || conf.Propagation != "rslave" {
		t.Fatalf("/conf = %+v", conf)
	}
	vol := byTarget["/vol"]
	if vol.Type != "volume" || vol.Source != "data" || strings.Contains(vol.Source, "_data") {
		t.Fatalf("anonymous volume misclassified: %+v", vol)
	}
	anonvol := byTarget["/anonvol"]
	if anonvol.Type != "volume" || anonvol.Source != "auto-vol" || strings.Contains(anonvol.Source, "_data") {
		t.Fatalf("declared anonymous volume not resolved: %+v", anonvol)
	}
	anon := byTarget["/anon"]
	if anon.Type != "bind" || anon.Source != "/srv/anon" || !anon.ReadOnly || anon.Propagation != "rprivate" {
		t.Fatalf("/anon = %+v", anon)
	}
	tmpfs := byTarget["/tmpfs"]
	if tmpfs.Type != "tmpfs" || tmpfs.Source != "" {
		t.Fatalf("/tmpfs = %+v", tmpfs)
	}
}

func TestBuildExportDetailsMountWarnings(t *testing.T) {
	inspect := types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID:         "c1",
			HostConfig: &container.HostConfig{Binds: []string{"missing-colon"}},
		},
	}
	details := BuildExportDetails(inspect)
	if len(details.Warnings) != 1 || !strings.Contains(details.Warnings[0], "missing-colon") {
		t.Fatalf("warnings = %v", details.Warnings)
	}
	if details.Mounts == nil || len(details.Mounts) != 0 {
		t.Fatalf("mounts = %#v", details.Mounts)
	}
}

func TestBuildExportDetailsHealthcheck(t *testing.T) {
	cases := []struct {
		name     string
		health   *container.HealthConfig
		wantNil  bool
		wantTest []string
		interval string
		timeout  string
		start    string
		startInt string
		retries  int
	}{
		{name: "nil", health: nil, wantNil: true},
		{name: "none", health: &container.HealthConfig{Test: []string{"NONE"}}, wantTest: []string{"NONE"}},
		{name: "empty", health: &container.HealthConfig{}, wantTest: []string{}},
		{name: "cmd", health: &container.HealthConfig{Test: []string{"CMD", "curl", "-f", "http://localhost"}}, wantTest: []string{"CMD", "curl", "-f", "http://localhost"}},
		{name: "cmd-shell", health: &container.HealthConfig{Test: []string{"CMD-SHELL", "exit 0"}}, wantTest: []string{"CMD-SHELL", "exit 0"}},
		{
			name: "durations",
			health: &container.HealthConfig{
				Test:          []string{"CMD", "true"},
				Interval:      30 * time.Second,
				Timeout:       5 * time.Second,
				StartPeriod:   90 * time.Second,
				StartInterval: 10 * time.Second,
				Retries:       3,
			},
			wantTest: []string{"CMD", "true"},
			interval: "30s",
			timeout:  "5s",
			start:    "1m30s",
			startInt: "10s",
			retries:  3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			details := BuildExportDetails(types.ContainerJSON{
				ContainerJSONBase: &types.ContainerJSONBase{ID: "c1", HostConfig: &container.HostConfig{}},
				Config:            &container.Config{Healthcheck: tc.health},
			})
			if tc.wantNil {
				if details.Healthcheck != nil {
					t.Fatalf("healthcheck = %+v, want nil", details.Healthcheck)
				}
				return
			}
			if details.Healthcheck == nil {
				t.Fatal("missing healthcheck")
			}
			if strings.Join(details.Healthcheck.Test, "\x00") != strings.Join(tc.wantTest, "\x00") {
				t.Fatalf("test = %v, want %v", details.Healthcheck.Test, tc.wantTest)
			}
			if details.Healthcheck.Interval != tc.interval || details.Healthcheck.Timeout != tc.timeout ||
				details.Healthcheck.StartPeriod != tc.start || details.Healthcheck.StartInterval != tc.startInt ||
				details.Healthcheck.Retries != tc.retries {
				t.Fatalf("healthcheck = %+v", details.Healthcheck)
			}
		})
	}
}
