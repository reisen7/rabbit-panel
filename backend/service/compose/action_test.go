package compose

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	filerepo "rabbit-panel/repository/file"
)

func newActionTestService(t *testing.T, runner CommandRunner, projects ...string) (*Service, *filerepo.Store) {
	t.Helper()
	t.Chdir(t.TempDir())
	repo := filerepo.New()
	if err := repo.EnsureComposeDir(); err != nil {
		t.Fatal(err)
	}
	for _, name := range projects {
		if err := repo.CreateComposeProject(name, "services: {}\n"); err != nil {
			t.Fatal(err)
		}
	}
	svc := New(&countingDockerRepo{}, repo, WithCommandRunner(runner))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Close(ctx)
	})
	return svc, repo
}

func waitForActionStatus(t *testing.T, svc *Service, project string, ready func(ActionState) bool) ActionState {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		state, err := svc.GetActionStatus(project)
		if err != nil {
			t.Fatalf("GetActionStatus: %v", err)
		}
		if ready(state) {
			return state
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for action status, last=%+v", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMutatingActionContinuesAfterClientDisconnect(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	canceled := make(chan bool, 1)
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		close(started)
		fmt.Fprintln(output, "step one")
		<-release
		select {
		case <-ctx.Done():
			canceled <- true
			return ctx.Err()
		default:
			canceled <- false
		}
		fmt.Fprintln(output, "step two")
		return nil
	}
	svc, _ := newActionTestService(t, runner, "demo")

	sub, err := svc.StartMutatingAction("demo", "restart")
	if err != nil {
		t.Fatalf("StartMutatingAction: %v", err)
	}
	if sub.TaskID() == "" {
		t.Fatal("empty task id")
	}

	reqCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	type streamOutcome struct {
		status       string
		errText      string
		disconnected bool
	}
	streamDone := make(chan streamOutcome, 1)
	lines := make(chan string, 4)
	go func() {
		status, errText, disconnected := sub.Stream(reqCtx, func(line string) { lines <- line })
		streamDone <- streamOutcome{status, errText, disconnected}
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("runner did not start")
	}
	select {
	case line := <-lines:
		if line != "step one" {
			t.Fatalf("first line = %q", line)
		}
	case <-time.After(time.Second):
		t.Fatal("first line was not streamed")
	}
	cancelRequest()

	select {
	case outcome := <-streamDone:
		if !outcome.disconnected {
			t.Fatalf("Stream returned %+v, want clientDisconnected", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("Stream did not return after client disconnect")
	}

	close(release)
	state := waitForActionStatus(t, svc, "demo", func(s ActionState) bool {
		return s.Status == "success"
	})
	if state.TaskID != sub.TaskID() || state.Action != "restart" || state.Project != "demo" {
		t.Fatalf("unexpected state: %+v", state)
	}
	if !strings.Contains(state.Output, "step one") || !strings.Contains(state.Output, "step two") {
		t.Fatalf("missing output: %q", state.Output)
	}
	if state.FinishedAt.IsZero() {
		t.Fatal("finished_at not recorded")
	}
	if wasCanceled := <-canceled; wasCanceled {
		t.Fatal("client disconnect canceled the background command")
	}
}

func TestMutatingActionRejectsSameProjectAndAllowsDifferentProject(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		fmt.Fprintf(output, "run in %s\n", filepath.Base(dir))
		return nil
	}
	svc, repo := newActionTestService(t, runner, "demo", "other")

	sub1, err := svc.StartMutatingAction("demo", "up")
	if err != nil {
		t.Fatalf("StartMutatingAction demo: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first action did not start")
	}

	if _, err := svc.StartMutatingAction("demo", "down"); !errors.Is(err, ErrActionRunning) {
		t.Fatalf("same project second action err = %v, want ErrActionRunning", err)
	}
	if err := svc.DeleteProject("demo"); !errors.Is(err, ErrActionRunning) {
		t.Fatalf("delete during action err = %v, want ErrActionRunning", err)
	}
	if !repo.ComposeProjectExists("demo") {
		t.Fatal("project was deleted while action was running")
	}
	if _, err := svc.StartMutatingAction("demo", "logs"); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("logs via StartMutatingAction err = %v, want ErrInvalidAction", err)
	}
	if _, err := svc.StartMutatingAction("demo", "bogus"); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("bogus action err = %v, want ErrInvalidAction", err)
	}

	sub2, err := svc.StartMutatingAction("other", "restart")
	if err != nil {
		t.Fatalf("different project action: %v", err)
	}
	if status, _, disconnected := sub2.Stream(context.Background(), nil); disconnected || status != "success" {
		t.Fatalf("other project stream status=%q disconnected=%v", status, disconnected)
	}

	close(release)
	waitForActionStatus(t, svc, "demo", func(s ActionState) bool { return s.Status == "success" })
	state, err := svc.GetActionStatus("demo")
	if err != nil {
		t.Fatalf("GetActionStatus: %v", err)
	}
	if state.TaskID != sub1.TaskID() {
		t.Fatalf("task id changed: got %q want %q", state.TaskID, sub1.TaskID())
	}

	if err := svc.DeleteProject("demo"); err != nil {
		t.Fatalf("delete after completion: %v", err)
	}
	state, err = svc.GetActionStatus("demo")
	if err != nil {
		t.Fatalf("GetActionStatus after delete: %v", err)
	}
	if state.Status != "idle" {
		t.Fatalf("history not cleared after delete: %+v", state)
	}
}

func TestActionOutputKeepsBoundedTail(t *testing.T) {
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		fmt.Fprintln(output, "FIRST-MARKER")
		for i := 0; i < 2000; i++ {
			fmt.Fprintf(output, "line-%04d %s\n", i, strings.Repeat("x", 80))
		}
		fmt.Fprintln(output, "LAST-MARKER")
		return nil
	}
	svc, _ := newActionTestService(t, runner, "demo")

	sub, err := svc.StartMutatingAction("demo", "pull")
	if err != nil {
		t.Fatalf("StartMutatingAction: %v", err)
	}
	if status, errText, _ := sub.Stream(context.Background(), nil); status != "success" || errText != "" {
		t.Fatalf("stream status=%q err=%q", status, errText)
	}
	state, err := svc.GetActionStatus("demo")
	if err != nil {
		t.Fatalf("GetActionStatus: %v", err)
	}
	if len(state.Output) > maxActionOutputBytes {
		t.Fatalf("output bytes = %d, want <= %d", len(state.Output), maxActionOutputBytes)
	}
	if strings.Contains(state.Output, "FIRST-MARKER") {
		t.Fatal("oldest output was not trimmed")
	}
	if !strings.Contains(state.Output, "LAST-MARKER") {
		t.Fatal("latest output tail was lost")
	}
}

func TestLogsActionCancelsWithRequestContext(t *testing.T) {
	entered := make(chan struct{})
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		if len(args) < 4 || args[3] != "logs" {
			return fmt.Errorf("unexpected args: %v", args)
		}
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	svc, _ := newActionTestService(t, runner, "demo")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.ExecuteAction(ctx, "demo", "logs", io.Discard) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("logs runner did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("logs err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("logs did not cancel with request context")
	}
}

func TestActionTimeoutFailsTask(t *testing.T) {
	entered := make(chan struct{})
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	svc, _ := newActionTestService(t, runner, "demo")
	svc.timeouts.restart = 30 * time.Millisecond

	sub, err := svc.StartMutatingAction("demo", "restart")
	if err != nil {
		t.Fatalf("StartMutatingAction: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("runner did not start")
	}
	status, errText, disconnected := sub.Stream(context.Background(), nil)
	if disconnected || status != "failed" || !strings.Contains(errText, context.DeadlineExceeded.Error()) {
		t.Fatalf("status=%q err=%q disconnected=%v", status, errText, disconnected)
	}
	state, err := svc.GetActionStatus("demo")
	if err != nil {
		t.Fatalf("GetActionStatus: %v", err)
	}
	if state.Status != "failed" || state.FinishedAt.IsZero() {
		t.Fatalf("unexpected state: %+v", state)
	}
}

func TestCloseWaitsForRunningActionThenCancelsAfterDeadline(t *testing.T) {
	t.Run("waits for natural completion", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
			close(entered)
			select {
			case <-release:
				fmt.Fprintln(output, "done")
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		svc, _ := newActionTestService(t, runner, "demo")
		if _, err := svc.StartMutatingAction("demo", "up"); err != nil {
			t.Fatalf("StartMutatingAction: %v", err)
		}
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("runner did not start")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		closed := make(chan struct{})
		go func() {
			svc.Close(ctx)
			close(closed)
		}()
		select {
		case <-closed:
			t.Fatal("Close returned before the running action finished")
		case <-time.After(30 * time.Millisecond):
		}
		close(release)
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("Close did not return after action finished")
		}
		state, err := svc.GetActionStatus("demo")
		if err != nil {
			t.Fatalf("GetActionStatus: %v", err)
		}
		if state.Status != "success" || !strings.Contains(state.Output, "done") {
			t.Fatalf("unexpected state: %+v", state)
		}
	})

	t.Run("cancels when context deadline expires", func(t *testing.T) {
		entered := make(chan struct{})
		canceled := make(chan struct{})
		runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return ctx.Err()
		}
		svc, _ := newActionTestService(t, runner, "demo")
		if _, err := svc.StartMutatingAction("demo", "restart"); err != nil {
			t.Fatalf("StartMutatingAction: %v", err)
		}
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("runner did not start")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		start := time.Now()
		svc.Close(ctx)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Close took too long: %v", elapsed)
		}
		select {
		case <-canceled:
		default:
			t.Fatal("Close did not cancel the running action")
		}
		state, err := svc.GetActionStatus("demo")
		if err != nil {
			t.Fatalf("GetActionStatus: %v", err)
		}
		if state.Status != "failed" {
			t.Fatalf("status = %q, want failed", state.Status)
		}
	})
}

func TestGetActionStatusIdleAndInvalidProject(t *testing.T) {
	svc, _ := newActionTestService(t, func(context.Context, string, []string, io.Writer) error { return nil }, "demo")
	state, err := svc.GetActionStatus("demo")
	if err != nil {
		t.Fatalf("GetActionStatus: %v", err)
	}
	if state.Project != "demo" || state.Status != "idle" || state.TaskID != "" {
		t.Fatalf("unexpected idle state: %+v", state)
	}
	if _, err := svc.GetActionStatus("../escape"); err == nil {
		t.Fatal("invalid project name was accepted")
	}
}
