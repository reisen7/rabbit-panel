package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	model "rabbit-panel/model/schedule"
)

func (r *Store) initSchedules() error {
	_, err := r.db.Exec(`
CREATE TABLE IF NOT EXISTS schedules (
    id INTEGER PRIMARY KEY AUTOINCREMENT, revision INTEGER NOT NULL DEFAULT 1,
    name TEXT NOT NULL, action TEXT NOT NULL, container_id TEXT NOT NULL,
    container_name TEXT NOT NULL, cron TEXT NOT NULL, timezone TEXT NOT NULL,
    enabled INTEGER NOT NULL, next_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS schedules_due ON schedules(enabled, next_at);
CREATE TABLE IF NOT EXISTS schedule_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES schedules(id) ON DELETE CASCADE,
    trigger TEXT NOT NULL, action TEXT NOT NULL, container_name TEXT NOT NULL,
    started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL, message TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS schedule_history ON schedule_runs(task_id, id DESC);
`)
	if err != nil {
		return fmt.Errorf("初始化定时任务: %w", err)
	}
	return nil
}

const scheduleFields = `SELECT s.id, s.revision, s.name, s.action, s.container_id, s.container_name,
    s.cron, s.timezone, s.enabled, s.next_at, IFNULL(h.status,''), IFNULL(h.started_at,0)
    FROM schedules s LEFT JOIN schedule_runs h ON h.id = (
    SELECT id FROM schedule_runs WHERE task_id=s.id ORDER BY id DESC LIMIT 1)`

func scanSchedule(row interface{ Scan(...any) error }) (model.Task, error) {
	var t model.Task
	err := row.Scan(&t.ID, &t.Revision, &t.Name, &t.Action, &t.ContainerID, &t.ContainerName,
		&t.Cron, &t.Timezone, &t.Enabled, &t.NextAt, &t.LastStatus, &t.LastAt)
	if errors.Is(err, sql.ErrNoRows) {
		return t, model.ErrNotFound
	}
	return t, err
}

func (r *Store) Schedule(id int64) (model.Task, error) {
	return scanSchedule(r.db.QueryRow(scheduleFields+" WHERE s.id=?", id))
}

func (r *Store) Schedules() ([]model.Task, error) {
	return r.querySchedules(scheduleFields + " ORDER BY s.id DESC")
}

// NextScheduleAt uses schedules_due; zero means no enabled task.
func (r *Store) NextScheduleAt() (int64, error) {
	var next int64
	err := r.db.QueryRow("SELECT COALESCE(MIN(next_at), 0) FROM schedules WHERE enabled=1").Scan(&next)
	return next, err
}

func (r *Store) DueSchedules(now int64) ([]model.Task, error) {
	return r.querySchedules(scheduleFields+" WHERE s.enabled=1 AND s.next_at<=? ORDER BY s.next_at,s.id", now)
}

func (r *Store) querySchedules(query string, args ...any) ([]model.Task, error) {
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []model.Task{}
	for rows.Next() {
		t, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func (r *Store) ReplaceScheduleContainerID(ctx context.Context, oldID, shortID, newID string) (int, error) {
	result, err := r.db.ExecContext(ctx, "UPDATE schedules SET container_id=? WHERE container_id IN (?,?)", newID, oldID, shortID)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int(n), err
}

func (r *Store) SaveSchedule(t model.Task) (int64, error) {
	values := []any{t.Name, t.Action, t.ContainerID, t.ContainerName, t.Cron, t.Timezone, t.Enabled, t.NextAt}
	if t.ID == 0 {
		result, err := r.db.Exec(`INSERT INTO schedules(name,action,container_id,container_name,cron,timezone,enabled,next_at)
            VALUES(?,?,?,?,?,?,?,?)`, values...)
		if err != nil {
			return 0, err
		}
		return result.LastInsertId()
	}
	err := checkScheduleWrite(r.db.Exec(`UPDATE schedules SET name=?,action=?,container_id=?,container_name=?,
        cron=?,timezone=?,enabled=?,next_at=?,revision=revision+1 WHERE id=? AND revision=?`, append(values, t.ID, t.Revision)...))
	return t.ID, err
}

func checkScheduleWrite(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return model.ErrConflict
	}
	return err
}

func (r *Store) DeleteSchedule(id, revision int64) error {
	return checkScheduleWrite(r.db.Exec("DELETE FROM schedules WHERE id=? AND revision=?", id, revision))
}

// Reserve the occurrence before touching Docker. A crash may interrupt an action,
// but must never replay a restart for the same scheduled minute.
func (r *Store) ClaimSchedule(t model.Task, next int64, run model.Run) (int64, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err = checkScheduleWrite(tx.Exec(`UPDATE schedules SET next_at=? WHERE id=? AND revision=? AND next_at=? AND container_id=?`,
		next, t.ID, t.Revision, t.NextAt, t.ContainerID)); err != nil {
		return 0, err
	}
	result, err := tx.Exec(`INSERT INTO schedule_runs(task_id,trigger,action,container_name,started_at,finished_at,status,message)
        VALUES(?,?,?,?,?,?,?,?)`, t.ID, run.Trigger, t.Action, t.ContainerName, run.StartedAt, run.FinishedAt, run.Status, run.Message)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`DELETE FROM schedule_runs WHERE task_id=? AND id NOT IN
        (SELECT id FROM schedule_runs WHERE task_id=? ORDER BY id DESC LIMIT 50)`, t.ID, t.ID)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (r *Store) FinishScheduleRun(id int64, run model.Run) error {
	return checkScheduleWrite(r.db.Exec(`UPDATE schedule_runs SET status=?,message=?,finished_at=? WHERE id=?`,
		run.Status, run.Message, run.FinishedAt, id))
}

func (r *Store) InterruptScheduleRuns(now int64) error {
	_, err := r.db.Exec("UPDATE schedule_runs SET status='interrupted',finished_at=? WHERE status='running'", now)
	return err
}

func (r *Store) ScheduleHistory(id int64) ([]model.Run, error) {
	rows, err := r.db.Query(`SELECT id,trigger,action,container_name,started_at,finished_at,status,message
        FROM schedule_runs WHERE task_id=? ORDER BY id DESC LIMIT 50`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []model.Run{}
	for rows.Next() {
		var h model.Run
		if err = rows.Scan(&h.ID, &h.Trigger, &h.Action, &h.ContainerName, &h.StartedAt, &h.FinishedAt, &h.Status, &h.Message); err != nil {
			return nil, err
		}
		runs = append(runs, h)
	}
	return runs, rows.Err()
}
