package container

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"

	model "rabbit-panel/model/container"
	cacherepo "rabbit-panel/repository/cache"
)

type recreationProbeDocker struct {
	*configDocker
	healthcheck []string
	states      []types.ContainerState
	probes      int
}

func (d *recreationProbeDocker) ContainerInspect(ctx context.Context, id string) (types.ContainerJSON, error) {
	item, err := d.configDocker.ContainerInspect(ctx, id)
	if id != "replacement" || err != nil {
		return item, err
	}
	d.probes++
	state := d.states[min(d.probes, len(d.states))-1]
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{State: &state},
		Config:            &container.Config{Healthcheck: &container.HealthConfig{Test: d.healthcheck}},
	}, nil
}

func runningWithHealth(status string) types.ContainerState {
	return types.ContainerState{Running: true, Health: &types.Health{Status: status}}
}

func TestRecreationVerifiesReplacementBeforeRemovingBackup(t *testing.T) {
	running := types.ContainerState{Running: true}
	starting := runningWithHealth("starting")
	exited := types.ContainerState{ExitCode: 42}
	restarting := types.ContainerState{Running: true, Restarting: true}
	check := []string{"CMD", "check"}
	poll := 10 * time.Millisecond
	for _, tc := range []struct {
		name        string
		healthcheck []string
		states      []types.ContainerState
		settings    model.RecreationChecks
		duration    time.Duration
		wantError   string
	}{
		{name: "starting to healthy removes backup", healthcheck: check, states: []types.ContainerState{starting, runningWithHealth("healthy")}, duration: poll},
		{name: "unhealthy restores backup immediately", healthcheck: check, states: []types.ContainerState{starting, runningWithHealth("unhealthy")}, duration: poll, wantError: "unhealthy"},
		{name: "exit while starting restores backup immediately", healthcheck: check, states: []types.ContainerState{starting, exited}, duration: poll, wantError: "退出码 42"},
		{name: "restart while starting restores backup immediately", healthcheck: check, states: []types.ContainerState{starting, restarting}, duration: poll, wantError: "重启"},
		{name: "never healthy hits configured deadline", healthcheck: check, states: []types.ContainerState{starting}, settings: model.RecreationChecks{HealthTimeoutSeconds: 1}, duration: time.Second, wantError: "超时（1 秒）"},
		{name: "never healthy uses 60 second default", healthcheck: check, states: []types.ContainerState{starting}, duration: 60 * time.Second, wantError: "超时（60 秒）"},
		{name: "maximum health timeout fits operation budget", healthcheck: check, states: []types.ContainerState{starting}, settings: model.RecreationChecks{HealthTimeoutSeconds: 120}, duration: 120 * time.Second, wantError: "超时（120 秒）"},
		{name: "NONE uses stability window not health", healthcheck: []string{"NONE"}, states: []types.ContainerState{runningWithHealth("unhealthy")}, duration: 3 * time.Second},
		{name: "no check defaults to three seconds", states: []types.ContainerState{running}, duration: 3 * time.Second},
		{name: "no check observes custom period", states: []types.ContainerState{running}, settings: model.RecreationChecks{StabilitySeconds: 5}, duration: 5 * time.Second},
		{name: "exit during stability restores backup immediately", states: []types.ContainerState{running, running, exited}, duration: 2 * poll, wantError: "退出码 42"},
		{name: "restart during stability restores backup immediately", states: []types.ContainerState{running, restarting}, duration: poll, wantError: "重启"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				docker := &recreationProbeDocker{configDocker: configFixture(), healthcheck: tc.healthcheck, states: tc.states}
				svc := New(docker, nil)
				svc.recreationProbeInterval = poll
				begin := time.Now()
				result, err := svc.SaveConfig(t.Context(), model.ContainerConfigRequest{
					ContainerID: "original", Revision: ConfigRevision(docker.inspect), ConfirmRecreate: true,
					Changes: model.ContainerChanges{Cmd: []string{"new"}}, RecreationChecks: tc.settings,
				}, SaveChanges, nil)
				if elapsed := time.Since(begin); elapsed != tc.duration {
					t.Fatalf("operation took %v, want %v", elapsed, tc.duration)
				}
				if tc.wantError != "" {
					suffix := []string{"remove:replacement", "rename:web", "start:original"}
					if err == nil || !strings.Contains(err.Error(), tc.wantError) || !strings.Contains(err.Error(), "已恢复原容器") ||
						slices.Contains(docker.events, "remove:original") || len(docker.events) < len(suffix) ||
						!slices.Equal(docker.events[len(docker.events)-len(suffix):], suffix) {
						t.Fatalf("missing rollback: result=%+v err=%v events=%v", result, err, docker.events)
					}
					return
				}
				if err != nil || !result.Recreated || docker.events[len(docker.events)-1] != "remove:original" || docker.probes < 2 {
					t.Fatalf("replacement not verified: result=%+v err=%v events=%v", result, err, docker.events)
				}
			})
		})
	}
}

func TestRecreationCheckRejectsInvalidDurationsBeforeMutation(t *testing.T) {
	for _, tc := range []struct {
		field  string
		checks model.RecreationChecks
	}{
		{"stability_seconds", model.RecreationChecks{StabilitySeconds: -1}},
		{"stability_seconds", model.RecreationChecks{StabilitySeconds: 61}},
		{"health_timeout_seconds", model.RecreationChecks{HealthTimeoutSeconds: -1}},
		{"health_timeout_seconds", model.RecreationChecks{HealthTimeoutSeconds: 121}},
	} {
		docker := configFixture()
		_, err := New(docker, nil).SaveConfig(t.Context(), model.ContainerConfigRequest{
			ContainerID: "original", Revision: ConfigRevision(docker.inspect), ConfirmRecreate: true,
			Changes: model.ContainerChanges{Cmd: []string{"new"}}, RecreationChecks: tc.checks,
		}, SaveChanges, nil)
		if err == nil || !strings.Contains(err.Error(), tc.field) || len(docker.events) != 0 {
			t.Fatalf("invalid duration not rejected: %+v, %v, %v", tc.checks, err, docker.events)
		}
	}
}

type protectedRecreationDocker struct {
	*configDocker
	blockSnapshot bool
	blockPrepare  bool
	blockCreate   bool
	blockStart    bool
	entered       chan struct{}
	release       chan struct{}
	enterOnce     sync.Once
}

func (d *protectedRecreationDocker) waitGate(ctx context.Context) error {
	d.enterOnce.Do(func() { close(d.entered) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-d.release:
		return nil
	}
}

func (d *protectedRecreationDocker) ImageInspectWithRaw(ctx context.Context, ref string) (types.ImageInspect, []byte, error) {
	if d.blockPrepare {
		if err := d.waitGate(ctx); err != nil {
			return types.ImageInspect{}, nil, err
		}
	}
	return d.configDocker.ImageInspectWithRaw(ctx, ref)
}

func (d *protectedRecreationDocker) ContainerCreate(ctx context.Context, c *container.Config, h *container.HostConfig, n *network.NetworkingConfig, p interface{}, name string) (container.CreateResponse, error) {
	if d.blockCreate {
		// Docker can expose a labelled container before the create response.
		d.config = c
		if err := d.waitGate(ctx); err != nil {
			return container.CreateResponse{}, err
		}
	}
	return d.configDocker.ContainerCreate(ctx, c, h, n, p, name)
}

func (d *protectedRecreationDocker) ContainerStart(ctx context.Context, id string, options container.StartOptions) error {
	if d.blockStart && id == "replacement" {
		if err := d.waitGate(ctx); err != nil {
			return err
		}
	}
	return d.configDocker.ContainerStart(ctx, id, options)
}

func (d *protectedRecreationDocker) ContainerInspect(ctx context.Context, id string) (types.ContainerJSON, error) {
	if d.blockSnapshot && id == d.inspect.ID {
		if err := d.waitGate(ctx); err != nil {
			return types.ContainerJSON{}, err
		}
	}
	if d.blockCreate && (id == "web" || id == "replacement") && d.config != nil {
		select {
		case <-d.release:
		default:
			return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: "replacement"}, Config: d.config}, nil
		}
	}
	if id == "unrelated" {
		return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: "other-full-id"}, Config: &container.Config{}}, nil
	}
	if id == "replacement" {
		return types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{State: &types.ContainerState{Running: true, Health: &types.Health{Status: "healthy"}}},
			Config:            &container.Config{Healthcheck: &container.HealthConfig{Test: []string{"CMD", "check"}}},
		}, nil
	}
	return d.configDocker.ContainerInspect(ctx, id)
}

func TestRecreationProtectsOriginalAndReplacementUntilCompletion(t *testing.T) {
	const longID = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6"
	const shortID = "a1b2c3d4e5f6"
	for _, tc := range []struct {
		name                                                 string
		blockSnapshot, blockPrepare, blockCreate, blockStart bool
	}{
		{name: "while taking the configuration snapshot", blockSnapshot: true},
		{name: "during image inspection", blockPrepare: true},
		{name: "inspectable replacement before create returns its ID", blockCreate: true},
		{name: "backup and replacement while replacement starts", blockStart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			base := configFixture()
			base.inspect.ID = longID
			d := &protectedRecreationDocker{
				configDocker:  base,
				blockSnapshot: tc.blockSnapshot, blockPrepare: tc.blockPrepare,
				blockCreate: tc.blockCreate, blockStart: tc.blockStart,
				entered: make(chan struct{}), release: make(chan struct{}),
			}
			svc := New(d, cacherepo.New())
			done := make(chan error, 1)
			go func() {
				result, err := svc.SaveConfig(ctx, model.ContainerConfigRequest{
					ContainerID: longID, Revision: ConfigRevision(base.inspect), ConfirmRecreate: true,
					Changes: model.ContainerChanges{Cmd: []string{"new"}},
				}, SaveChanges, nil)
				if err == nil && !result.Recreated {
					err = errors.New("container was not recreated")
				}
				done <- err
			}()
			select {
			case <-d.entered:
			case err := <-done:
				t.Fatalf("recreation finished before gate: %v", err)
			case <-ctx.Done():
				t.Fatal("recreation did not reach gate")
			}

			targets := []struct{ label, id string }{{"original", shortID}, {"backup", longID}, {"name", "web"}}
			if tc.blockStart || tc.blockCreate {
				targets = append(targets, struct{ label, id string }{"replacement", "replacement"})
			}
			for _, target := range targets {
				for _, call := range []struct {
					name string
					run  func() error
				}{
					{"start", func() error { return svc.StartContainer(ctx, target.id) }},
					{"stop", func() error { return svc.StopContainer(ctx, target.id) }},
					{"restart", func() error { return svc.RestartContainer(ctx, target.id) }},
					{"remove", func() error { return svc.RemoveContainer(ctx, target.id, true) }},
					{"rename", func() error { return svc.RenameContainer(ctx, target.id, "blocked") }},
					{"update", func() error { return svc.UpdateContainer(ctx, target.id, 128, 0, "") }},
				} {
					err := call.run()
					if err == nil || !strings.Contains(err.Error(), "容器正在重建中") {
						t.Fatalf("%s %s during recreation: %v", call.name, target.label, err)
					}
				}
			}

			if !tc.blockSnapshot {
				if err := svc.StopContainer(ctx, "unrelated"); err != nil || !slices.Contains(d.events, "stop:other-full-id") {
					t.Fatalf("unrelated mutation not pinned to full ID: %v %v", err, d.events)
				}
			}
			close(d.release)
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("recreation: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("recreation did not finish")
			}
			if err := svc.StartContainer(ctx, shortID); err != nil {
				t.Fatalf("original remains protected: %v", err)
			}
			if err := svc.StopContainer(ctx, "replacement"); err != nil {
				t.Fatalf("replacement remains protected: %v", err)
			}
		})
	}
}

func TestRecreationReleasesProtectionAfterRollback(t *testing.T) {
	const longID = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6"
	const shortID = "a1b2c3d4e5f6"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base := configFixture()
	base.inspect.ID = longID
	d := &protectedRecreationDocker{
		configDocker: base, blockStart: true,
		entered: make(chan struct{}), release: make(chan struct{}),
	}
	d.fail = []string{"start:replacement"}
	svc := New(d, cacherepo.New())
	done := make(chan error, 1)
	go func() {
		_, err := svc.SaveConfig(ctx, model.ContainerConfigRequest{
			ContainerID: longID, Revision: ConfigRevision(base.inspect), ConfirmRecreate: true,
			Changes: model.ContainerChanges{Cmd: []string{"new"}},
		}, SaveChanges, nil)
		done <- err
	}()
	select {
	case <-d.entered:
	case err := <-done:
		t.Fatalf("recreation finished before gate: %v", err)
	case <-ctx.Done():
		t.Fatal("recreation did not reach gate")
	}
	if err := svc.StartContainer(ctx, shortID); err == nil || !strings.Contains(err.Error(), "容器正在重建中") {
		t.Fatalf("original not protected: %v", err)
	}
	if err := svc.StartContainer(ctx, "replacement"); err == nil || !strings.Contains(err.Error(), "容器正在重建中") {
		t.Fatalf("replacement not protected: %v", err)
	}
	close(d.release)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "已恢复原容器") {
			t.Fatalf("rollback: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("rollback did not finish")
	}
	if err := svc.StartContainer(ctx, shortID); err != nil {
		t.Fatalf("original remains protected after rollback: %v", err)
	}
	if err := svc.StopContainer(ctx, "replacement"); err != nil {
		t.Fatalf("replacement remains protected after rollback: %v", err)
	}
}

type slowStopHealthDocker struct {
	*configDocker
	stopTimeout *int
	started     time.Time
}

func (d *slowStopHealthDocker) ContainerStop(ctx context.Context, id string, timeout *int) error {
	d.stopTimeout = timeout
	time.Sleep(44 * time.Second)
	return d.configDocker.ContainerStop(ctx, id, timeout)
}

func (d *slowStopHealthDocker) ContainerCreate(ctx context.Context, c *container.Config, h *container.HostConfig, n *network.NetworkingConfig, p interface{}, name string) (container.CreateResponse, error) {
	time.Sleep(3 * time.Second)
	return d.configDocker.ContainerCreate(ctx, c, h, n, p, name)
}

func (d *slowStopHealthDocker) ContainerStart(ctx context.Context, id string, options container.StartOptions) error {
	if id == "replacement" {
		d.started = time.Now()
	}
	return d.configDocker.ContainerStart(ctx, id, options)
}

func (d *slowStopHealthDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	if id == "replacement" {
		status := "starting"
		if time.Since(d.started) >= 119*time.Second {
			status = "healthy"
		}
		state := types.ContainerState{Running: true, Health: &types.Health{Status: status}}
		return types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{State: &state},
			Config:            &container.Config{Healthcheck: &container.HealthConfig{Test: []string{"CMD", "check"}}},
		}, nil
	}
	return d.configDocker.ContainerInspect(context.Background(), id)
}

func TestRecreationSlowStopDoesNotConsumeHealthVerificationBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := configFixture()
		stopSeconds := 180
		base.inspect.Config.StopTimeout = &stopSeconds
		d := &slowStopHealthDocker{configDocker: base}
		svc := New(d, nil)
		svc.recreationProbeInterval = 500 * time.Millisecond
		begin := time.Now()
		result, err := svc.SaveConfig(t.Context(), model.ContainerConfigRequest{
			ContainerID: "original", Revision: ConfigRevision(base.inspect), ConfirmRecreate: true,
			Changes:          model.ContainerChanges{Cmd: []string{"new"}},
			RecreationChecks: model.RecreationChecks{HealthTimeoutSeconds: 120},
		}, SaveChanges, nil)
		if err != nil || !result.Recreated {
			t.Fatalf("result=%+v err=%v events=%v", result, err, d.events)
		}
		if elapsed := time.Since(begin); elapsed != 166*time.Second {
			t.Fatalf("elapsed = %v, want 166s", elapsed)
		}
		if d.stopTimeout == nil || *d.stopTimeout != maxStopTimeoutSeconds {
			t.Fatalf("stop timeout = %v, want %d", d.stopTimeout, maxStopTimeoutSeconds)
		}
	})
}

type timeoutStopDocker struct {
	*configDocker
	stopTimeout *int
}

func (d *timeoutStopDocker) ContainerStop(ctx context.Context, id string, timeout *int) error {
	d.stopTimeout = timeout
	_ = d.event("stop:" + id)
	<-ctx.Done()
	d.inspect.State.Running = false
	return ctx.Err()
}

func (d *timeoutStopDocker) ContainerStart(ctx context.Context, id string, options container.StartOptions) error {
	d.inspect.State.Running = true
	return d.configDocker.ContainerStart(ctx, id, options)
}

func TestRecreationRecoversOriginalWhenStopTimesOutAfterStopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := configFixture()
		d := &timeoutStopDocker{configDocker: base}
		svc := New(d, nil)
		begin := time.Now()
		result, err := svc.SaveConfig(t.Context(), model.ContainerConfigRequest{
			ContainerID: "original", Revision: ConfigRevision(base.inspect), ConfirmRecreate: true,
			Changes: model.ContainerChanges{Cmd: []string{"new"}},
		}, SaveChanges, nil)
		if err == nil || result.Recreated || !strings.Contains(err.Error(), "停止原容器失败") ||
			!strings.Contains(err.Error(), "已重新启动原容器") {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		if elapsed := time.Since(begin); elapsed != stopPhaseTimeout {
			t.Fatalf("elapsed = %v, want %v", elapsed, stopPhaseTimeout)
		}
		if d.stopTimeout == nil || *d.stopTimeout != maxStopTimeoutSeconds {
			t.Fatalf("stop timeout = %v, want %d", d.stopTimeout, maxStopTimeoutSeconds)
		}
		if !slices.Equal(d.events, []string{"stop:original", "start:original"}) {
			t.Fatalf("events = %v", d.events)
		}
		if !d.inspect.State.Running {
			t.Fatal("original container was left stopped")
		}
	})
}

func TestRecreationImageChangeInheritsNewImageHealthcheck(t *testing.T) {
	oldHealth := &container.HealthConfig{Test: []string{"CMD", "old-check"}}
	newHealth := &container.HealthConfig{Test: []string{"CMD", "new-check"}}
	customHealth := &container.HealthConfig{Test: []string{"CMD", "custom"}, Interval: time.Second}
	disabledHealth := &container.HealthConfig{Test: []string{"NONE"}}
	for _, tc := range []struct {
		name            string
		oldImageHealth  *container.HealthConfig
		containerHealth *container.HealthConfig
		imageErr        error
		wantNilHealth   bool
	}{
		{"healthcheck inherited from old image is cleared for new image", oldHealth, oldHealth, nil, true},
		{"custom healthcheck override is preserved", oldHealth, customHealth, nil, false},
		{"explicit NONE healthcheck is preserved", oldHealth, disabledHealth, nil, false},
		{"missing old image clears non-NONE inherited healthcheck", nil, oldHealth, errors.New("not found"), true},
		{"missing old image preserves explicit NONE healthcheck", nil, disabledHealth, errors.New("not found"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := configFixture()
			d.inspect.State.Running = false
			d.inspect.Config.Healthcheck = tc.containerHealth
			d.images = map[string]types.ImageInspect{
				"fixture:1": {Config: &container.Config{Healthcheck: tc.oldImageHealth}},
				"new:2":     {Config: &container.Config{Healthcheck: newHealth}},
			}
			if tc.imageErr != nil {
				d.imageErrors = map[string]error{"fixture:1": tc.imageErr}
			}
			image := "new:2"
			if _, err := d.save(model.ContainerChanges{Image: &image}, true); err != nil {
				t.Fatal(err)
			}
			if tc.wantNilHealth {
				if d.config.Healthcheck != nil {
					t.Fatalf("healthcheck not cleared: %+v", d.config.Healthcheck)
				}
				return
			}
			if !reflect.DeepEqual(d.config.Healthcheck, tc.containerHealth) {
				t.Fatalf("healthcheck = %+v, want %+v", d.config.Healthcheck, tc.containerHealth)
			}
		})
	}
}

type slowFirstInspectDocker struct {
	*configDocker
}

func (d *slowFirstInspectDocker) ContainerInspect(ctx context.Context, id string) (types.ContainerJSON, error) {
	if id == "replacement" {
		<-ctx.Done()
		return types.ContainerJSON{}, ctx.Err()
	}
	return d.configDocker.ContainerInspect(ctx, id)
}

func TestRecreationFirstInspectIsBoundedByCheckWindow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		checks model.RecreationChecks
		budget time.Duration
	}{
		{"short check uses inspect guard floor", model.RecreationChecks{HealthTimeoutSeconds: 1}, 5 * time.Second},
		{"maximum check caps inspect guard", model.RecreationChecks{HealthTimeoutSeconds: 120}, 15 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &slowFirstInspectDocker{configDocker: configFixture()}
				svc := New(d, nil)
				begin := time.Now()
				_, err := svc.SaveConfig(t.Context(), model.ContainerConfigRequest{
					ContainerID: "original", Revision: ConfigRevision(d.inspect), ConfirmRecreate: true,
					Changes: model.ContainerChanges{Cmd: []string{"new"}}, RecreationChecks: tc.checks,
				}, SaveChanges, nil)
				if err == nil || !strings.Contains(err.Error(), "检查新容器状态失败") || !strings.Contains(err.Error(), "已恢复原容器") {
					t.Fatalf("err = %v", err)
				}
				if elapsed := time.Since(begin); elapsed != tc.budget {
					t.Fatalf("elapsed = %v, want %v", elapsed, tc.budget)
				}
			})
		})
	}
}

type upgradeImageRecreationDocker struct {
	*configDocker
	createdImage           string
	overrideCreatedImageID string
	emptyCreatedImageID    bool
}

func (d *upgradeImageRecreationDocker) ContainerCreate(ctx context.Context, c *container.Config, h *container.HostConfig, n *network.NetworkingConfig, p interface{}, name string) (container.CreateResponse, error) {
	response, err := d.configDocker.ContainerCreate(ctx, c, h, n, p, name)
	if err == nil {
		d.createdImage = c.Image
	}
	return response, err
}

func (d *upgradeImageRecreationDocker) ContainerInspect(ctx context.Context, id string) (types.ContainerJSON, error) {
	if id == "replacement" {
		imageID := d.overrideCreatedImageID
		if !d.emptyCreatedImageID && imageID == "" {
			if image, ok := d.images[d.createdImage]; ok {
				imageID = image.ID
			}
		}
		return types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{ID: id, Image: imageID},
			Config:            &container.Config{Image: d.createdImage},
		}, nil
	}
	return d.configDocker.ContainerInspect(ctx, id)
}

func TestRecreationRejectsTagDriftAfterPreparationBeforeStartingReplacement(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    ConfigSaveMode
		running bool
	}{
		{"environment edit", SaveChanges, true},
		{"stopped legacy recreation", LegacyRecreate, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &upgradeImageRecreationDocker{configDocker: configFixture(), overrideCreatedImageID: "sha256:drifted"}
			d.inspect.State.Running = tc.running
			d.inspect.Image = "sha256:original"
			d.images = map[string]types.ImageInspect{"fixture:1": {ID: d.inspect.Image}}
			_, err := New(d, nil).SaveConfig(t.Context(), model.ContainerConfigRequest{
				ContainerID: d.inspect.ID, Revision: ConfigRevision(d.inspect), ConfirmRecreate: true,
				Changes: model.ContainerChanges{Env: []model.EnvVar{{Key: "A", Value: "changed"}}},
			}, tc.mode, nil)
			want := []string{"rename:backup", "create:web", "remove:replacement", "rename:web"}
			if tc.running {
				want = append(append([]string{"stop:original"}, want...), "start:original")
			}
			if err == nil || !strings.Contains(err.Error(), "镜像与预期不一致") || !slices.Equal(d.events, want) {
				t.Fatalf("err=%v events=%v want=%v", err, d.events, want)
			}
		})
	}
}

func TestRecreationOrdinaryEditRejectsResubmittedImageTagDrift(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	d.inspect.Config.Image = "fixture:1"
	d.inspect.Image = "sha256:old"
	d.images = map[string]types.ImageInspect{
		"fixture:1": {ID: "sha256:new"},
	}
	same := "fixture:1"
	_, err := d.save(model.ContainerChanges{Image: &same}, true)
	if err == nil || !strings.Contains(err.Error(), "镜像标签已指向其他版本") || len(d.events) != 0 {
		t.Fatalf("tag drift not rejected: err=%v events=%v", err, d.events)
	}
}

func TestUpgradeContainerResetsInheritedHealthcheckByImageID(t *testing.T) {
	oldHealth := &container.HealthConfig{Test: []string{"CMD", "old-check"}}
	customHealth := &container.HealthConfig{Test: []string{"CMD", "custom"}, Interval: time.Second}
	for _, tc := range []struct {
		name            string
		containerHealth *container.HealthConfig
		wantNil         bool
	}{
		{"same tag inherited healthcheck is cleared", oldHealth, true},
		{"same tag custom healthcheck override is preserved", customHealth, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := configFixture()
			d.inspect.State.Running = false
			d.inspect.Config.Image = "nginx:latest"
			d.inspect.Image = "sha256:old"
			d.inspect.Config.Healthcheck = tc.containerHealth
			d.images = map[string]types.ImageInspect{
				"nginx:latest": {ID: "sha256:new"},
				"sha256:old":   {ID: "sha256:old", Config: &container.Config{Healthcheck: oldHealth}},
			}
			wrapped := &upgradeImageRecreationDocker{configDocker: d}
			result, err := New(wrapped, nil).UpgradeContainer(context.Background(), "original", "nginx:latest", "sha256:new", model.RecreationChecks{}, nil)
			if err != nil || !result.Recreated {
				t.Fatalf("upgrade failed: result=%+v err=%v events=%v", result, err, d.events)
			}
			if tc.wantNil {
				if d.config.Healthcheck != nil {
					t.Fatalf("inherited healthcheck not cleared: %+v", d.config.Healthcheck)
				}
				return
			}
			if !reflect.DeepEqual(d.config.Healthcheck, tc.containerHealth) {
				t.Fatalf("healthcheck = %+v, want %+v", d.config.Healthcheck, tc.containerHealth)
			}
		})
	}
}

func TestUpgradeContainerRejectsImageIDDriftBeforeAndAfterCreation(t *testing.T) {
	t.Run("tag drift detected before creation", func(t *testing.T) {
		d := configFixture()
		d.inspect.State.Running = false
		d.inspect.Config.Image = "nginx:latest"
		d.inspect.Image = "sha256:old"
		d.images = map[string]types.ImageInspect{
			"nginx:latest": {ID: "sha256:other"},
			"sha256:old":   {ID: "sha256:old"},
		}
		_, err := New(d, nil).UpgradeContainer(context.Background(), "original", "nginx:latest", "sha256:new", model.RecreationChecks{}, nil)
		if err == nil || !strings.Contains(err.Error(), "镜像标签已发生变化") || len(d.events) != 0 {
			t.Fatalf("drift not rejected before mutation: err=%v events=%v", err, d.events)
		}
	})

	t.Run("tag drift after creation triggers rollback", func(t *testing.T) {
		d := configFixture()
		d.inspect.State.Running = false
		d.inspect.Config.Image = "nginx:latest"
		d.inspect.Image = "sha256:old"
		d.images = map[string]types.ImageInspect{
			"nginx:latest": {ID: "sha256:expected"},
			"sha256:old":   {ID: "sha256:old"},
		}
		wrapped := &upgradeImageRecreationDocker{configDocker: d, overrideCreatedImageID: "sha256:unexpected"}
		result, err := New(wrapped, nil).UpgradeContainer(context.Background(), "original", "nginx:latest", "sha256:expected", model.RecreationChecks{}, nil)
		if err == nil || result.Recreated || !strings.Contains(err.Error(), "已恢复原容器") || !strings.Contains(err.Error(), "镜像与预期不一致") {
			t.Fatalf("post-create drift did not roll back: result=%+v err=%v events=%v", result, err, d.events)
		}
		wantEvents := []string{"rename:backup", "create:web", "remove:replacement", "rename:web"}
		if !slices.Equal(d.events, wantEvents) {
			t.Fatalf("events = %v, want %v", d.events, wantEvents)
		}
	})

	t.Run("empty created image id triggers rollback", func(t *testing.T) {
		d := configFixture()
		d.inspect.State.Running = false
		d.inspect.Config.Image = "nginx:latest"
		d.inspect.Image = "sha256:old"
		d.images = map[string]types.ImageInspect{
			"nginx:latest": {ID: "sha256:expected"},
			"sha256:old":   {ID: "sha256:old"},
		}
		wrapped := &upgradeImageRecreationDocker{configDocker: d, emptyCreatedImageID: true}
		result, err := New(wrapped, nil).UpgradeContainer(context.Background(), "original", "nginx:latest", "sha256:expected", model.RecreationChecks{}, nil)
		if err == nil || result.Recreated || !strings.Contains(err.Error(), "已恢复原容器") || !strings.Contains(err.Error(), "镜像与预期不一致") {
			t.Fatalf("empty created image did not roll back: result=%+v err=%v events=%v", result, err, d.events)
		}
		wantEvents := []string{"rename:backup", "create:web", "remove:replacement", "rename:web"}
		if !slices.Equal(d.events, wantEvents) {
			t.Fatalf("events = %v, want %v", d.events, wantEvents)
		}
	})
}

func TestUpgradeContainerAbortsWhenOriginalImageHealthcheckCannotBeInspected(t *testing.T) {
	customHealth := &container.HealthConfig{Test: []string{"CMD", "custom"}, Interval: time.Second}
	for _, tc := range []struct {
		name            string
		containerHealth *container.HealthConfig
		wantErr         bool
	}{
		{"custom healthcheck inspection failure aborts before mutation", customHealth, true},
		{"explicit NONE healthcheck inspection failure keeps going", &container.HealthConfig{Test: []string{"NONE"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := configFixture()
			d.inspect.State.Running = tc.wantErr
			d.inspect.Config.Image = "nginx:latest"
			d.inspect.Image = "sha256:old"
			d.inspect.Config.Healthcheck = tc.containerHealth
			d.images = map[string]types.ImageInspect{
				"nginx:latest": {ID: "sha256:new"},
			}
			d.imageErrors = map[string]error{"sha256:old": errors.New("inspect unavailable")}
			wrapped := &upgradeImageRecreationDocker{configDocker: d}
			result, err := New(wrapped, nil).UpgradeContainer(context.Background(), "original", "nginx:latest", "sha256:new", model.RecreationChecks{}, nil)
			if tc.wantErr {
				if err == nil || result.Recreated || !strings.Contains(err.Error(), "无法确认原镜像健康检查配置，已中止升级") {
					t.Fatalf("upgrade did not abort: result=%+v err=%v events=%v", result, err, d.events)
				}
				if len(d.events) != 0 {
					t.Fatalf("aborted upgrade mutated container: %v", d.events)
				}
				if !reflect.DeepEqual(d.inspect.Config.Healthcheck, tc.containerHealth) {
					t.Fatalf("healthcheck changed: %+v", d.inspect.Config.Healthcheck)
				}
				return
			}
			if err != nil || !result.Recreated || !reflect.DeepEqual(d.config.Healthcheck, tc.containerHealth) {
				t.Fatalf("NONE upgrade failed: result=%+v err=%v healthcheck=%+v events=%v", result, err, d.config.Healthcheck, d.events)
			}
		})
	}
}

func TestRecreationAcceptsHealthcheckAtFinalDeadlineProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		starting := runningWithHealth("starting")
		healthy := runningWithHealth("healthy")
		docker := &recreationProbeDocker{
			configDocker: configFixture(), healthcheck: []string{"CMD", "check"},
			states: []types.ContainerState{starting, starting, healthy},
		}
		svc := New(docker, nil)
		svc.recreationProbeInterval = 500 * time.Millisecond
		begin := time.Now()
		result, err := svc.SaveConfig(t.Context(), model.ContainerConfigRequest{
			ContainerID: "original", Revision: ConfigRevision(docker.inspect), ConfirmRecreate: true,
			Changes:          model.ContainerChanges{Cmd: []string{"new"}},
			RecreationChecks: model.RecreationChecks{HealthTimeoutSeconds: 1},
		}, SaveChanges, nil)
		if err != nil || !result.Recreated || docker.probes < 3 {
			t.Fatalf("result=%+v err=%v probes=%d events=%v", result, err, docker.probes, docker.events)
		}
		if elapsed := time.Since(begin); elapsed != time.Second {
			t.Fatalf("elapsed = %v, want 1s", elapsed)
		}
	})
}

type emptyCreatedIDDocker struct {
	*configDocker
}

func (d *emptyCreatedIDDocker) ContainerCreate(_ context.Context, c *container.Config, h *container.HostConfig, n *network.NetworkingConfig, _ interface{}, name string) (container.CreateResponse, error) {
	d.config, d.host, d.net = c, h, n
	if err := d.event("create:" + name); err != nil {
		return container.CreateResponse{}, err
	}
	return container.CreateResponse{}, nil
}

func TestRecreationEmptyCreatedIDRollsBackAndPreservesOriginal(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	wrapped := &emptyCreatedIDDocker{configDocker: d}
	result, err := New(wrapped, nil).SaveConfig(context.Background(), model.ContainerConfigRequest{
		ContainerID: "original", Revision: ConfigRevision(d.inspect), ConfirmRecreate: true,
		Changes: model.ContainerChanges{Cmd: []string{"new"}},
	}, SaveChanges, nil)
	if err == nil || result.Recreated || !strings.Contains(err.Error(), "未返回有效容器 ID") || !strings.Contains(err.Error(), "已恢复原容器") {
		t.Fatalf("result=%+v err=%v events=%v", result, err, d.events)
	}
	wantEvents := []string{"rename:backup", "create:web", "rename:web"}
	if !slices.Equal(d.events, wantEvents) {
		t.Fatalf("events = %v, want %v", d.events, wantEvents)
	}
}

type nilBaseUpgradeDocker struct {
	*upgradeImageRecreationDocker
}

func (d *nilBaseUpgradeDocker) ContainerInspect(ctx context.Context, id string) (types.ContainerJSON, error) {
	if id == "replacement" {
		return types.ContainerJSON{}, nil
	}
	return d.configDocker.ContainerInspect(ctx, id)
}

func TestUpgradeNilCreatedInspectBaseRollsBackAndPreservesOriginal(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	d.inspect.Config.Image = "nginx:latest"
	d.inspect.Image = "sha256:old"
	d.images = map[string]types.ImageInspect{
		"nginx:latest": {ID: "sha256:expected"},
		"sha256:old":   {ID: "sha256:old"},
	}
	wrapped := &nilBaseUpgradeDocker{upgradeImageRecreationDocker: &upgradeImageRecreationDocker{configDocker: d}}
	result, err := New(wrapped, nil).UpgradeContainer(context.Background(), "original", "nginx:latest", "sha256:expected", model.RecreationChecks{}, nil)
	if err == nil || result.Recreated || !strings.Contains(err.Error(), "已恢复原容器") || !strings.Contains(err.Error(), "新容器状态缺失") {
		t.Fatalf("result=%+v err=%v events=%v", result, err, d.events)
	}
	wantEvents := []string{"rename:backup", "create:web", "remove:replacement", "rename:web"}
	if !slices.Equal(d.events, wantEvents) {
		t.Fatalf("events = %v, want %v", d.events, wantEvents)
	}
}

type ambiguousRenameDocker struct {
	*configDocker
	currentName string
}

func (d *ambiguousRenameDocker) ContainerRename(_ context.Context, id, name string) error {
	if strings.Contains(name, "-backup-") {
		d.events = append(d.events, "rename:backup")
		d.currentName = name
		return errors.New("rename transport timeout")
	}
	if err := d.event("rename:" + name); err != nil {
		return err
	}
	d.currentName = name
	return nil
}

func (d *ambiguousRenameDocker) ContainerInspect(ctx context.Context, id string) (types.ContainerJSON, error) {
	if id == "original" {
		info := d.inspect
		base := *info.ContainerJSONBase
		base.Name = "/" + d.currentName
		info.ContainerJSONBase = &base
		return info, nil
	}
	return d.configDocker.ContainerInspect(ctx, id)
}

func TestRecreationAmbiguousRenameFailureRestoresOriginalName(t *testing.T) {
	d := configFixture()
	d.inspect.State.Running = false
	wrapped := &ambiguousRenameDocker{configDocker: d, currentName: "web"}
	result, err := New(wrapped, nil).SaveConfig(context.Background(), model.ContainerConfigRequest{
		ContainerID: "original", Revision: ConfigRevision(d.inspect), ConfirmRecreate: true,
		Changes: model.ContainerChanges{Cmd: []string{"new"}},
	}, SaveChanges, nil)
	if err == nil || result.Recreated || !strings.Contains(err.Error(), "已恢复原容器") || !strings.Contains(err.Error(), "rename transport timeout") {
		t.Fatalf("result=%+v err=%v events=%v name=%q", result, err, d.events, wrapped.currentName)
	}
	wantEvents := []string{"rename:backup", "rename:web"}
	if !slices.Equal(d.events, wantEvents) {
		t.Fatalf("events = %v, want %v", d.events, wantEvents)
	}
	if wrapped.currentName != "web" {
		t.Fatalf("original name not restored: %q", wrapped.currentName)
	}
}

func TestRecreationCloseWaitsForInFlightAndRejectsNewRecreations(t *testing.T) {
	const longID = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base := configFixture()
	base.inspect.ID = longID
	d := &protectedRecreationDocker{
		configDocker: base, blockCreate: true,
		entered: make(chan struct{}), release: make(chan struct{}),
	}
	svc := New(d, cacherepo.New())
	recreationDone := make(chan error, 1)
	go func() {
		result, err := svc.SaveConfig(ctx, model.ContainerConfigRequest{
			ContainerID: longID, Revision: ConfigRevision(base.inspect), ConfirmRecreate: true,
			Changes: model.ContainerChanges{Cmd: []string{"new"}},
		}, SaveChanges, nil)
		if err == nil && !result.Recreated {
			err = errors.New("container was not recreated")
		}
		recreationDone <- err
	}()
	select {
	case <-d.entered:
	case err := <-recreationDone:
		t.Fatalf("recreation finished before gate: %v", err)
	case <-ctx.Done():
		t.Fatal("recreation did not reach gate")
	}

	closeDone := make(chan struct{})
	go func() {
		svc.Close(ctx)
		close(closeDone)
	}()

	deadline := time.Now().Add(time.Second)
	for {
		svc.recreateMu.Lock()
		closing := svc.recreateClosing
		svc.recreateMu.Unlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close did not mark service as closing")
		}
		time.Sleep(time.Millisecond)
	}

	plan := &configPlan{
		original:  base.inspect,
		confirmed: true,
		changes:   model.ContainerChanges{Cmd: []string{"new"}},
		mode:      SaveChanges,
		name:      "web",
		host:      *base.inspect.HostConfig,
	}
	if _, err := svc.recreateContainer(context.Background(), plan, nil); err == nil || !strings.Contains(err.Error(), "服务正在关闭，已拒绝容器重建") {
		t.Fatalf("new recreation not rejected while closing: %v", err)
	}

	select {
	case <-closeDone:
		t.Fatal("Close returned while recreation was still in flight")
	case <-time.After(20 * time.Millisecond):
	}

	close(d.release)
	select {
	case err := <-recreationDone:
		if err != nil {
			t.Fatalf("recreation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("recreation did not finish")
	}
	select {
	case <-closeDone:
	case <-ctx.Done():
		t.Fatal("Close did not return after recreation finished")
	}
}
