package container

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"

	model "rabbit-panel/model/container"
)

func networkConfig(i types.ContainerJSON, h *container.HostConfig) *network.NetworkingConfig {
	n := &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{}}
	if h.NetworkMode != i.HostConfig.NetworkMode || i.NetworkSettings == nil {
		return n
	}
	for k, e := range i.NetworkSettings.Networks {
		if e == nil || k == "none" || k == "host" {
			continue
		}
		n.EndpointsConfig[k] = &network.EndpointSettings{IPAMConfig: e.IPAMConfig, Links: e.Links, Aliases: e.Aliases, DriverOpts: e.DriverOpts}
	}
	return n
}

func validPort(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && n > 0
}

func parseContainerPort(target string) (nat.Port, error) {
	num, protocol, ok := strings.Cut(target, "/")
	if !ok {
		protocol = "tcp"
	}
	if !validPort(num) || (protocol != "tcp" && protocol != "udp" && protocol != "sctp") {
		return "", errors.New("端口或协议无效")
	}
	return nat.NewPort(protocol, num)
}

func applyPorts(c *container.Config, h *container.HostConfig, ports []model.PortMapping) error {
	c.ExposedPorts = maps.Clone(c.ExposedPorts)
	if c.ExposedPorts == nil {
		c.ExposedPorts = nat.PortSet{}
	}
	for port := range h.PortBindings {
		delete(c.ExposedPorts, port)
	}
	h.PortBindings = nat.PortMap{}
	for _, p := range ports {
		port, err := parseContainerPort(p.Container)
		if err != nil || p.Host != "" && !validPort(p.Host) || p.HostIP != "" && net.ParseIP(p.HostIP) == nil {
			return errors.New("端口、协议或主机 IP 无效")
		}
		binding := nat.PortBinding{HostIP: p.HostIP, HostPort: p.Host}
		if slices.Contains(h.PortBindings[port], binding) {
			return errors.New("端口映射重复")
		}
		h.PortBindings[port] = append(h.PortBindings[port], binding)
		c.ExposedPorts[port] = struct{}{}
	}
	return nil
}

// The old form omitted binding addresses and volume options.
func preserveLegacyBindings(i types.ContainerJSON, p *model.ContainerChanges) {
	for j, port := range p.Ports {
		for old, bindings := range i.HostConfig.PortBindings {
			if port.Container != string(old) && port.Container != old.Port() {
				continue
			}
			for _, b := range bindings {
				if b.HostPort == port.Host {
					p.Ports[j].Container = string(old)
					if port.HostIP == "" {
						p.Ports[j].HostIP = b.HostIP
					}
				}
			}
		}
	}
	if p.Volumes == nil {
		return
	}
	rows, err := ConfigVolumes(i)
	if err != nil {
		return
	}
	for _, old := range rows {
		found := false
		for j, v := range p.Volumes {
			if old.Container != v.Container {
				continue
			}
			p.Volumes[j].Original = old.Original
			if v.Mode == "" {
				p.Volumes[j].Mode = old.Mode
			}
			found = true
		}
		// The legacy form could only see Binds.
		if !found && !slices.ContainsFunc(i.HostConfig.Binds, func(b string) bool { return strings.SplitN(b, ":", 3)[1] == old.Container }) {
			p.Volumes = append(p.Volumes, old)
		}
	}
}

// Include --mount as well as -v, and keep the actual Docker volume name for
// image-declared/anonymous volumes instead of allocating empty replacements.
func ConfigVolumes(i types.ContainerJSON) ([]model.VolumeMapping, error) {
	rows := []model.VolumeMapping{}
	known := map[string]bool{}
	add := func(src, dst string, ro bool) {
		mode := "rw"
		if ro {
			mode = "ro"
		}
		rows = append(rows, model.VolumeMapping{Host: src, Container: dst, Mode: mode, Original: dst})
		known[dst] = true
	}
	names := map[string]string{}
	for _, m := range i.Mounts {
		if m.Type == mount.TypeVolume {
			names[m.Destination] = m.Name
		}
	}
	for _, b := range i.HostConfig.Binds {
		parts := strings.SplitN(b, ":", 3)
		if len(parts) < 2 {
			return nil, fmt.Errorf("无法解析挂载 %s", b)
		}
		add(parts[0], parts[1], len(parts) == 3 && slices.Contains(strings.Split(parts[2], ","), "ro"))
	}
	for _, m := range i.HostConfig.Mounts {
		known[m.Target] = true
		if m.Type != mount.TypeVolume && m.Type != mount.TypeBind {
			continue
		}
		src := m.Source
		if src == "" {
			src = names[m.Target]
		}
		add(src, m.Target, m.ReadOnly)
	}
	if len(i.HostConfig.VolumesFrom) == 0 {
		for _, m := range i.Mounts {
			if m.Type == mount.TypeVolume && !known[m.Destination] {
				add(m.Name, m.Destination, !m.RW)
			}
		}
	}
	return rows, nil
}

func applyVolumes(original types.ContainerJSON, config *container.Config, host *container.HostConfig, rows []model.VolumeMapping) error {
	current, err := ConfigVolumes(original)
	if err != nil {
		return err
	}
	if rows == nil {
		return retainAnonymousVolumes(host, current)
	}
	binds := map[string][]string{}
	for _, b := range host.Binds {
		parts := strings.SplitN(b, ":", 3)
		binds[parts[1]] = parts
	}
	host.Binds = nil
	mounts := map[string]mount.Mount{}
	usedTargets := map[string]bool{}
	host.Mounts = nil
	for _, existing := range original.HostConfig.Mounts {
		if existing.Type == mount.TypeVolume || existing.Type == mount.TypeBind {
			mounts[existing.Target] = existing
			continue
		}
		host.Mounts = append(host.Mounts, existing)
		usedTargets[existing.Target] = true
	}
	config.Volumes = maps.Clone(config.Volumes)
	for _, volume := range current {
		delete(config.Volumes, volume.Container)
	}
	for _, volume := range rows {
		destination := path.Clean(volume.Container)
		validSource := path.IsAbs(volume.Host) || dockerNamePattern.MatchString(volume.Host)
		validTarget := path.IsAbs(destination) && destination != "/" && !usedTargets[destination]
		validMode := volume.Mode == "" || volume.Mode == "ro" || volume.Mode == "rw"
		if !validSource || !validTarget || !validMode || strings.ContainsAny(volume.Host+destination, ":\x00") {
			return fmt.Errorf("挂载路径、卷名或模式无效，或目标重复: %s", volume.Container)
		}
		usedTargets[destination] = true
		if existing, ok := mounts[volume.Original]; ok && (existing.Type == mount.TypeBind) == path.IsAbs(volume.Host) {
			existing.Source, existing.Target, existing.ReadOnly = volume.Host, destination, volume.Mode == "ro"
			host.Mounts = append(host.Mounts, existing)
			continue
		}
		host.Binds = append(host.Binds, formatVolumeBind(volume, destination, binds[volume.Original]))
	}
	return nil
}

// Preserve non-access options such as SELinux relabeling while toggling read-only.
func formatVolumeBind(volume model.VolumeMapping, destination string, previous []string) string {
	opts := []string{}
	if len(previous) == 3 {
		for _, o := range strings.Split(previous[2], ",") {
			if o != "rw" && o != "ro" && o != "" {
				opts = append(opts, o)
			}
		}
	}
	if volume.Mode == "ro" {
		opts = append(opts, "ro")
	}
	bind := volume.Host + ":" + destination
	if len(opts) > 0 {
		bind += ":" + strings.Join(opts, ",")
	}
	return bind
}

func retainAnonymousVolumes(h *container.HostConfig, current []model.VolumeMapping) error {
	// Preserve all existing bind options byte-for-byte. Pin unnamed volumes
	// that Docker would otherwise allocate again on every recreate.
	h.Mounts = slices.Clone(h.Mounts)
	named := map[string]bool{}
	for _, b := range h.Binds {
		named[strings.SplitN(b, ":", 3)[1]] = true
	}
	for j, m := range h.Mounts {
		named[m.Target] = true
		if m.Type == mount.TypeVolume && m.Source == "" {
			for _, v := range current {
				if v.Container == m.Target {
					h.Mounts[j].Source = v.Host
				}
			}
			if h.Mounts[j].Source == "" {
				return errors.New("无法确认匿名卷名称")
			}
		}
	}
	for _, v := range current {
		if !named[v.Container] && v.Host != "" {
			h.Mounts = append(h.Mounts, mount.Mount{Type: mount.TypeVolume, Source: v.Host, Target: v.Container, ReadOnly: v.Mode == "ro"})
		}
	}
	return nil
}

func applyReplacementChanges(original types.ContainerJSON, config *container.Config, host *container.HostConfig, changes model.ContainerChanges) error {
	if changes.Image != nil {
		if strings.TrimSpace(*changes.Image) == "" {
			return errors.New("镜像不能为空")
		}
		config.Image = *changes.Image
	}
	if changes.Hostname != nil {
		config.Hostname = *changes.Hostname
	}
	if err := applyNetworking(config, host, changes); err != nil {
		return err
	}
	if err := applyVolumes(original, config, host, changes.Volumes); err != nil {
		return err
	}
	if changes.Env != nil {
		if err := replaceEnvironment(config, changes.Env); err != nil {
			return err
		}
	}
	applySecuritySettings(config, host, changes)
	return applyStartupSettings(config, changes)
}

func applyNetworking(config *container.Config, host *container.HostConfig, changes model.ContainerChanges) error {
	if changes.Network != nil {
		if strings.TrimSpace(*changes.Network) == "" {
			return errors.New("网络模式不能为空")
		}
		host.NetworkMode = container.NetworkMode(*changes.Network)
	}
	if changes.Ports != nil {
		if err := applyPorts(config, host, changes.Ports); err != nil {
			return err
		}
	}
	if host.NetworkMode.IsHost() || host.NetworkMode.IsNone() || host.NetworkMode.IsContainer() {
		if len(host.PortBindings) > 0 || host.PublishAllPorts {
			return errors.New("该网络模式不支持端口映射，请先移除映射")
		}
	}
	if host.NetworkMode.IsContainer() && changes.Network != nil && changes.Hostname == nil {
		config.Hostname = ""
	}

	return nil
}

func replaceEnvironment(config *container.Config, variables []model.EnvVar) error {
	originalEnv := config.Env
	seen := map[string]bool{}
	config.Env = nil
	for _, e := range variables {
		if strings.TrimSpace(e.Key) == "" || strings.ContainsAny(e.Key, "=\x00\r\n") || seen[e.Key] || strings.ContainsRune(e.Value, 0) {
			return errors.New("环境变量名称无效或重复")
		}
		seen[e.Key] = true
		config.Env = append(config.Env, e.Key+"="+e.Value)
	}
	// A bare key suppresses the Docker image default during merge.
	for _, old := range originalEnv {
		k, _, _ := strings.Cut(old, "=")
		if !seen[k] {
			config.Env = append(config.Env, k)
			seen[k] = true
		}
	}
	return nil
}

func applySecuritySettings(config *container.Config, host *container.HostConfig, changes model.ContainerChanges) {
	if changes.Privileged != nil {
		host.Privileged = *changes.Privileged
	}
	if changes.CapAdd != nil {
		host.CapAdd = changes.CapAdd
	}
	if changes.CapDrop != nil {
		host.CapDrop = changes.CapDrop
	}
	if changes.User != nil {
		config.User = *changes.User
	}
}

func applyStartupSettings(config *container.Config, changes model.ContainerChanges) error {
	if changes.TTY != nil {
		config.Tty = *changes.TTY
	}
	if changes.Entrypoint != nil {
		config.Entrypoint = changes.Entrypoint
	}
	if changes.Cmd != nil {
		config.Cmd = changes.Cmd
	}
	if changes.WorkingDir != nil {
		if *changes.WorkingDir != "" && !path.IsAbs(*changes.WorkingDir) {
			return errors.New("工作目录必须是绝对路径")
		}
		config.WorkingDir = *changes.WorkingDir
	}
	return nil
}
