package container

// TopContainerStat captures a single running container's CPU and memory footprint.
type TopContainerStat struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Image          string  `json:"image"`
	CPUPercent     float64 `json:"cpu_percent"`
	MemoryUsage    int64   `json:"memory_usage"`
	MemoryLimit    int64   `json:"memory_limit"`
	MemoryPercent  float64 `json:"memory_percent"`
	HasMemoryLimit bool    `json:"has_memory_limit"`
}

// TopContainersResponse is returned by GET /api/containers/top.
type TopContainersResponse struct {
	Items        []TopContainerStat `json:"items"`
	TotalRunning int                `json:"total_running"`
	SampledAt    string             `json:"sampled_at"`
}

// HealthAuditFinding describes a single rule-based security or resource finding.
type HealthAuditFinding struct {
	ID           string `json:"id"`
	Rule         string `json:"rule"`
	Severity     string `json:"severity"` // high | medium | low
	ResourceType string `json:"resource_type"` // container | image | volume
	TargetID     string `json:"target_id"`
	TargetName   string `json:"target_name"`
	Detail       string `json:"detail"`
	Meta         string `json:"meta,omitempty"`
}

// HealthAuditSummary aggregates finding counts by severity.
type HealthAuditSummary struct {
	High   int `json:"high"`
	Medium int `json:"medium"`
	Low    int `json:"low"`
	Total  int `json:"total"`
}

// HealthAuditResponse is returned by GET /api/containers/audit.
type HealthAuditResponse struct {
	Score             int                  `json:"score"`
	Summary           HealthAuditSummary   `json:"summary"`
	Findings          []HealthAuditFinding `json:"findings"`
	ScannedContainers int                  `json:"scanned_containers"`
	ScannedAt         string               `json:"scanned_at"`
}
