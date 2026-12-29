package container

// ContainerUpdateItem describes the update state of one container's image tag.
type ContainerUpdateItem struct {
	ContainerID   string `json:"containerId"`
	ContainerName string `json:"containerName"`
	Image         string `json:"image"`
	Status        string `json:"status"`
	Reason        string `json:"reason"`
	LocalDigest   string `json:"localDigest"`
	RemoteDigest  string `json:"remoteDigest"`
	IsSelf        bool   `json:"isSelf"`
	Error         string `json:"error"`
	CheckedAt     string `json:"checkedAt"`
}

type ContainerUpdatesSummary struct {
	UpdateAvailable int `json:"updateAvailable"`
	UpToDate        int `json:"upToDate"`
	Skipped         int `json:"skipped"`
	Failed          int `json:"failed"`
}

type ContainerUpdatesResponse struct {
	Items     []ContainerUpdateItem   `json:"items"`
	CheckedAt string                  `json:"checkedAt"`
	Summary   ContainerUpdatesSummary `json:"summary"`
}
