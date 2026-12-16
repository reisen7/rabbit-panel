package schedule

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	model "rabbit-panel/model/schedule"
)

type timerRepository struct {
	Repository
	reads         atomic.Int32
	attempts      atomic.Int32
	failNextClaim bool
}

func (r *timerRepository) NextScheduleAt() (int64, error) {
	r.reads.Add(1)
	return r.Repository.NextScheduleAt()
}

func (r *timerRepository) DueSchedules(now int64) ([]model.Task, error) {
	r.reads.Add(1)
	return r.Repository.DueSchedules(now)
}

func (r *timerRepository) ClaimSchedule(t model.Task, next int64, run model.Run) (int64, error) {
	r.attempts.Add(1)
	if r.failNextClaim {
		r.failNextClaim = false
		return 0, errors.New("temporary write failure")
	}
	return r.Repository.ClaimSchedule(t, next, run)
}

type timerExecutor struct {
	Executor
	calls   atomic.Int32
	release chan struct{}
}

func (e *timerExecutor) Execute(ctx context.Context, task model.Task) error {
	e.calls.Add(1)
	if e.release != nil {
		select {
		case <-e.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func startTimer(t *testing.T, repo Repository, executor Executor) *Service {
	ctx, cancel := context.WithCancel(t.Context())
	s := New(ctx, repo, executor)
	s.Start()
	synctest.Wait()
	t.Cleanup(func() { cancel(); s.Wait(context.Background()) })
	return s
}

func TestTimerFiresOnDeadlineRegardlessOfStartupOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(3250 * time.Millisecond)
		original, _, task := setup(t)
		e := &timerExecutor{Executor: original.executor}
		s := startTimer(t, original.repo, e)
		deadline := time.Unix(task.NextAt, 0)
		time.Sleep(time.Until(deadline) - time.Nanosecond)
		synctest.Wait()
		if e.calls.Load() != 0 {
			t.Fatal("ran early")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		runs, err := s.History(task.ID)
		if err != nil || len(runs) != 1 || runs[0].StartedAt != task.NextAt || e.calls.Load() != 1 {
			t.Fatalf("deadline missed: %v %v", runs, err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if e.calls.Load() != 2 {
			t.Fatalf("expected rearmed timer, got %d runs", e.calls.Load())
		}
	})
}

func TestTimerReplansOnChangesAndDoesNotPollIdleSQLite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original, _, task := setup(t)
		e := &timerExecutor{Executor: original.executor}
		repo := &timerRepository{Repository: original.repo}
		s := startTimer(t, repo, e)
		if err := s.SetEnabled(task.ID, 1, false); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		reads := repo.reads.Load()
		time.Sleep(time.Hour)
		synctest.Wait()
		if repo.reads.Load() != reads || e.calls.Load() != 0 {
			t.Fatalf("paused: %d extra reads, %d runs", repo.reads.Load()-reads, e.calls.Load())
		}
		task.Cron = "0 3 * * *"
		id, err := s.Save(t.Context(), 0, 0, task.Spec)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		reads = repo.reads.Load()
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if repo.reads.Load() != reads {
			t.Fatal("long wait polled database")
		}
		task.Cron = "* * * * *"
		if _, err = s.Save(t.Context(), id, 1, task.Spec); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(time.Minute)
		synctest.Wait()
		if e.calls.Load() != 1 {
			t.Fatal("earlier schedule did not replace deadline")
		}
		if err := s.Delete(id, 2); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		reads = repo.reads.Load()
		time.Sleep(time.Hour)
		synctest.Wait()
		if repo.reads.Load() != reads || e.calls.Load() != 1 {
			t.Fatal("deleted task still wakes scheduler")
		}
		if err := s.SetEnabled(task.ID, 2, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(time.Minute)
		synctest.Wait()
		if e.calls.Load() != 2 {
			t.Fatal("resume did not wake scheduler")
		}
	})
}

func TestTimerBacksOffAfterClaimFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original, _, _ := setup(t)
		e := &timerExecutor{Executor: original.executor}
		repo := &timerRepository{Repository: original.repo, failNextClaim: true}
		startTimer(t, repo, e)
		time.Sleep(time.Minute + 900*time.Millisecond)
		synctest.Wait()
		if repo.attempts.Load() != 1 || e.calls.Load() != 0 {
			t.Fatal("retried too early or executed unclaimed task")
		}
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if repo.attempts.Load() != 2 || e.calls.Load() != 1 {
			t.Fatal("failed claim not retried")
		}
	})
}

func TestTimerWakesWaitingTaskWhenCapacityReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original, _, task := setup(t)
		e := &timerExecutor{Executor: original.executor, release: make(chan struct{}, 1)}
		task.ID = 0
		for i := 0; i < maxConcurrentTasks; i++ {
			task.ContainerID = fmt.Sprintf("%064x", i)
			if _, err := original.repo.SaveSchedule(task); err != nil {
				t.Fatal(err)
			}
		}
		startTimer(t, original.repo, e)
		time.Sleep(time.Minute)
		synctest.Wait()
		if e.calls.Load() != maxConcurrentTasks {
			t.Fatal("concurrency limit not respected")
		}
		e.release <- struct{}{}
		synctest.Wait()
		if e.calls.Load() != maxConcurrentTasks+1 {
			t.Fatal("waiting task did not start immediately")
		}
	})
}
