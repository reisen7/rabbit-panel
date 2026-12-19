package schedule

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	model "rabbit-panel/model/schedule"
	"rabbit-panel/repository/sqlite"
)

func TestNextAtUsesTaskZoneAndSkipsMissingDSTHour(t *testing.T) {
	for _, tc := range []struct{ cron, zone, start, want string }{
		{"0 3 * * *", "Asia/Shanghai", "2026-12-16T18:59:59Z", "2026-12-16T19:00:00Z"},
		{"0 3 * * *", "UTC", "2026-12-16T03:00:00Z", "2026-12-17T03:00:00Z"},
		{"30 2 * * *", "America/New_York", "2026-03-08T05:00:00Z", "2026-03-09T06:30:00Z"},
		{"*/15 * * * *", "UTC", "2026-12-16T00:16:00Z", "2026-12-16T00:30:00Z"},
	} {
		start, _ := time.Parse(time.RFC3339, tc.start)
		n, err := NextAt(model.Timing{Cron: tc.cron, Timezone: tc.zone}, start)
		if err != nil || time.Unix(n, 0).UTC().Format(time.RFC3339) != tc.want {
			t.Errorf("%+v: %d %v", tc, n, err)
		}
	}
}

func TestInvalidScheduleIsRejected(t *testing.T) {
	for _, rule := range []model.Timing{
		{Cron: "0 0 31 2 *", Timezone: "UTC"}, {Cron: "0 24 * * *", Timezone: "UTC"},
		{Cron: "* * * * *", Timezone: "Unknown/Area"}, {Cron: "* * * * * *", Timezone: "UTC"},
		{Cron: "@every 1s", Timezone: "UTC"}, {Cron: "*/0 * * * *", Timezone: "UTC"},
	} {
		if _, err := NextAt(rule, time.Now()); !errors.Is(err, model.ErrInvalid) {
			t.Errorf("%v: %v", rule, err)
		}
	}
}

type testExecutor struct {
	block chan struct{}
	err   error
	calls int
}

func (e *testExecutor) Resolve(context.Context, string) (string, string, error) {
	return strings.Repeat("a", 64), "web", nil
}
func (e *testExecutor) Execute(ctx context.Context, _ model.Task) error {
	e.calls++
	if e.block != nil {
		select {
		case <-e.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return e.err
}

func setup(t *testing.T) (*Service, *testExecutor, model.Task) {
	t.Helper()
	repo, err := sqlite.New(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &testExecutor{}
	s := New(ctx, repo, e)
	t.Cleanup(func() { cancel(); s.jobs.Wait(); repo.Close() })
	spec := model.Spec{Name: " web ", Action: "restart", Enabled: true, ContainerID: "aaaaaaaaaaaa", Timing: model.Timing{Cron: "* * * * *", Timezone: "UTC"}}
	id, err := s.Save(ctx, 0, 0, spec)
	if err != nil {
		t.Fatal(err)
	}
	task, err := repo.Schedule(id)
	if err != nil || len(task.ContainerID) != 64 || task.Name != "web" || task.NextAt <= 0 {
		t.Fatalf("%+v %v", task, err)
	}
	return s, e, task
}

func TestDispatchClaimsOccurrenceOnceAndSkipsDowntime(t *testing.T) {
	s, e, task := setup(t)
	due := time.Unix(task.NextAt, 0)
	s.dispatch(due.Add(-time.Second))
	s.dispatch(due)
	s.jobs.Wait()
	s.dispatch(due)
	s.dispatch(due.Add(3 * time.Minute))
	s.jobs.Wait()
	runs, err := s.History(task.ID)
	if err != nil || len(runs) != 2 || runs[1].Status != "success" || runs[0].Message != "missed" || e.calls != 1 {
		t.Fatalf("%v %+v calls=%d", err, runs, e.calls)
	}
	current, _ := s.repo.Schedule(task.ID)
	if current.NextAt != task.NextAt+240 {
		t.Fatal(current)
	}
	if _, err := s.repo.ClaimSchedule(task, task.NextAt+60, model.Run{}); !errors.Is(err, model.ErrConflict) {
		t.Fatal(err)
	}
}

func TestManualRunExcludesSameContainerAndPausingPreservesHistory(t *testing.T) {
	s, e, task := setup(t)
	e.block = make(chan struct{})
	if err := s.RunNow(task.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(task.ID, 1); !errors.Is(err, model.ErrBusy) {
		t.Fatal(err)
	}
	second, err := s.Save(t.Context(), 0, 0, task.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RunNow(second, 1); !errors.Is(err, model.ErrBusy) {
		t.Fatal(err)
	}
	s.dispatch(time.Unix(task.NextAt, 0))
	close(e.block)
	s.jobs.Wait()
	if err = s.SetEnabled(task.ID, 1, false); err != nil {
		t.Fatal(err)
	}
	if err = s.SetEnabled(task.ID, 1, true); !errors.Is(err, model.ErrConflict) {
		t.Fatal(err)
	}
	current, err := s.repo.Schedule(task.ID)
	if err != nil || current.Enabled || current.NextAt != 0 {
		t.Fatal(current, err)
	}
	e.err = errors.New("container missing")
	if err = s.RunNow(task.ID, 2); err != nil {
		t.Fatal(err)
	}
	s.jobs.Wait()
	runs, err := s.History(task.ID)
	if err != nil || len(runs) != 3 || runs[1].Message != "busy" || runs[0].Status != "failed" || runs[0].Message != "container missing" || runs[0].Trigger != "manual" {
		t.Fatal(runs, err)
	}
	if err = s.Delete(task.ID, 2); err != nil {
		t.Fatal(err)
	}
	if data, err := s.repo.ScheduleHistory(task.ID); err != nil || len(data) != 0 {
		t.Fatal(data, err)
	}
}

func TestRestartRecoversInterruptedRunsAndKeepsOnlyFifty(t *testing.T) {
	s, _, task := setup(t)
	for i := 0; i < 51; i++ {
		if _, err := s.repo.ClaimSchedule(task, task.NextAt, model.Run{Status: "success"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.repo.ClaimSchedule(task, task.NextAt, model.Run{Status: "running"}); err != nil {
		t.Fatal(err)
	}
	if err := s.repo.InterruptScheduleRuns(123); err != nil {
		t.Fatal(err)
	}
	runs, err := s.History(task.ID)
	if err != nil || len(runs) != 50 || runs[0].Status != "interrupted" || runs[0].FinishedAt != 123 || runs[49].ID != 3 {
		t.Fatal(runs, err)
	}
}

func TestEditInvalidatesPreviouslyReadDueTask(t *testing.T) {
	s, e, task := setup(t)
	spec := task.Spec
	spec.Action = "remove"
	if _, err := s.Save(t.Context(), task.ID, 1, spec); !errors.Is(err, model.ErrInvalid) {
		t.Fatal(err)
	}
	spec.Action = "check"
	if _, err := s.Save(t.Context(), task.ID, 1, spec); err != nil {
		t.Fatal(err)
	}
	if err := s.launch(task, time.Unix(task.NextAt, 0), "scheduled"); !errors.Is(err, model.ErrConflict) {
		t.Fatal(err)
	}
	if e.calls != 0 {
		t.Fatal("stale action executed")
	}
}

func TestBackgroundSchedulerClaimsDueTaskAndCancelsOnClose(t *testing.T) {
	s, e, task := setup(t)
	task.NextAt = time.Now().Unix()
	if _, err := s.repo.SaveSchedule(task); err != nil {
		t.Fatal(err)
	}
	e.block = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	service := New(ctx, s.repo, e)
	service.Start()
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, err := service.List()
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == 1 && data[0].LastStatus == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("due task was not claimed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	service.Wait(context.Background())
	runs, err := service.History(task.ID)
	if err != nil || len(runs) != 1 || runs[0].Status != "interrupted" || e.calls != 1 {
		t.Fatal(runs, err)
	}
}

type targetExecutor struct {
	Executor
	targets chan string
}

func (e targetExecutor) Execute(_ context.Context, t model.Task) error {
	e.targets <- t.ContainerID
	return nil
}

func TestReplaceContainerIDPreservesTasksAndDispatchesToReplacement(t *testing.T) {
	s, _, exact := setup(t)
	s.executor = targetExecutor{Executor: s.executor, targets: make(chan string, 1)}
	targets := s.executor.(targetExecutor).targets
	oldID := exact.ContainerID
	newID := strings.Repeat("b", 64)
	save := func(target string) model.Task {
		t.Helper()
		task := exact
		task.ID = 0
		task.ContainerID = target
		task.Enabled = false
		task.NextAt = 0
		id, err := s.repo.SaveSchedule(task)
		if err != nil {
			t.Fatal(err)
		}
		task, err = s.repo.Schedule(id)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	short := save(oldID[:12])
	unrelated := save(oldID[:12] + strings.Repeat("c", 52))
	if _, err := s.repo.ClaimSchedule(exact, exact.NextAt, model.Run{Status: "success", StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	history, err := s.History(exact.ID)
	if err != nil || len(history) != 1 {
		t.Fatalf("history: %+v, %v", history, err)
	}
	exact, err = s.repo.Schedule(exact.ID)
	if err != nil {
		t.Fatal(err)
	}
	<-s.wake
	if count, err := s.ReplaceContainerID(context.Background(), oldID, newID); count != 2 || err != nil {
		t.Fatalf("migrated %d: %v", count, err)
	}
	select {
	case <-s.wake:
	default:
		t.Fatal("scheduler was not woken")
	}
	for _, want := range []model.Task{exact, short, unrelated} {
		if want.ID != unrelated.ID {
			want.ContainerID = newID
		}
		got, err := s.repo.Schedule(want.ID)
		if err != nil || got != want {
			t.Fatalf("got %+v, %v; want %+v", got, err, want)
		}
	}
	got, err := s.History(exact.ID)
	if err != nil || len(got) != 1 || got[0] != history[0] {
		t.Fatalf("history changed: %+v, %v", got, err)
	}
	if _, err := s.repo.ClaimSchedule(exact, exact.NextAt, model.Run{}); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("stale occurrence claimed: %v", err)
	}
	if s.dispatch(time.Unix(exact.NextAt, 0)) {
		t.Fatal("dispatch needs retry")
	}
	s.jobs.Wait()
	select {
	case target := <-targets:
		if target != newID {
			t.Fatalf("dispatch target=%s", target)
		}
	default:
		t.Fatal("replacement not dispatched")
	}
}
