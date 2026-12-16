package container

import (
	"encoding/json"
	"testing"

	model "rabbit-panel/model/container"
)

func TestLegacyRecreate_EmptyFormValuesPreserveExistingConfig(t *testing.T) {
	var changes model.ContainerChanges
	err := json.Unmarshal([]byte(`{
        "name":"","image":"","network":"","restart":"","memory":0,"cpus":0,
        "ports":[],"volumes":[],"env":[],"privileged":false
    }`), &changes)
	if err != nil {
		t.Fatal(err)
	}

	legacy := legacyRecreateChanges(changes)
	if legacy.Name != nil || legacy.Image != nil || legacy.Network != nil || legacy.Restart != nil {
		t.Fatal("empty legacy text fields should preserve existing values")
	}
	if legacy.Memory != nil || legacy.CPUs != nil || legacy.Ports != nil || legacy.Volumes != nil || legacy.Env != nil {
		t.Fatal("legacy defaults should not clear limits or mappings")
	}
	if legacy.Privileged == nil || *legacy.Privileged {
		t.Fatal("explicit false was lost")
	}
	if changes.Memory == nil || changes.Ports == nil {
		t.Fatal("normalization changed the original patch")
	}
}
