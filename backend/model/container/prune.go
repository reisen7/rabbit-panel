package container

// PruneRequest 清理已停止容器请求
type PruneRequest struct{}

// PruneResult 清理已停止容器结果
type PruneResult struct {
	ContainersDeleted []string `json:"containersDeleted"`
	SpaceReclaimed    uint64   `json:"spaceReclaimed"`
}
