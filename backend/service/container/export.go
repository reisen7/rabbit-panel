package container

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"

	model "rabbit-panel/model/container"
)

// BuildExportDetails converts Docker inspect data into an export-friendly view
// without mutating the input or relying on Docker-assigned runtime addresses.
func BuildExportDetails(inspect types.ContainerJSON) *model.ExportDetails {
	details := &model.ExportDetails{
		Devices:                []model.ExportDevice{},
		Networks:               []model.ExportNetwork{},
		Mounts:                 []model.ExportMount{},
		ExposedPorts:           []string{},
		VolumesFrom:            []string{},
		Tmpfs:                  map[string]string{},
		MemoryBytes:            "0",
		MemorySwapBytes:        "0",
		MemoryReservationBytes: "0",
	}

	var hostConfig *container.HostConfig
	var containerID string
	if inspect.ContainerJSONBase != nil {
		hostConfig = inspect.HostConfig
		containerID = inspect.ID
	}
	if hostConfig != nil {
		details.PublishAllPorts = hostConfig.PublishAllPorts
		details.MemoryBytes = strconv.FormatInt(hostConfig.Memory, 10)
		details.MemorySwapBytes = strconv.FormatInt(hostConfig.MemorySwap, 10)
		details.MemoryReservationBytes = strconv.FormatInt(hostConfig.MemoryReservation, 10)
		if len(hostConfig.Devices) > 0 {
			details.Devices = make([]model.ExportDevice, 0, len(hostConfig.Devices))
			for _, device := range hostConfig.Devices {
				details.Devices = append(details.Devices, model.ExportDevice{
					HostPath:      device.PathOnHost,
					ContainerPath: device.PathInContainer,
					Permissions:   device.CgroupPermissions,
				})
			}
		}
		if len(hostConfig.VolumesFrom) > 0 {
			details.VolumesFrom = slices.Clone(hostConfig.VolumesFrom)
		}
		if len(hostConfig.Tmpfs) > 0 {
			details.Tmpfs = make(map[string]string, len(hostConfig.Tmpfs))
			for target, options := range hostConfig.Tmpfs {
				details.Tmpfs[target] = options
			}
		}
	}

	if inspect.Config != nil {
		details.Healthcheck = buildExportHealthcheck(inspect.Config.Healthcheck)
		if len(inspect.Config.ExposedPorts) > 0 {
			ports := make([]string, 0, len(inspect.Config.ExposedPorts))
			for port := range inspect.Config.ExposedPorts {
				ports = append(ports, string(port))
			}
			sort.Strings(ports)
			details.ExposedPorts = ports
		}
	}

	details.Networks = buildExportNetworks(inspect.NetworkSettings, containerID)
	details.Mounts, details.Warnings = buildExportMounts(inspect, hostConfig)
	return details
}

func buildExportNetworks(settings *types.NetworkSettings, containerID string) []model.ExportNetwork {
	if settings == nil || len(settings.Networks) == 0 {
		return []model.ExportNetwork{}
	}
	names := make([]string, 0, len(settings.Networks))
	for name := range settings.Networks {
		names = append(names, name)
	}
	sort.Strings(names)

	networks := make([]model.ExportNetwork, 0, len(names))
	for _, name := range names {
		endpoint := settings.Networks[name]
		exported := model.ExportNetwork{Name: name, Aliases: []string{}}
		if endpoint == nil {
			networks = append(networks, exported)
			continue
		}
		// Endpoint.IPAddress is assigned at runtime; only explicit IPAM requests
		// belong in an export recipe.
		if endpoint.IPAMConfig != nil {
			exported.IPv4Address = endpoint.IPAMConfig.IPv4Address
			exported.IPv6Address = endpoint.IPAMConfig.IPv6Address
		}
		for _, alias := range endpoint.Aliases {
			if isAutoContainerIDAlias(alias, containerID) {
				continue
			}
			exported.Aliases = append(exported.Aliases, alias)
		}
		sort.Strings(exported.Aliases)
		exported.Aliases = slices.Compact(exported.Aliases)
		networks = append(networks, exported)
	}
	return networks
}

func isAutoContainerIDAlias(alias, containerID string) bool {
	if alias == "" || containerID == "" {
		return false
	}
	if alias == containerID {
		return true
	}
	return len(containerID) >= 12 && alias == containerID[:12]
}

func buildExportHealthcheck(health *container.HealthConfig) *model.ExportHealthcheck {
	if health == nil {
		return nil
	}
	exported := &model.ExportHealthcheck{
		Test:    []string{},
		Retries: health.Retries,
	}
	if len(health.Test) > 0 {
		exported.Test = slices.Clone(health.Test)
	}
	if health.Interval > 0 {
		exported.Interval = health.Interval.String()
	}
	if health.Timeout > 0 {
		exported.Timeout = health.Timeout.String()
	}
	if health.StartPeriod > 0 {
		exported.StartPeriod = health.StartPeriod.String()
	}
	if health.StartInterval > 0 {
		exported.StartInterval = health.StartInterval.String()
	}
	return exported
}

func buildExportMounts(inspect types.ContainerJSON, hostConfig *container.HostConfig) ([]model.ExportMount, []string) {
	mounts := []model.ExportMount{}
	byTarget := map[string]int{}
	warnings := []string{}

	upsert := func(candidate model.ExportMount) {
		if candidate.Target == "" {
			return
		}
		key := path.Clean(candidate.Target)
		if index, exists := byTarget[key]; exists {
			existing := &mounts[index]
			if existing.Type == "" {
				existing.Type = candidate.Type
			}
			if existing.Source == "" {
				existing.Source = candidate.Source
			}
			existing.ReadOnly = existing.ReadOnly || candidate.ReadOnly
			if existing.Propagation == "" {
				existing.Propagation = candidate.Propagation
			}
			if existing.SELinux == "" {
				existing.SELinux = candidate.SELinux
			}
			existing.NoCopy = existing.NoCopy || candidate.NoCopy
			return
		}
		byTarget[key] = len(mounts)
		mounts = append(mounts, candidate)
	}

	if hostConfig != nil {
		for _, declared := range hostConfig.Mounts {
			mountType := string(declared.Type)
			if mountType == "" {
				if isHostPath(declared.Source) {
					mountType = string(mount.TypeBind)
				} else {
					mountType = string(mount.TypeVolume)
				}
			}
			candidate := model.ExportMount{
				Type:     mountType,
				Source:   declared.Source,
				Target:   declared.Target,
				ReadOnly: declared.ReadOnly,
			}
			if declared.BindOptions != nil {
				candidate.Propagation = string(declared.BindOptions.Propagation)
			}
			if declared.VolumeOptions != nil {
				candidate.NoCopy = declared.VolumeOptions.NoCopy
			}
			upsert(candidate)
		}
		for _, bind := range hostConfig.Binds {
			source, target, options, ok := parseBindSpec(bind)
			if !ok {
				warnings = append(warnings, fmt.Sprintf("无法解析挂载: %s", bind))
				continue
			}
			candidate := model.ExportMount{
				Type:   mountTypeFromSource(source),
				Source: source,
				Target: target,
			}
			applyMountOptions(&candidate, options)
			upsert(candidate)
		}
	}

	for _, runtimeMount := range inspect.Mounts {
		mountType := string(runtimeMount.Type)
		if mountType == "" {
			switch {
			case runtimeMount.Name != "":
				mountType = string(mount.TypeVolume)
			case isHostPath(runtimeMount.Source):
				mountType = string(mount.TypeBind)
			}
		}
		source := runtimeMount.Source
		if mountType == string(mount.TypeVolume) {
			// Named volumes report Docker's internal _data path as Source; export
			// the volume name so it is never mistaken for a bind mount.
			source = runtimeMount.Name
		}
		candidate := model.ExportMount{
			Type:        mountType,
			Source:      source,
			Target:      runtimeMount.Destination,
			ReadOnly:    !runtimeMount.RW,
			Propagation: string(runtimeMount.Propagation),
		}
		applyMountOptions(&candidate, runtimeMount.Mode)
		upsert(candidate)
	}

	sort.Slice(mounts, func(i, j int) bool { return mounts[i].Target < mounts[j].Target })
	return mounts, warnings
}

func parseBindSpec(bind string) (source, target, options string, ok bool) {
	parts := strings.SplitN(bind, ":", 3)
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", "", false
	}
	source, target = parts[0], parts[1]
	if len(parts) == 3 {
		options = parts[2]
	}
	return source, target, options, true
}

func mountTypeFromSource(source string) string {
	if isHostPath(source) {
		return string(mount.TypeBind)
	}
	return string(mount.TypeVolume)
}

func isHostPath(source string) bool {
	if path.IsAbs(source) {
		return true
	}
	return len(source) >= 3 && source[1] == ':' && (source[2] == '/' || source[2] == '\\')
}

func applyMountOptions(candidate *model.ExportMount, options string) {
	if options == "" {
		return
	}
	for _, token := range strings.Split(options, ",") {
		token = strings.TrimSpace(token)
		switch token {
		case "":
		case "ro":
			candidate.ReadOnly = true
		case "rw":
		case "z", "Z":
			candidate.SELinux = token
		case "nocopy":
			candidate.NoCopy = true
		case string(mount.PropagationPrivate), string(mount.PropagationRPrivate),
			string(mount.PropagationShared), string(mount.PropagationRShared),
			string(mount.PropagationSlave), string(mount.PropagationRSlave),
			"unbindable", "runbindable":
			candidate.Propagation = token
		}
	}
}
