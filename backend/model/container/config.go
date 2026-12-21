package container

import "errors"

type ContainerConfigRequest struct {
	ContainerID     string `json:"container_id"`
	Revision        string `json:"revision"`
	ConfirmRecreate bool   `json:"confirm_recreate"`
	RecreationChecks
	Changes ContainerChanges `json:"changes"`
}

const MaxHealthTimeoutSeconds = 120

type RecreationChecks struct {
	StabilitySeconds     int `json:"stability_seconds,omitempty"`
	HealthTimeoutSeconds int `json:"health_timeout_seconds,omitempty"`
}

func (checks RecreationChecks) Validate() error {
	if checks.StabilitySeconds < 0 || checks.StabilitySeconds > 60 {
		return errors.New("stability_seconds 必须在 1–60 秒之间（0 使用默认值 3 秒）")
	}
	if checks.HealthTimeoutSeconds < 0 || checks.HealthTimeoutSeconds > MaxHealthTimeoutSeconds {
		return errors.New("health_timeout_seconds 必须在 1–120 秒之间（0 使用默认值 60 秒）")
	}
	return nil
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

func (changes ContainerChanges) NeedsRecreate() bool {
	// Docker update treats zero as "leave unchanged", not "remove limit".
	removesLimit := (changes.Memory != nil && *changes.Memory == 0) ||
		(changes.CPUs != nil && *changes.CPUs == 0)
	changesIdentity := changes.Image != nil || changes.Hostname != nil
	changesNetworking := changes.Network != nil || changes.Ports != nil
	changesRuntime := changes.Volumes != nil || changes.Env != nil
	changesSecurity := changes.Privileged != nil || changes.User != nil ||
		changes.CapAdd != nil || changes.CapDrop != nil
	changesStartup := changes.TTY != nil || changes.Entrypoint != nil ||
		changes.Cmd != nil || changes.WorkingDir != nil

	return removesLimit || changesIdentity || changesNetworking ||
		changesRuntime || changesSecurity || changesStartup
}

type ConfigResult struct {
	Status      string `json:"status"`
	ContainerID string `json:"container_id"`
	Recreated   bool   `json:"recreated"`
	Warning     string `json:"warning,omitempty"`
}
