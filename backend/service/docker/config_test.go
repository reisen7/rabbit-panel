package docker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	model "rabbit-panel/model/docker"
)

func TestDaemonConfigPreservesExplicitFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docker", "daemon.json")
	disabled := false
	if err := saveDaemonConfig(path, FromPublicConfig(&model.DockerConfig{Iptables: &disabled})); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertFalse := func(data []byte) {
		t.Helper()
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatal(err)
		}
		if got := string(payload["iptables"]); got != "false" {
			t.Fatalf("iptables = %q; want explicit false", got)
		}
	}
	assertFalse(data)
	config, err := loadDaemonConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(config.ToPublicConfig())
	if err != nil {
		t.Fatal(err)
	}
	assertFalse(data)
}

func TestLoadDaemonConfigDefaultsIptablesToTrue(t *testing.T) {
	for _, tc := range []struct{ name, file string }{
		{name: "missing daemon.json"},
		{name: "omitted iptables", file: "{}"},
		{name: "null iptables", file: `{"iptables":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "daemon.json")
			if tc.file != "" {
				if err := os.WriteFile(path, []byte(tc.file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			config, err := loadDaemonConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if config.Iptables == nil || !*config.Iptables {
				t.Fatal("expected iptables to default to true")
			}
		})
	}
}

func TestDaemonConfigRoundTripsCgroupDrivers(t *testing.T) {
	for _, driver := range []string{"cgroupfs", "systemd"} {
		t.Run(driver, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "daemon.json")
			config := FromPublicConfig(&model.DockerConfig{CgroupDriver: driver})
			if err := saveDaemonConfig(path, config); err != nil {
				t.Fatal(err)
			}
			loaded, err := loadDaemonConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(loaded.ExecOpts) != 1 || loaded.ExecOpts[0] != "native.cgroupdriver="+driver {
				t.Fatalf("unexpected exec-opts: %v", loaded.ExecOpts)
			}
			if got := loaded.ToPublicConfig().CgroupDriver; got != driver {
				t.Fatalf("driver = %q; want %q", got, driver)
			}
		})
	}
}

func TestSaveDaemonConfigPreservesUnmanagedFieldsAndExecOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	initial := `{"hosts":["unix:///var/run/docker.sock"],"features":{"containerd-snapshotter":true},"exec-opts":["custom.option=true","native.cgroupdriver=systemd"]}`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	disabled := false
	if err := saveDaemonConfig(path, FromPublicConfig(&model.DockerConfig{Iptables: &disabled, CgroupDriver: "cgroupfs"})); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadDaemonConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["hosts"]; !ok {
		t.Fatal("hosts was removed")
	}
	if _, ok := payload["features"]; !ok {
		t.Fatal("features was removed")
	}
	if got := payload["iptables"]; got != false {
		t.Fatalf("iptables = %v; want false", got)
	}
	if got := loaded.ToPublicConfig().CgroupDriver; got != "cgroupfs" {
		t.Fatalf("cgroup driver = %q; want cgroupfs", got)
	}
	if len(loaded.ExecOpts) != 2 || loaded.ExecOpts[0] != "custom.option=true" || loaded.ExecOpts[1] != "native.cgroupdriver=cgroupfs" {
		t.Fatalf("exec-opts = %v", loaded.ExecOpts)
	}

	if err := saveDaemonConfig(path, FromPublicConfig(&model.DockerConfig{Iptables: &disabled, CgroupDriver: "systemd"})); err != nil {
		t.Fatal(err)
	}
	loaded, err = loadDaemonConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.ToPublicConfig().CgroupDriver; got != "systemd" {
		t.Fatalf("cgroup driver = %q; want systemd", got)
	}
	if len(loaded.ExecOpts) != 2 || loaded.ExecOpts[0] != "custom.option=true" || loaded.ExecOpts[1] != "native.cgroupdriver=systemd" {
		t.Fatalf("exec-opts after replacement = %v", loaded.ExecOpts)
	}
}

func TestDaemonConfigRejectsUnreadableOrInvalidInputWithoutReplacement(t *testing.T) {
	for _, raw := range []string{"", "{bad", "null", "[]", "{}{}", `{"iptables":"false"}`, `{"exec-opts":[1]}`} {
		path := filepath.Join(t.TempDir(), "daemon.json")
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := saveDaemonConfig(path, &DaemonConfig{}); err == nil {
			t.Fatalf("accepted invalid config %q", raw)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Fatalf("file changed: %q, %v", got, err)
		}
	}
	if err := saveDaemonConfig(t.TempDir(), &DaemonConfig{}); err == nil {
		t.Fatal("accepted directory as daemon config")
	}
}

func TestDaemonConfigReplacementPreservesPermissionsAndLargeNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	if err := os.WriteFile(path, []byte(`{"custom":9007199254740993}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveDaemonConfig(path, &DaemonConfig{IPv6: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !strings.Contains(string(got), "9007199254740993") {
		t.Fatalf("large number changed: %q, %v", got, err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("permissions changed: %v, %v", info, err)
	}
}
