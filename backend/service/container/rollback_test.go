package container

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/errdefs"

	model "rabbit-panel/model/container"
)

type rollbackDocker struct {
	*configDocker
	state       *types.ContainerState
	inspectErr  error
	orphanLabel string
	listErr     error
	listOptions types.ContainerListOptions
}

func (d *rollbackDocker) ContainerInspect(ctx context.Context, ref string) (types.ContainerJSON, error) {
	switch ref {
	case "replacement":
		d.event("verify:replacement")
		return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: ref, State: d.state}}, d.inspectErr
	case "renamed":
		return types.ContainerJSON{}, errdefs.NotFound(errors.New("name no longer exists"))
	}
	return d.configDocker.ContainerInspect(ctx, ref)
}

func (d *configDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return nil, nil
}

func (d *rollbackDocker) ContainerList(ctx context.Context, opts types.ContainerListOptions) ([]types.Container, error) {
	d.event("list")
	d.listOptions = opts
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.listErr != nil || d.orphanLabel == "missing" {
		return nil, d.listErr
	}
	op := d.config.Labels[recreationLabel]
	label := d.orphanLabel
	if label == "matched" || label == "duplicate" {
		label = op
	}
	// Return an unfiltered list including the backup and a reused name.
	items := []types.Container{
		{ID: d.inspect.ID, Labels: map[string]string{recreationLabel: op}},
		{ID: "other", Names: []string{"/renamed"}},
		{ID: "replacement", Names: []string{"/externally-renamed"}, State: "running", Labels: map[string]string{recreationLabel: label}},
	}
	if d.orphanLabel == "duplicate" {
		items = append(items, types.Container{ID: "copy", Labels: map[string]string{recreationLabel: op}})
	}
	return items, nil
}

func TestFailedRemovalRestoresOnlyAfterConfirmedStopOrAbsence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		state      *types.ContainerState
		inspectErr error
		restore    bool
	}{
		{"running", &types.ContainerState{Running: true}, nil, false},
		{"restarting", &types.ContainerState{Restarting: true}, nil, false},
		{"paused", &types.ContainerState{Paused: true}, nil, false},
		{"missing state", nil, nil, false},
		{"inspect failed", nil, context.DeadlineExceeded, false},
		{"gone", nil, errdefs.NotFound(errors.New("removed")), true},
		{"stopped", &types.ContainerState{}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &rollbackDocker{configDocker: configFixture(), state: tc.state, inspectErr: tc.inspectErr}
			d.fail = []string{"start:replacement", "remove:replacement"}
			_, err := New(d, nil).SaveConfig(t.Context(), model.ContainerConfigRequest{
				ContainerID: d.inspect.ID, ConfirmRecreate: true,
			}, LegacyRecreate, nil)
			want := []string{"stop:original", "rename:backup", "create:web", "start:replacement", "remove:replacement", "verify:replacement"}
			if tc.restore {
				want = append(want, "rename:web", "start:original")
			}
			if !slices.Equal(d.events, want) || err == nil || !strings.Contains(err.Error(), "start:replacement") {
				t.Fatalf("err=%v events=%v want=%v", err, d.events, want)
			}
			if !tc.restore && (!strings.Contains(err.Error(), "回滚未完成") || !strings.Contains(err.Error(), "共享卷") || !strings.Contains(err.Error(), "人工干预")) {
				t.Fatalf("missing manual recovery guidance: %v", err)
			}
			if tc.restore && !strings.Contains(err.Error(), "已恢复原容器") {
				t.Fatalf("missing restoration result: %v", err)
			}
			if tc.name == "stopped" && !strings.Contains(err.Error(), "仍需清理") {
				t.Fatalf("missing cleanup warning: %v", err)
			}
		})
	}
}

func TestAmbiguousCreateRemovesOnlyMatchingOperationBeforeRestoringBackup(t *testing.T) {
	seen := map[string]bool{}
	for _, tc := range []struct {
		name, label string
		listErr     error
		removeFails bool
		suffix      string
	}{
		{"externally renamed and running", "matched", nil, false, "remove:replacement rename:web start:original"},
		{"mismatched", "different", nil, false, "rename:web start:original"},
		{"unmarked", "", nil, false, "rename:web start:original"},
		{"missing", "missing", nil, false, "rename:web start:original"},
		{"list failed", "", context.DeadlineExceeded, false, ""},
		{"list returned not found", "", errdefs.NotFound(errors.New("list unavailable")), false, ""},
		{"ambiguous ownership", "duplicate", nil, false, ""},
		{"matching but still running", "matched", nil, true, "remove:replacement verify:replacement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &rollbackDocker{configDocker: configFixture(), orphanLabel: tc.label, listErr: tc.listErr, state: &types.ContainerState{Running: true}}
			d.inspect.Config.Labels[recreationLabel] = "previous"
			d.fail = []string{"create:renamed"}
			if tc.removeFails {
				d.fail = append(d.fail, "remove:replacement")
			}
			name := "renamed"
			_, err := New(d, nil).SaveConfig(t.Context(), model.ContainerConfigRequest{
				ContainerID: d.inspect.ID, ConfirmRecreate: true, Changes: model.ContainerChanges{Name: &name},
			}, LegacyRecreate, nil)
			want := append([]string{"stop:original", "rename:backup", "create:renamed", "list"}, strings.Fields(tc.suffix)...)
			if err == nil || !strings.Contains(err.Error(), "create:renamed") || !slices.Equal(d.events, want) {
				t.Fatalf("err=%v events=%v want=%v", err, d.events, want)
			}
			op := d.config.Labels[recreationLabel]
			if op == "" || op == "previous" || seen[op] || d.config.Labels["test"] != "kept" || d.inspect.Config.Labels[recreationLabel] != "previous" {
				t.Fatalf("invalid marker or mutated original: %v -> %v", d.inspect.Config.Labels, d.config.Labels)
			}
			if !d.listOptions.All || !slices.Equal(d.listOptions.Filters.Get("label"), []string{recreationLabel + "=" + op}) {
				t.Fatalf("unexpected list options: %+v", d.listOptions)
			}
			if !strings.Contains(tc.suffix, "start:original") && (!strings.Contains(err.Error(), "回滚未完成") || !strings.Contains(err.Error(), "人工干预")) {
				t.Fatalf("missing manual recovery guidance: %v", err)
			}
			if tc.listErr != nil && !errors.Is(err, tc.listErr) {
				t.Fatalf("lost list failure: %v", err)
			}
			seen[op] = true
		})
	}
}
