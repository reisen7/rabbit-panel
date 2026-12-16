package node

// SystemStats 系统监控数据
type SystemStats struct {
	CPU         float64 `json:"cpu"`
	Memory      float64 `json:"memory"`
	MemoryUsed  uint64  `json:"memory_used"`  // KB
	MemoryTotal uint64  `json:"memory_total"` // KB
	Disk        float64 `json:"disk"`
	DiskUsed    uint64  `json:"disk_used"`  // KB
	DiskTotal   uint64  `json:"disk_total"` // KB
	Time        string  `json:"time"`
}

// MemoryInfo 内存使用信息
type MemoryInfo struct {
	Total     uint64  `json:"total"`
	Used      uint64  `json:"used"`
	Available uint64  `json:"available"`
	Usage     float64 `json:"usage"`
}

// DiskInfo 磁盘使用信息
type DiskInfo struct {
	Total     uint64  `json:"total"`
	Used      uint64  `json:"used"`
	Available uint64  `json:"available"`
	Usage     float64 `json:"usage"`
}
