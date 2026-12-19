package schedule

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	model "rabbit-panel/model/schedule"
)

type Repository interface {
	Schedules() ([]model.Task, error)
	ReplaceScheduleContainerID(context.Context, string, string, string) (int, error)
	Schedule(int64) (model.Task, error)
	NextScheduleAt() (int64, error)
	DueSchedules(int64) ([]model.Task, error)
	SaveSchedule(model.Task) (int64, error)
	DeleteSchedule(id, revision int64) error
	ClaimSchedule(model.Task, int64, model.Run) (int64, error)
	FinishScheduleRun(int64, model.Run) error
	InterruptScheduleRuns(int64) error
	ScheduleHistory(int64) ([]model.Run, error)
}

type Executor interface {
	Resolve(ctx context.Context, id string) (fullID, name string, err error)
	Execute(context.Context, model.Task) error
}

type Service struct {
	repo     Repository
	executor Executor
	ctx      context.Context
	mu       sync.Mutex
	// One operation per container, including manual runs and different tasks.
	active map[int64]string
	jobs   sync.WaitGroup
	wake   chan struct{}
	done   chan struct{}
}

func New(parent context.Context, repo Repository, executor Executor) *Service {
	return &Service{
		repo: repo, executor: executor, ctx: parent,
		active: make(map[int64]string),
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
}

// Start is called once per node before accepting requests.
func (s *Service) Start() {
	if err := s.repo.InterruptScheduleRuns(time.Now().Unix()); err != nil {
		log.Printf("恢复定时任务记录: %v", err)
	}
	go s.run()
}

// The app cancels the parent context before waiting and closing SQLite.
func (s *Service) Wait(ctx context.Context) {
	select {
	case <-s.done:
	case <-ctx.Done():
		log.Printf("等待定时任务退出: %v", ctx.Err())
	}
}

func (s *Service) List() ([]model.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tasks, err := s.repo.Schedules()
	for i := range tasks {
		if s.active[tasks[i].ID] != "" {
			tasks[i].LastStatus = "running"
		}
	}
	return tasks, err
}

// ReplaceContainerID retargets persisted occurrences without changing their timing or revision.
func (s *Service) ReplaceContainerID(ctx context.Context, oldID, newID string) (int, error) {
	if len(oldID) != 64 || len(newID) != 64 || !containerID.MatchString(oldID) || !containerID.MatchString(newID) {
		return 0, fmt.Errorf("%w: 迁移需要完整容器 ID", model.ErrInvalid)
	}
	if oldID == newID {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	shortID := oldID[:12]
	count, err := s.repo.ReplaceScheduleContainerID(ctx, oldID, shortID, newID)
	if err != nil {
		return 0, err
	}
	for id, target := range s.active {
		if target == oldID || target == shortID {
			s.active[id] = newID
		}
	}
	// The timer reads SQLite on wake; no separate cron registration is kept.
	if count > 0 {
		s.wakeScheduler()
	}
	return count, nil
}

func (s *Service) History(id int64) ([]model.Run, error) {
	if _, err := s.repo.Schedule(id); err != nil {
		return nil, err
	}
	return s.repo.ScheduleHistory(id)
}

var containerID = regexp.MustCompile("^(?:[a-f0-9]{12}|[a-f0-9]{64})$")

func (s *Service) Save(ctx context.Context, id, revision int64, spec model.Spec) (int64, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Cron = strings.Join(strings.Fields(spec.Cron), " ")
	if spec.Name == "" || utf8.RuneCountInString(spec.Name) > 80 || !containerID.MatchString(spec.ContainerID) {
		return 0, fmt.Errorf("%w: 请填写任务名称并选择容器", model.ErrInvalid)
	}
	switch spec.Action {
	case "start", "stop", "restart", "check":
	default:
		return 0, fmt.Errorf("%w: 不支持的操作", model.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	fullID, name, err := s.executor.Resolve(ctx, spec.ContainerID)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", model.ErrInvalid, err)
	}
	spec.ContainerID = fullID
	if id != 0 {
		if _, err = s.current(id, revision); err != nil {
			return 0, err
		}
	}
	return s.persist(model.Task{Spec: spec, ID: id, Revision: revision, ContainerName: name})
}

func (s *Service) persist(t model.Task) (int64, error) {
	next, err := NextAt(t.Timing, time.Now())
	if err != nil {
		return 0, err
	}
	t.NextAt = next
	if !t.Enabled {
		t.NextAt = 0
	}
	return s.saveSchedule(t)
}

func (s *Service) saveSchedule(t model.Task) (int64, error) {
	id, err := s.repo.SaveSchedule(t)
	if err == nil {
		s.wakeScheduler()
	}
	return id, err
}

// Pausing and deleting must still work after the Docker container disappears.
func (s *Service) SetEnabled(id, revision int64, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.current(id, revision)
	if err != nil {
		return err
	}
	t.Enabled = enabled
	if !enabled {
		t.NextAt = 0
		_, err = s.saveSchedule(t)
		return err
	}
	_, err = s.persist(t)
	return err
}

func (s *Service) Delete(id, revision int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.current(id, revision); err != nil {
		return err
	}
	if err := s.repo.DeleteSchedule(id, revision); err != nil {
		return err
	}
	s.wakeScheduler()
	return nil
}

func (s *Service) current(id, revision int64) (model.Task, error) {
	t, err := s.repo.Schedule(id)
	if err != nil {
		return t, err
	}
	if t.Revision != revision {
		return t, model.ErrConflict
	}
	if s.active[id] != "" {
		return t, model.ErrBusy
	}
	return t, nil
}

func (s *Service) RunNow(id, revision int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.current(id, revision)
	if err != nil {
		return err
	}
	return s.launch(t, time.Now(), "manual")
}

const maxConcurrentTasks = 8

var errCapacity = fmt.Errorf("%w: 节点任务并发已达上限", model.ErrConflict)

func (s *Service) dispatch(now time.Time) (retry bool) {
	due, err := s.repo.DueSchedules(now.Unix())
	if err != nil {
		log.Printf("读取定时任务: %v", err)
		return true
	}
	for _, task := range due {
		s.mu.Lock()
		err = s.launch(task, now, "scheduled")
		s.mu.Unlock()
		if err == errCapacity {
			return true
		}
		if err != nil && !errors.Is(err, model.ErrConflict) && !errors.Is(err, context.Canceled) {
			log.Printf("调度任务 %d: %v", task.ID, err)
			retry = true
		}
	}
	return retry
}

func (s *Service) launch(t model.Task, now time.Time, trigger string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if len(s.active) >= maxConcurrentTasks {
		return errCapacity
	}
	busy := false
	for id, target := range s.active {
		if id == t.ID || target == t.ContainerID {
			busy = true
			break
		}
	}
	run := model.Run{StartedAt: now.Unix(), Trigger: trigger, Status: "running"}
	next := t.NextAt
	if trigger == "scheduled" {
		var err error
		next, err = NextAt(t.Timing, now)
		if err != nil {
			return err
		}
		// Don't replay old operations after a node comes back online.
		switch {
		case now.Unix()-t.NextAt >= 60:
			run.Message = "missed"
		case busy:
			run.Message = "busy"
		}
		if run.Message != "" {
			run.Status = "skipped"
			run.FinishedAt = now.Unix()
		}
	} else if busy {
		return model.ErrBusy
	}
	runID, err := s.repo.ClaimSchedule(t, next, run)
	if err != nil || run.Status == "skipped" {
		return err
	}
	s.active[t.ID] = t.ContainerID
	s.jobs.Add(1)
	go s.execute(t, runID)
	return nil
}

func (s *Service) execute(t model.Task, id int64) {
	defer s.jobs.Done()
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
	defer cancel()
	err := s.executor.Execute(ctx, t)
	run := model.Run{Status: "success", FinishedAt: time.Now().Unix()}
	if err != nil {
		run.Status = "failed"
		run.Message = fmt.Sprintf("%.512s", err.Error())
		if errors.Is(err, context.Canceled) {
			run.Status = "interrupted"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	wasFull := len(s.active) == maxConcurrentTasks
	delete(s.active, t.ID)
	if wasFull {
		s.wakeScheduler()
	}
	if err := s.repo.FinishScheduleRun(id, run); err != nil {
		log.Printf("保存任务 %d 的执行结果: %v", t.ID, err)
	}
}
