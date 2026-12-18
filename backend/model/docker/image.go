package docker

// ImageInfo 镜像列表项
type ImageInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Tag         string   `json:"tag"`
	Size        string   `json:"size"`
	Created     string   `json:"created"`
	InUse       bool     `json:"in_use"`
	UsedBy      []string `json:"used_by"`
	UsedByCount int      `json:"used_by_count"`
}

// ImagePruneRequest 清理镜像请求
type ImagePruneRequest struct {
	IncludeUnused bool `json:"includeUnused"`
}

// ImagePruneResult 清理镜像结果（imagesDeleted 按 Docker 返回的已取消标签/已删除摘要去重）
type ImagePruneResult struct {
	ImagesDeleted  []string `json:"imagesDeleted"`
	SpaceReclaimed uint64   `json:"spaceReclaimed"`
}
