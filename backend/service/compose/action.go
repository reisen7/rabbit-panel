package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	filerepo "rabbit-panel/repository/file"
)

var ErrActionRunning = errors.New("该项目正在执行 Compose 操作，请等待当前任务完成")
var ErrInvalidAction = errors.New("不支持的 Compose 操作")

var errServiceClosing = errors.New("Compose 服务正在关闭")

const maxActionOutputBytes = 64 * 1024

// ActionState is the bounded snapshot of the latest mutating Compose task for a project.
type ActionState struct {
	TaskID     string    `json:"task_id"`
	Project    string    `json:"project"`
	Action     string    `json:"action"`
	Status     string    `json:"status"` // "idle" | "running" | "success" | "failed"
	Output     string    `json:"output"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

// CommandRunner executes one Compose command. Tests can replace it to avoid invoking Docker.
type CommandRunner func(ctx context.Context, dir string, args []string, output io.Writer) error

// Option customizes a Compose service instance.
type Option func(*Service)

// WithCommandRunner overrides how Compose commands are executed.
func WithCommandRunner(runner CommandRunner) Option {
	return func(s *Service) {
		if runner != nil {
			s.runCommand = runner
		}
	}
}

type actionTimeouts struct {
	up      time.Duration
	down    time.Duration
	restart time.Duration
	pull    time.Duration
}

func defaultActionTimeouts() actionTimeouts {
	return actionTimeouts{
		up:      10 * time.Minute,
		down:    5 * time.Minute,
		restart: 5 * time.Minute,
		pull:    10 * time.Minute,
	}
}

func (t actionTimeouts) forAction(action string) time.Duration {
	switch action {
	case "up":
		return t.up
	case "down":
		return t.down
	case "restart":
		return t.restart
	case "pull":
		return t.pull
	default:
		return 0
	}
}

type actionLogLine struct {
	seq  uint64
	text string
}

// actionTask owns command output and completion state. Only the HTTP handler goroutine
// renders SSE, so a disconnected client never races with the background command.
type actionTask struct {
	mu        sync.Mutex
	state     ActionState
	lines     []actionLogLine
	lineBytes int
	nextSeq   uint64
	pending   []byte
	finished  bool
	notify    chan struct{}
	done      chan struct{}
}

func newActionTask(project, action string) *actionTask {
	return &actionTask{
		state: ActionState{
			TaskID:    uuid.NewString(),
			Project:   project,
			Action:    action,
			Status:    "running",
			StartedAt: time.Now(),
		},
		nextSeq: 1,
		notify:  make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
}

func (t *actionTask) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished || len(p) == 0 {
		return len(p), nil
	}
	t.pending = append(t.pending, p...)
	for {
		idx := bytes.IndexByte(t.pending, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSpace(string(t.pending[:idx]))
		t.pending = t.pending[idx+1:]
		if line != "" {
			t.appendLineLocked(line)
		}
	}
	if len(t.pending) == 0 {
		t.pending = nil
	} else if len(t.pending) > maxActionOutputBytes {
		t.pending = append([]byte(nil), t.pending[len(t.pending)-maxActionOutputBytes:]...)
	}
	return len(p), nil
}

func trimTailUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && (s[start]&0xc0) == 0x80 {
		start++
	}
	return s[start:]
}

func (t *actionTask) appendLineLocked(text string) {
	if len(text) > maxActionOutputBytes {
		text = trimTailUTF8(text, maxActionOutputBytes)
	}
	t.nextSeq++
	t.lines = append(t.lines, actionLogLine{seq: t.nextSeq, text: text})
	t.lineBytes += len(text) + 1
	trimmed := false
	for t.lineBytes > maxActionOutputBytes && len(t.lines) > 1 {
		t.lineBytes -= len(t.lines[0].text) + 1
		t.lines[0] = actionLogLine{}
		t.lines = t.lines[1:]
		trimmed = true
	}
	if trimmed && cap(t.lines) > 64 && len(t.lines)*2 < cap(t.lines) {
		t.lines = append([]actionLogLine(nil), t.lines...)
	}
	t.signalLocked()
}

func (t *actionTask) signalLocked() {
	select {
	case t.notify <- struct{}{}:
	default:
	}
}

func (t *actionTask) finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	if len(t.pending) > 0 {
		if line := strings.TrimSpace(string(t.pending)); line != "" {
			t.appendLineLocked(line)
		}
		t.pending = nil
	}
	t.finished = true
	t.state.FinishedAt = time.Now()
	if err != nil {
		t.state.Status = "failed"
		t.state.Error = err.Error()
	} else {
		t.state.Status = "success"
	}
	close(t.done)
	t.signalLocked()
}

func (t *actionTask) isRunning() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state.Status == "running"
}

func (t *actionTask) taskID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state.TaskID
}

func (t *actionTask) snapshot() ActionState {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	state.Output = t.renderOutputLocked()
	return state
}

func (t *actionTask) renderOutputLocked() string {
	var b strings.Builder
	for _, line := range t.lines {
		b.WriteString(line.text)
		b.WriteByte('\n')
	}
	output := b.String()
	if len(output) > maxActionOutputBytes {
		output = trimTailUTF8(output, maxActionOutputBytes)
	}
	return output
}

func (t *actionTask) linesAfter(nextSeq uint64) ([]actionLogLine, bool, string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var lines []actionLogLine
	for _, line := range t.lines {
		if line.seq >= nextSeq {
			lines = append(lines, line)
		}
	}
	return lines, t.finished, t.state.Status, t.state.Error
}

// ActionSubscription streams one running task's retained output to a single handler.
type ActionSubscription struct {
	task *actionTask
}

func (s *ActionSubscription) TaskID() string {
	if s == nil || s.task == nil {
		return ""
	}
	return s.task.taskID()
}

// Stream forwards live output until the task ends or the caller disconnects.
// A disconnect only detaches this consumer; the command keeps running in the background.
func (s *ActionSubscription) Stream(reqCtx context.Context, onLine func(string)) (finalStatus string, finalErr string, clientDisconnected bool) {
	if s == nil || s.task == nil {
		return "", "", false
	}
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	task := s.task
	nextSeq := uint64(1)
	for {
		if reqCtx.Err() != nil {
			return "", "", true
		}
		lines, finished, status, errText := task.linesAfter(nextSeq)
		for _, line := range lines {
			if onLine != nil {
				onLine(line.text)
			}
			nextSeq = line.seq + 1
			if reqCtx.Err() != nil {
				return "", "", true
			}
		}
		if finished {
			return status, errText, false
		}
		select {
		case <-reqCtx.Done():
			return "", "", true
		case <-task.done:
		case <-task.notify:
		}
	}
}

func isMutatingAction(action string) bool {
	switch action {
	case "up", "down", "restart", "pull":
		return true
	default:
		return false
	}
}

func composeCommandArgs(action, composeFile string) ([]string, error) {
	switch action {
	case "up":
		return []string{"compose", "-f", composeFile, "up", "-d"}, nil
	case "down":
		return []string{"compose", "-f", composeFile, "down"}, nil
	case "restart":
		return []string{"compose", "-f", composeFile, "restart"}, nil
	case "pull":
		return []string{"compose", "-f", composeFile, "pull"}, nil
	case "logs":
		return []string{"compose", "-f", composeFile, "logs", "--tail=50"}, nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrInvalidAction, action)
	}
}

func runDockerComposeCommand(ctx context.Context, dir string, args []string, output io.Writer) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	cmd.Stdout = output
	cmd.Stderr = output
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("%w: %v", ctx.Err(), err)
	}
	return err
}

func (s *Service) commandRunner() CommandRunner {
	if s.runCommand != nil {
		return s.runCommand
	}
	return runDockerComposeCommand
}

// StartMutatingAction starts a project-scoped action detached from the request context.
func (s *Service) StartMutatingAction(name, action string) (*ActionSubscription, error) {
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		return nil, err
	}
	if !isMutatingAction(action) {
		return nil, fmt.Errorf("%w: %s", ErrInvalidAction, action)
	}

	s.filesMu.RLock()
	dir := s.fileRepo.GetComposeProjectDir(name)
	filePath, err := filerepo.ResolveComposeFile(dir)
	if err == nil {
		info, statErr := os.Stat(filePath)
		switch {
		case statErr != nil:
			err = statErr
		case !info.Mode().IsRegular():
			err = fmt.Errorf("Compose 文件不是普通文件: %s", filePath)
		}
	}
	if err != nil {
		s.filesMu.RUnlock()
		return nil, err
	}
	args, err := composeCommandArgs(action, filepath.Base(filePath))
	if err != nil {
		s.filesMu.RUnlock()
		return nil, err
	}

	s.actionMu.Lock()
	if s.closing {
		s.actionMu.Unlock()
		s.filesMu.RUnlock()
		return nil, errServiceClosing
	}
	if existing := s.actions[name]; existing != nil && existing.isRunning() {
		s.actionMu.Unlock()
		s.filesMu.RUnlock()
		return nil, ErrActionRunning
	}
	task := newActionTask(name, action)
	s.actions[name] = task
	timeout := s.timeouts.forAction(action)
	s.actionWG.Add(1)
	s.actionMu.Unlock()
	s.filesMu.RUnlock()

	go s.runActionTask(task, dir, args, timeout)
	return &ActionSubscription{task: task}, nil
}

func (s *Service) runActionTask(task *actionTask, dir string, args []string, timeout time.Duration) {
	defer s.actionWG.Done()
	finished := false
	defer func() {
		if !finished {
			task.finish(errors.New("Compose 操作异常中止"))
		}
	}()
	ctx, cancel := context.WithTimeout(s.baseCtx, timeout)
	defer cancel()
	err := s.commandRunner()(ctx, dir, args, task)
	task.finish(err)
	finished = true
}

// GetActionStatus returns the latest task snapshot for a project, or an idle state.
func (s *Service) GetActionStatus(name string) (ActionState, error) {
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		return ActionState{}, err
	}
	s.actionMu.Lock()
	task := s.actions[name]
	s.actionMu.Unlock()
	if task == nil {
		return ActionState{Project: name, Status: "idle"}, nil
	}
	return task.snapshot(), nil
}

// Close waits for running actions until ctx expires, then cancels them and waits again.
func (s *Service) Close(ctx context.Context) {
	if s == nil || s.baseCancel == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.actionMu.Lock()
	s.closing = true
	s.actionMu.Unlock()
	done := make(chan struct{})
	go func() {
		s.actionWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	s.baseCancel()
	s.actionWG.Wait()
}

// ExecuteAction preserves the synchronous API. Mutating actions reuse the detached task
// executor, while logs keeps its request-cancelled streaming behavior.
func (s *Service) ExecuteAction(ctx context.Context, name, action string, writer io.Writer) error {
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		return err
	}
	if action != "logs" {
		sub, err := s.StartMutatingAction(name, action)
		if err != nil {
			return err
		}
		status, errText, disconnected := sub.Stream(ctx, func(line string) {
			if writer != nil {
				_, _ = fmt.Fprintln(writer, line)
			}
		})
		if disconnected {
			if err := ctx.Err(); err != nil {
				return err
			}
			return context.Canceled
		}
		if status == "failed" {
			if errText == "" {
				return errors.New("Compose 操作失败")
			}
			return errors.New(errText)
		}
		return nil
	}

	dir := s.fileRepo.GetComposeProjectDir(name)
	filePath, err := filerepo.ResolveComposeFile(dir)
	if err != nil {
		return err
	}
	args, err := composeCommandArgs("logs", filepath.Base(filePath))
	if err != nil {
		return err
	}
	return s.commandRunner()(ctx, dir, args, writer)
}
