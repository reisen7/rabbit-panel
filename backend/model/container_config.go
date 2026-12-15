package model

type ContainerConfigRequest struct {
	ContainerID     string           `json:"container_id"`
	Revision        string           `json:"revision"`
	ConfirmRecreate bool             `json:"confirm_recreate"`
	Changes         ContainerChanges `json:"changes"`
}

// nil means preserve. Empty arrays, false and zero are explicit edits.
type ContainerChanges struct {
	Name       *string         `json:"name"`
	Memory     *int64          `json:"memory"` // MiB
	CPUs       *float64        `json:"cpus"`
	Restart    *string         `json:"restart"`
	Image      *string         `json:"image"`
	Hostname   *string         `json:"hostname"`
	Network    *string         `json:"network"`
	Ports      []PortMapping   `json:"ports"`
	Volumes    []VolumeMapping `json:"volumes"`
	Env        []EnvVar        `json:"env"`
	Privileged *bool           `json:"privileged"`
	TTY        *bool           `json:"tty"`
	User       *string         `json:"user"`
	CapAdd     []string        `json:"capAdd"`
	CapDrop    []string        `json:"capDrop"`
	Entrypoint []string        `json:"entrypoint"`
	Cmd        []string        `json:"cmd"`
	WorkingDir *string         `json:"workingDir"`
}

func (p ContainerChanges) NeedsRecreate() bool {
	// Docker update treats zero resource limits as "unchanged".
	return p.Memory != nil && *p.Memory == 0 || p.CPUs != nil && *p.CPUs == 0 ||
		p.Image != nil || p.Hostname != nil || p.Network != nil || p.Ports != nil ||
		p.Volumes != nil || p.Env != nil || p.Privileged != nil || p.TTY != nil ||
		p.User != nil || p.CapAdd != nil || p.CapDrop != nil || p.Entrypoint != nil ||
		p.Cmd != nil || p.WorkingDir != nil
}

type ConfigResult struct {
	Status      string `json:"status"`
	ContainerID string `json:"container_id"`
	Recreated   bool   `json:"recreated"`
	Warning     string `json:"warning,omitempty"`
}
