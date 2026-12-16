package schedule

import "errors"

var (
	ErrNotFound = errors.New("定时任务不存在")
	ErrConflict = errors.New("任务已变更，请刷新后重试")
	ErrBusy     = errors.New("该容器已有任务执行中")
	ErrInvalid  = errors.New("定时任务参数错误")
)

type Timing struct {
	Cron     string `json:"cron"`
	Timezone string `json:"timezone"`
}

type Spec struct {
	Timing
	Name        string `json:"name"`
	Action      string `json:"action"`
	ContainerID string `json:"containerId"`
	Enabled     bool   `json:"enabled"`
}

type Task struct {
	Spec
	ID            int64  `json:"id"`
	Revision      int64  `json:"revision"`
	ContainerName string `json:"containerName"`
	// Unix seconds; zero means paused.
	NextAt     int64  `json:"nextAt"`
	LastStatus string `json:"lastStatus"`
	LastAt     int64  `json:"lastAt"`
}

type Run struct {
	ID            int64  `json:"id"`
	Trigger       string `json:"trigger"`
	Action        string `json:"action"`
	ContainerName string `json:"containerName"`
	StartedAt     int64  `json:"startedAt"`
	FinishedAt    int64  `json:"finishedAt"`
	Status        string `json:"status"`
	Message       string `json:"message"`
}
