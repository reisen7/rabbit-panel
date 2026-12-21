package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/volume"

	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/tool"
)

// executeToolCalls 解析并执行 LLM 输出中的工具调用。
// 危险操作（needsConfirm）在交互式会话中先推送确认事件并阻塞等待用户答复，
// 被拒绝/超时/流断开时不执行；非交互通道（微信等）直接拒绝执行。
// 无论执行与否，结果都会反馈给 LLM 以便它如实告知用户。
func (s *Service) executeToolCalls(ctx context.Context, responseText string, onChunk func(string) error, onEvent func(ChatEvent) error, interactive bool) ([]string, error) {
	var toolResults []string
	remaining := responseText
	for {
		startIdx := strings.Index(remaining, "[[TOOL:")
		if startIdx == -1 {
			break
		}
		remaining = remaining[startIdx+7:]
		endIdx := strings.Index(remaining, "]]")
		if endIdx == -1 {
			break
		}
		toolCmd := strings.TrimSpace(remaining[:endIdx])
		remaining = remaining[endIdx+2:]

		toolResult, displayHead := s.executeToolWithConfirm(ctx, toolCmd, onEvent, interactive)
		toolResults = append(toolResults, fmt.Sprintf("工具 %s 执行结果: %s", toolCmd, toolResult))

		displayOutput := fmt.Sprintf("\n\n> %s: `%s`\n\n%s\n", displayHead, toolCmd, toolResult)
		if err := onChunk(displayOutput); err != nil {
			return nil, err
		}
	}
	return toolResults, nil
}

// executeToolWithConfirm 执行单条工具命令，返回结果文本与展示标题。
func (s *Service) executeToolWithConfirm(ctx context.Context, toolCmd string, onEvent func(ChatEvent) error, interactive bool) (string, string) {
	name, args, nodeHint, ok := parseToolCommand(toolCmd)
	if !ok || !needsConfirm(name) {
		return s.executeTool(ctx, toolCmd), "🛠️ **系统正在执行**"
	}

	nodeLabel := s.confirmNodeLabel(ctx, nodeHint)
	summary := confirmSummary(name, args, nodeLabel)

	// 非交互通道：无人可以确认，按安全策略拒绝并把原因反馈给 LLM
	if !interactive {
		return fmt.Sprintf("⚠️ 已拒绝执行「%s」：创建/启动/停止/重启/删除等关键操作需要用户在面板中确认，远程通道无法确认。请告知用户前往面板执行或确认。", summary), "⛔ **已按安全策略拒绝**"
	}

	pending, err := s.confirms.add(toolCmd)
	if err != nil {
		return "Error: 创建确认请求失败", "🛠️ **系统正在执行**"
	}
	// 推送确认事件后阻塞等待；用户答复经 /api/agent/confirm 到达
	if err := onEvent(ChatEvent{Type: "confirm", ID: pending.id, Command: toolCmd, Summary: summary}); err != nil {
		s.confirms.resolve(pending.id, false)
		return "Error: 确认请求发送失败", "🛠️ **系统正在执行**"
	}
	if !s.confirms.wait(ctx, pending, confirmTimeout) {
		return fmt.Sprintf("⚠️ 用户拒绝了「%s」或确认超时，操作未执行。请如实告知用户，不要假装执行成功。", summary), "⛔ **操作未执行**"
	}
	return s.executeTool(ctx, toolCmd), "🛠️ **已确认执行**"
}

func (s *Service) executeTool(ctx context.Context, command string) string {
	name, cleanArgs, nodeHint, ok := parseToolCommand(command)
	if !ok {
		return "Invalid command format"
	}
	if name == "list_nodes" {
		return s.formatNodeList(ctx)
	}
	address, label, err := s.resolveToolNode(ctx, nodeHint)
	if err != nil {
		return "Error: " + err.Error()
	}
	var result string
	if address != "" {
		result = s.executeRemoteTool(ctx, address, name, cleanArgs)
	} else {
		result = s.executeLocalTool(ctx, name, cleanArgs)
	}
	if label == "" {
		return result
	}
	if address == "" {
		label += "（本机）"
	}
	return "节点 " + label + "\n\n" + result
}

func (s *Service) executeLocalTool(ctx context.Context, name string, cleanArgs []string) string {
	arg1 := ""
	if len(cleanArgs) > 0 {
		arg1 = cleanArgs[0]
	}

	switch name {
	case "list_containers":
		containers, err := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{All: true})
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		var sb strings.Builder
		sb.WriteString("| ID | 名称 | 状态 |\n")
		sb.WriteString("| --- | --- | --- |\n")
		for _, c := range containers {
			cName := c.ID[:12]
			if len(c.Names) > 0 {
				cName = strings.TrimPrefix(c.Names[0], "/")
			}
			sb.WriteString(fmt.Sprintf("| %s | %s | %s |\n", c.ID[:12], cName, c.Status))
		}
		return sb.String()

	case "start_container":
		if arg1 == "" {
			return "Missing container ID"
		}
		if err := s.dockerRepo.ContainerStart(ctx, arg1, container.StartOptions{}); err != nil {
			return fmt.Sprintf("Error starting: %v", err)
		}
		return fmt.Sprintf("✅ Container %s started.", arg1)

	case "stop_container":
		if arg1 == "" {
			return "Missing container ID"
		}
		timeout := 10
		if err := s.dockerRepo.ContainerStop(ctx, arg1, &timeout); err != nil {
			return fmt.Sprintf("Error stopping: %v", err)
		}
		return fmt.Sprintf("✅ Container %s stopped.", arg1)

	case "restart_container":
		if arg1 == "" {
			return "Missing container ID"
		}
		timeout := 10
		if err := s.dockerRepo.ContainerRestart(ctx, arg1, &timeout); err != nil {
			return fmt.Sprintf("Error restarting: %v", err)
		}
		return fmt.Sprintf("✅ Container %s restarted.", arg1)

	case "get_container_logs":
		if arg1 == "" {
			return "Missing container ID"
		}
		out, err := s.dockerRepo.ContainerLogs(ctx, arg1, types.ContainerLogsOptions{
			ShowStdout: true,
			ShowStderr: true,
			Tail:       "50",
		})
		if err != nil {
			return fmt.Sprintf("Error reading logs: %v", err)
		}
		defer out.Close()
		buf := new(bytes.Buffer)
		_, _ = io.Copy(buf, io.LimitReader(out, 64*1024))
		return "```\n" + buf.String() + "\n```"

	case "inspect_container":
		if arg1 == "" {
			return "Missing container ID"
		}
		info, err := s.dockerRepo.ContainerInspect(ctx, arg1)
		if err != nil {
			return fmt.Sprintf("Error inspecting: %v", err)
		}
		return fmt.Sprintf("| 属性 | 值 |\n| --- | --- |\n| 名称 | %s |\n| 状态 | %s |\n| IP地址 | %s |\n| 镜像 | %s |",
			strings.TrimPrefix(info.Name, "/"), info.State.Status, info.NetworkSettings.IPAddress, info.Config.Image)

	case "system_status":
		cpu, _ := tool.GetCPUUsage()
		mem, _ := tool.GetMemoryUsage()
		disk, _ := tool.GetDiskUsage()
		return fmt.Sprintf("| 指标 | 使用率 |\n| --- | --- |\n| CPU | %.1f%% |\n| 内存 | %.1f%% |\n| 磁盘 | %.1f%% |", cpu, mem.Usage, disk.Usage)

	case "delete_container":
		if arg1 == "" {
			return "Missing container ID"
		}
		if err := s.dockerRepo.ContainerRemove(ctx, arg1, container.RemoveOptions{Force: true}); err != nil {
			return fmt.Sprintf("Error deleting: %v", err)
		}
		return fmt.Sprintf("✅ Container %s deleted.", arg1)

	case "run_container":
		if err := validateRunContainerArgs(cleanArgs); err != nil {
			return "❌ Error: " + err.Error()
		}
		cmdArgs := []string{"run", "-d"}
		if len(cleanArgs) > 1 && cleanArgs[1] != "" {
			cmdArgs = append(cmdArgs, "--name", cleanArgs[1])
		}
		for i := 2; i < len(cleanArgs); i++ {
			opt := cleanArgs[i]
			parts := splitToolOption(opt)
			key := strings.ToLower(parts[0])
			switch key {
			case "-p", "--publish", "-e", "--env", "-v", "--volume", "--restart", "--network", "--net":
				cmdArgs = append(cmdArgs, parts...)
			default:
				if strings.Contains(opt, ":") {
					cmdArgs = append(cmdArgs, "-p", opt)
				}
			}
		}
		cmdArgs = append(cmdArgs, "--", arg1)
		cmd := exec.CommandContext(ctx, "docker", cmdArgs...)
		output, err := cmd.CombinedOutput()
		outputStr := strings.TrimSpace(string(output))
		if err != nil {
			return fmt.Sprintf("❌ Error: %v\n%s", err, outputStr)
		}
		containerID := outputStr
		if len(containerID) > 12 {
			containerID = containerID[:12]
		}
		displayName := containerID
		if len(cleanArgs) > 1 && cleanArgs[1] != "" {
			displayName = cleanArgs[1]
		}
		return fmt.Sprintf("✅ Container %s created and started (ID: %s)", displayName, containerID)

	case "list_images":
		images, err := s.dockerRepo.ImageList(ctx, types.ImageListOptions{})
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		var sb strings.Builder
		sb.WriteString("| ID | 名称 | 大小 |\n")
		sb.WriteString("| --- | --- | --- |\n")
		for _, img := range images {
			name := "<none>"
			if len(img.RepoTags) > 0 {
				name = img.RepoTags[0]
			}
			size := fmt.Sprintf("%.1f MB", float64(img.Size)/1024/1024)
			shortID := strings.TrimPrefix(img.ID, "sha256:")
			if len(shortID) > 12 {
				shortID = shortID[:12]
			}
			sb.WriteString(fmt.Sprintf("| %s | %s | %s |\n", shortID, name, size))
		}
		return sb.String()

	case "pull_image":
		if arg1 == "" {
			return "Missing image name"
		}
		opts := types.ImagePullOptions{}
		if s.registry != nil {
			opts = s.registry.PullOptions(arg1)
		}
		if err := dockerrepo.PullImage(ctx, s.dockerRepo, dockerrepo.PullRequest{Name: arg1, Options: opts}); err != nil {
			return fmt.Sprintf("❌ Error pulling: %v", err)
		}
		return fmt.Sprintf("✅ Image %s pulled successfully.", arg1)

	case "delete_image":
		if arg1 == "" {
			return "Missing image ID"
		}
		if _, err := s.dockerRepo.ImageRemove(ctx, arg1, types.ImageRemoveOptions{Force: true}); err != nil {
			return fmt.Sprintf("Error deleting: %v", err)
		}
		return fmt.Sprintf("✅ Image %s deleted.", arg1)

	case "list_networks":
		networks, err := s.dockerRepo.NetworkList(ctx, types.NetworkListOptions{})
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		var sb strings.Builder
		sb.WriteString("| ID | 名称 | 驱动 | 范围 |\n")
		sb.WriteString("| --- | --- | --- | --- |\n")
		for _, n := range networks {
			shortID := n.ID
			if len(shortID) > 12 {
				shortID = shortID[:12]
			}
			sb.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n", shortID, n.Name, n.Driver, n.Scope))
		}
		return sb.String()

	case "create_network":
		if arg1 == "" {
			return "Missing network name"
		}
		driver := "bridge"
		if len(cleanArgs) > 1 && cleanArgs[1] != "" {
			driver = cleanArgs[1]
		}
		resp, err := s.dockerRepo.NetworkCreate(ctx, arg1, types.NetworkCreate{Driver: driver})
		if err != nil {
			return fmt.Sprintf("Error creating: %v", err)
		}
		shortID := resp.ID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		return fmt.Sprintf("✅ Network %s created (ID: %s)", arg1, shortID)

	case "delete_network":
		if arg1 == "" {
			return "Missing network ID"
		}
		if err := s.dockerRepo.NetworkRemove(ctx, arg1); err != nil {
			return fmt.Sprintf("Error deleting: %v", err)
		}
		return fmt.Sprintf("✅ Network %s deleted.", arg1)

	case "inspect_network":
		if arg1 == "" {
			return "Missing network ID"
		}
		info, err := s.dockerRepo.NetworkInspect(ctx, arg1, types.NetworkInspectOptions{})
		if err != nil {
			return fmt.Sprintf("Error inspecting: %v", err)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("**网络**: %s\n\n", info.Name))
		sb.WriteString("| 属性 | 值 |\n| --- | --- |\n")
		shortID := info.ID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		sb.WriteString(fmt.Sprintf("| ID | %s |\n", shortID))
		sb.WriteString(fmt.Sprintf("| 驱动 | %s |\n", info.Driver))
		sb.WriteString(fmt.Sprintf("| 范围 | %s |\n", info.Scope))
		sb.WriteString(fmt.Sprintf("| 容器数 | %d |\n", len(info.Containers)))
		return sb.String()

	case "list_volumes":
		vols, err := s.dockerRepo.VolumeList(ctx, volume.ListOptions{})
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		var sb strings.Builder
		sb.WriteString("| 名称 | 驱动 |\n")
		sb.WriteString("| --- | --- |\n")
		for _, v := range vols.Volumes {
			sb.WriteString(fmt.Sprintf("| %s | %s |\n", v.Name, v.Driver))
		}
		return sb.String()

	case "create_volume":
		if arg1 == "" {
			return "Missing volume name"
		}
		vol, err := s.dockerRepo.VolumeCreate(ctx, volume.CreateOptions{Name: arg1})
		if err != nil {
			return fmt.Sprintf("Error creating: %v", err)
		}
		return fmt.Sprintf("✅ Volume %s created.", vol.Name)

	case "delete_volume":
		if arg1 == "" {
			return "Missing volume name"
		}
		if err := s.dockerRepo.VolumeRemove(ctx, arg1, true); err != nil {
			return fmt.Sprintf("Error deleting: %v", err)
		}
		return fmt.Sprintf("✅ Volume %s deleted.", arg1)

	case "list_compose_projects":
		entries, err := os.ReadDir("./compose_projects")
		if err != nil {
			return fmt.Sprintf("Error reading compose dir: %v", err)
		}
		var sb strings.Builder
		sb.WriteString("| 项目名 | 状态 |\n")
		sb.WriteString("| --- | --- |\n")
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			projectDir := filepath.Join("./compose_projects", entry.Name())
			sb.WriteString(fmt.Sprintf("| %s | %s |\n", entry.Name(), composeProjectStatus(ctx, projectDir)))
		}
		return sb.String()

	case "compose_up", "compose_down", "compose_restart", "compose_status":
		if arg1 == "" {
			return "Missing project name"
		}
		if err := filerepo.ValidateComposeProjectName(arg1); err != nil {
			return "Error: " + err.Error()
		}
		projectDir := filepath.Join("./compose_projects", arg1)
		cmd, err := newComposeToolCommand(ctx, projectDir, name)
		if err != nil {
			return "Error: " + err.Error()
		}
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Sprintf("Error: %v\n%s", err, strings.TrimSpace(string(output)))
		}
		switch name {
		case "compose_up":
			return fmt.Sprintf("✅ Compose project %s started.\n```\n%s\n```", arg1, strings.TrimSpace(string(output)))
		case "compose_down":
			return fmt.Sprintf("✅ Compose project %s stopped.\n```\n%s\n```", arg1, strings.TrimSpace(string(output)))
		case "compose_restart":
			return fmt.Sprintf("✅ Compose project %s restarted.\n```\n%s\n```", arg1, strings.TrimSpace(string(output)))
		default:
			return fmt.Sprintf("**项目 %s 状态:**\n```\n%s\n```", arg1, strings.TrimSpace(string(output)))
		}

	case "prune_containers":
		if s.containers == nil {
			return "Error: 容器清理服务未配置。"
		}
		result, err := s.containers.PruneContainers(ctx)
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		return fmt.Sprintf("✅ 已清理 %d 个已停止容器，释放 %d 字节。", len(result.ContainersDeleted), result.SpaceReclaimed)

	case "prune_images":
		cmd := exec.CommandContext(ctx, "docker", "image", "prune", "-f")
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Sprintf("Error: %v\n%s", err, strings.TrimSpace(string(output)))
		}
		return fmt.Sprintf("✅ 已清理未使用镜像。\n```\n%s\n```", strings.TrimSpace(string(output)))

	default:
		return "Unknown tool: " + name
	}
}

func newComposeToolCommand(ctx context.Context, projectDir, toolName string) (*exec.Cmd, error) {
	file, err := filerepo.ResolveComposeFile(projectDir)
	if err != nil {
		return nil, fmt.Errorf("解析 Compose 文件: %w", err)
	}
	args := []string{"compose", "-f", filepath.Base(file)}
	switch toolName {
	case "list_compose_projects":
		args = append(args, "ps", "--format", "json")
	case "compose_up":
		args = append(args, "up", "-d")
	case "compose_down":
		args = append(args, "down")
	case "compose_restart":
		args = append(args, "restart")
	case "compose_status":
		args = append(args, "ps", "--format", "table {{.Name}}\t{{.Status}}")
	default:
		return nil, fmt.Errorf("未知 Compose 工具: %s", toolName)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = projectDir
	return cmd, nil
}

func composeProjectStatus(ctx context.Context, projectDir string) string {
	cmd, err := newComposeToolCommand(ctx, projectDir, "list_compose_projects")
	if err != nil {
		return "unknown"
	}
	output, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	running, total := 0, 0
	for line := range strings.SplitSeq(string(output), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		total++
		var item struct {
			State string `json:"State"`
		}
		if json.Unmarshal([]byte(line), &item) == nil && item.State == "running" {
			running++
		}
	}
	switch {
	case running == 0:
		return "stopped"
	case running == total:
		return "running"
	default:
		return "partial"
	}
}

func fallbackToolCommand(message string) string {
	text := strings.ToLower(strings.TrimSpace(message))
	if text == "" {
		return ""
	}
	if !strings.Contains(text, "容器") && !strings.Contains(text, "container") && !strings.Contains(text, "docker ps") {
		return ""
	}
	for _, word := range []string{"停止", "重启", "删除", "启动", "日志", "stop", "restart", "delete", "remove", "start", "log"} {
		if strings.Contains(text, word) {
			return ""
		}
	}
	for _, word := range []string{"哪些", "哪个", "有哪", "列出", "列表", "查看", "看看", "运行", "状态", "list", "ps", "running"} {
		if strings.Contains(text, word) {
			return "list_containers()"
		}
	}
	return ""
}

func splitToolOption(opt string) []string {
	opt = strings.TrimSpace(opt)
	eqIdx := strings.IndexByte(opt, '=')
	spIdx := strings.IndexByte(opt, ' ')
	if eqIdx >= 0 && (spIdx < 0 || eqIdx < spIdx) {
		return []string{strings.TrimSpace(opt[:eqIdx]), strings.TrimSpace(opt[eqIdx+1:])}
	}
	if spIdx >= 0 {
		return []string{strings.TrimSpace(opt[:spIdx]), strings.TrimSpace(opt[spIdx+1:])}
	}
	return []string{opt}
}

// confirmNodeLabel 解析本次工具调用的目标节点名称，供确认卡片展示。
func (s *Service) confirmNodeLabel(ctx context.Context, hint string) string {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		if selected, ok := ctx.Value(agentNodeKey{}).(string); ok {
			hint = strings.TrimSpace(selected)
		}
	}
	if hint == "" {
		return ""
	}
	if s.nodes != nil {
		if node, err := s.nodes.FindNode(hint); err == nil && node != nil {
			if name := strings.TrimSpace(node.Name); name != "" {
				return name
			}
			return node.ID
		}
	}
	return hint
}

// validateRunContainerArgs 校验智能体 run_container 参数，阻断以下风险：
// 1. 镜像名/容器名以 '-' 开头导致 docker CLI 参数注入（如 --privileged）；
// 2. 宿主机路径 bind mount（-v /:/host、/var/run/docker.sock 等）；
// 3. 白名单外的危险选项（--privileged、--cap-add、--pid、--mount、--network=host 等）。
func validateRunContainerArgs(args []string) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return fmt.Errorf("Missing image name")
	}
	if strings.HasPrefix(strings.TrimSpace(args[0]), "-") {
		return fmt.Errorf("镜像名不能以 '-' 开头")
	}
	if len(args) > 1 && strings.HasPrefix(strings.TrimSpace(args[1]), "-") {
		return fmt.Errorf("容器名不能以 '-' 开头")
	}
	for i := 2; i < len(args); i++ {
		opt := strings.TrimSpace(args[i])
		if opt == "" {
			continue
		}
		parts := splitToolOption(opt)
		key := strings.ToLower(parts[0])
		val := ""
		if len(parts) > 1 {
			val = strings.TrimSpace(parts[1])
		}
		switch key {
		case "-p", "--publish":
			if val == "" || strings.HasPrefix(val, "-") {
				return fmt.Errorf("无效的端口映射参数: %s", opt)
			}
		case "-e", "--env":
			if val == "" || strings.HasPrefix(val, "-") {
				return fmt.Errorf("无效的环境变量参数: %s", opt)
			}
		case "-v", "--volume":
			if val == "" || strings.ContainsAny(val, `\~`) || strings.Contains(val, "..") {
				return fmt.Errorf("安全策略禁止在智能体中使用宿主机目录挂载（%s），仅允许命名卷；如需挂载宿主机目录请在面板界面手动操作", val)
			}
			segs := strings.Split(val, ":")
			if len(segs) < 2 || len(segs) > 3 {
				return fmt.Errorf("卷挂载格式应为 <卷名>:<容器路径>[:ro|rw]: %s", opt)
			}
			hostSide := strings.TrimSpace(segs[0])
			containerSide := strings.TrimSpace(segs[1])
			if !strings.HasPrefix(containerSide, "/") {
				return fmt.Errorf("安全策略禁止在智能体中使用宿主机目录挂载（%s），仅允许命名卷；如需挂载宿主机目录请在面板界面手动操作", val)
			}
			if len(segs) == 3 && strings.ContainsAny(segs[2], `/\`) {
				return fmt.Errorf("安全策略禁止在智能体中使用宿主机目录挂载（%s），仅允许命名卷；如需挂载宿主机目录请在面板界面手动操作", val)
			}
			if !isSafeNamedVolume(hostSide) {
				return fmt.Errorf("安全策略禁止在智能体中使用宿主机目录挂载（%s），仅允许命名卷；如需挂载宿主机目录请在面板界面手动操作", hostSide)
			}
		case "--restart":
			if !isSafeRestartPolicy(val) {
				return fmt.Errorf("不支持的重启策略: %s", val)
			}
		case "--network", "--net":
			lowerNet := strings.ToLower(val)
			if lowerNet == "" || lowerNet == "host" || strings.HasPrefix(lowerNet, "container:") || strings.HasPrefix(val, "-") {
				return fmt.Errorf("安全策略禁止使用 %s 网络模式", val)
			}
		default:
			if strings.HasPrefix(opt, "-") {
				return fmt.Errorf("安全策略禁止在智能体 run_container 中使用参数: %s", parts[0])
			}
			if !strings.Contains(opt, ":") || strings.Contains(opt, "=") {
				return fmt.Errorf("不支持的容器参数: %s", opt)
			}
		}
	}
	return nil
}

// isSafeNamedVolume 仅允许合法的 Docker 命名卷（禁止绝对/相对路径、路径分隔符与 ".."）。
func isSafeNamedVolume(name string) bool {
	if name == "" || len(name) > 128 || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\:~`) || strings.Contains(name, "..") {
		return false
	}
	for i, r := range name {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlnum {
			return false
		}
		if !isAlnum && r != '_' && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

func isSafeRestartPolicy(policy string) bool {
	switch policy {
	case "no", "always", "unless-stopped", "on-failure":
		return true
	}
	if strings.HasPrefix(policy, "on-failure:") {
		rest := strings.TrimPrefix(policy, "on-failure:")
		if rest == "" {
			return false
		}
		for _, r := range rest {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	return false
}
