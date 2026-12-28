package docker

// ImageLayer describes one entry in an image's build history.
type ImageLayer struct {
	ID         string `json:"id"`
	Created    int64  `json:"created"`
	CreatedBy  string `json:"createdBy"`
	Size       int64  `json:"size"`
	Comment    string `json:"comment"`
	EmptyLayer bool   `json:"emptyLayer"`
}

// ImageDetail is the full inspection view of an image.
type ImageDetail struct {
	ID            string            `json:"id"`
	RepoTags      []string          `json:"repoTags"`
	RepoDigests   []string          `json:"repoDigests"`
	Created       string            `json:"created"`
	Size          int64             `json:"size"`
	Architecture  string            `json:"architecture"`
	OS            string            `json:"os"`
	Author        string            `json:"author"`
	DockerVersion string            `json:"dockerVersion"`
	Comment       string            `json:"comment"`
	WorkingDir    string            `json:"workingDir"`
	User          string            `json:"user"`
	Entrypoint    []string          `json:"entrypoint"`
	Cmd           []string          `json:"cmd"`
	ExposedPorts  []string          `json:"exposedPorts"`
	Volumes       []string          `json:"volumes"`
	Env           []string          `json:"env"`
	Labels        map[string]string `json:"labels"`
	Layers        []ImageLayer      `json:"layers"`
}
