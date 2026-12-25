package container

// ExportDetails holds additive inspect data intended for recreating a container
// outside Rabbit Panel without freezing Docker-assigned runtime values.
type ExportDetails struct {
	Devices                []ExportDevice     `json:"devices"`
	Networks               []ExportNetwork    `json:"networks"`
	Mounts                 []ExportMount      `json:"mounts"`
	Healthcheck            *ExportHealthcheck `json:"healthcheck"`
	ExposedPorts           []string           `json:"exposedPorts"`
	PublishAllPorts        bool               `json:"publishAllPorts"`
	MemoryBytes            string             `json:"memoryBytes"`
	MemorySwapBytes        string             `json:"memorySwapBytes"`
	MemoryReservationBytes string             `json:"memoryReservationBytes"`
	VolumesFrom            []string           `json:"volumesFrom"`
	Tmpfs                  map[string]string  `json:"tmpfs"`
	Warnings               []string           `json:"warnings,omitempty"`
}

// ExportDevice describes a host device mapping passed through to the container.
type ExportDevice struct {
	HostPath      string `json:"hostPath"`
	ContainerPath string `json:"containerPath"`
	Permissions   string `json:"permissions"`
}

// ExportNetwork stores only explicit network configuration; dynamic runtime
// addresses are intentionally omitted so they do not get frozen on export.
type ExportNetwork struct {
	Name        string   `json:"name"`
	Aliases     []string `json:"aliases"`
	IPv4Address string   `json:"ipv4Address,omitempty"`
	IPv6Address string   `json:"ipv6Address,omitempty"`
}

// ExportMount describes a bind, volume, or other mount attached to a container.
type ExportMount struct {
	Type        string `json:"type"`
	Source      string `json:"source"`
	Target      string `json:"target"`
	ReadOnly    bool   `json:"readOnly"`
	Propagation string `json:"propagation,omitempty"`
	SELinux     string `json:"selinux,omitempty"`
	NoCopy      bool   `json:"noCopy,omitempty"`
}

// ExportHealthcheck distinguishes an absent healthcheck (nil) from a disabled
// one (["NONE"]) and preserves Docker's test forms and duration strings.
type ExportHealthcheck struct {
	Test          []string `json:"test"`
	Interval      string   `json:"interval,omitempty"`
	Timeout       string   `json:"timeout,omitempty"`
	StartPeriod   string   `json:"startPeriod,omitempty"`
	StartInterval string   `json:"startInterval,omitempty"`
	Retries       int      `json:"retries,omitempty"`
}
