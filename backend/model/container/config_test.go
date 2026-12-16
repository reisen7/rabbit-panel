package container

import (
	"encoding/json"
	"os"
	"testing"
)

func TestContainerChanges_RecreationMatchesEditor(t *testing.T) {
	file, err := os.Open("testdata/container_changes.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var cases []struct {
		Name               string           `json:"name"`
		Changes            ContainerChanges `json:"changes"`
		RequiresRecreation *bool            `json:"requiresRecreation"`
	}
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("missing shared editor cases")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			if tc.RequiresRecreation == nil {
				t.Fatal("missing expected decision")
			}
			if got := tc.Changes.NeedsRecreate(); got != *tc.RequiresRecreation {
				t.Fatalf("NeedsRecreate() = %v, want %v", got, *tc.RequiresRecreation)
			}
		})
	}
}

// TTY is accepted by the API but is not an editable field in the panel.
func TestContainerChanges_DisablingTTYRequiresRecreation(t *testing.T) {
	disabled := false
	if !(ContainerChanges{TTY: &disabled}).NeedsRecreate() {
		t.Fatal("explicit false must not be treated as an omitted field")
	}
}
