package container

import (
	"bufio"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/container"
	"github.com/gin-gonic/gin"

	containermodel "rabbit-panel/model/container"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/router/respond"
	"rabbit-panel/router/stream"
	containers "rabbit-panel/service/container"
)

func parseRunPorts(mappings []containermodel.PortMapping) ([]containers.PublishedPort, error) {
	ports := make([]containers.PublishedPort, 0, len(mappings))
	for _, mapping := range mappings {
		port, err := containers.ParsePublishedPort(mapping.Host, mapping.Container)
		if err != nil {
			return nil, err
		}
		ports = append(ports, port)
	}
	return ports, nil
}

func (r *handlers) handleContainerRun(c *gin.Context) {
	var reqBody struct {
		Image   string                       `json:"image"`
		Name    string                       `json:"name"`
		Restart string                       `json:"restart"`
		Network string                       `json:"network"`
		Ports   []containermodel.PortMapping `json:"ports"`
		Env     []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"env"`
		Labels  map[string]string `json:"labels"`
		Volumes []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
			ReadOnly  bool   `json:"readOnly,omitempty"`
		} `json:"volumes"`
	}

	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	if reqBody.Image == "" {
		respond.Error(c, http.StatusBadRequest, "镜像名称不能为空")
		return
	}
	ports, err := parseRunPorts(reqBody.Ports)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	ctx := c.Request.Context()

	// Pull image if needed
	_, _, err = r.app.DockerRepo.ImageInspectWithRaw(ctx, reqBody.Image)
	if err != nil {
		err := dockerrepo.PullImage(ctx, r.app.DockerRepo, dockerrepo.PullRequest{
			Name:    reqBody.Image,
			Options: r.app.RegistryService.PullOptions(reqBody.Image),
		})
		if err != nil {
			respond.Error(c, http.StatusInternalServerError, fmt.Sprintf("拉取镜像失败: %v", err))
			return
		}
	}

	// Build container config
	containerConfig := &container.Config{Image: reqBody.Image}
	if len(reqBody.Labels) > 0 {
		containerConfig.Labels = make(map[string]string, len(reqBody.Labels))
		for key, value := range reqBody.Labels {
			containerConfig.Labels[key] = value
		}
	}
	for _, env := range reqBody.Env {
		if env.Key != "" {
			containerConfig.Env = append(containerConfig.Env, fmt.Sprintf("%s=%s", env.Key, env.Value))
		}
	}

	hostConfig := &container.HostConfig{}
	containers.ApplyPublishedPorts(containerConfig, hostConfig, ports)
	for _, v := range reqBody.Volumes {
		if v.Host != "" && v.Container != "" {
			bind := fmt.Sprintf("%s:%s", v.Host, v.Container)
			if v.ReadOnly {
				bind += ":ro"
			}
			hostConfig.Binds = append(hostConfig.Binds, bind)
		}
	}
	if reqBody.Restart != "" {
		hostConfig.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyMode(reqBody.Restart)}
	}
	if reqBody.Network != "" {
		hostConfig.NetworkMode = container.NetworkMode(reqBody.Network)
	}

	resp, err := r.app.DockerRepo.ContainerCreate(ctx, containerConfig, hostConfig, nil, nil, reqBody.Name)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, fmt.Sprintf("创建容器失败: %v", err))
		return
	}

	if err := r.app.DockerRepo.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		r.app.DockerRepo.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
		respond.Error(c, http.StatusInternalServerError, fmt.Sprintf("启动容器失败: %v", err))
		return
	}

	r.app.CacheRepo.InvalidateContainers()
	c.JSON(http.StatusOK, gin.H{"status": "success", "id": resp.ID})
}

func (r *handlers) handleContainerRunStream(c *gin.Context) {
	var reqBody struct {
		Image   string                       `json:"image"`
		Name    string                       `json:"name"`
		Restart string                       `json:"restart"`
		Network string                       `json:"network"`
		Ports   []containermodel.PortMapping `json:"ports"`
		Env     []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"env"`
		Volumes []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
			ReadOnly  bool   `json:"readOnly,omitempty"`
		} `json:"volumes"`
	}

	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	if reqBody.Image == "" {
		respond.Error(c, http.StatusBadRequest, "镜像名称不能为空")
		return
	}
	ports, err := parseRunPorts(reqBody.Ports)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	stream.SetSSEHeaders(c.Writer)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.Status(http.StatusInternalServerError)
		return
	}

	sendLog := func(msg string) {
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "log", "message": msg})
		flusher.Flush()
	}
	sendError := func(msg string) {
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "error", "message": msg})
		flusher.Flush()
	}
	sendSuccess := func(id string) {
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "success", "id": id})
		flusher.Flush()
	}

	ctx := c.Request.Context()

	// Check image
	sendLog("检查本地镜像...")
	_, _, err = r.app.DockerRepo.ImageInspectWithRaw(ctx, reqBody.Image)
	if err != nil {
		sendLog(fmt.Sprintf("镜像 %s 不存在，开始拉取...", reqBody.Image))
		pullErr := dockerrepo.PullImage(ctx, r.app.DockerRepo, dockerrepo.PullRequest{
			Name:     reqBody.Image,
			Options:  r.app.RegistryService.PullOptions(reqBody.Image),
			Progress: sendLog,
		})
		if pullErr != nil {
			sendError(fmt.Sprintf("拉取镜像失败: %v", pullErr))
			return
		}
		sendLog("镜像拉取完成")
	} else {
		sendLog("镜像已存在")
	}

	// Build config
	containerConfig := &container.Config{Image: reqBody.Image}
	for _, env := range reqBody.Env {
		if env.Key != "" {
			containerConfig.Env = append(containerConfig.Env, fmt.Sprintf("%s=%s", env.Key, env.Value))
		}
	}
	hostConfig := &container.HostConfig{}
	containers.ApplyPublishedPorts(containerConfig, hostConfig, ports)
	for _, v := range reqBody.Volumes {
		if v.Host != "" && v.Container != "" {
			bind := fmt.Sprintf("%s:%s", v.Host, v.Container)
			if v.ReadOnly {
				bind += ":ro"
			}
			hostConfig.Binds = append(hostConfig.Binds, bind)
		}
	}
	if reqBody.Restart != "" {
		hostConfig.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyMode(reqBody.Restart)}
	}
	if reqBody.Network != "" {
		hostConfig.NetworkMode = container.NetworkMode(reqBody.Network)
	}

	sendLog("创建容器...")
	resp, err := r.app.DockerRepo.ContainerCreate(ctx, containerConfig, hostConfig, nil, nil, reqBody.Name)
	if err != nil {
		sendError(fmt.Sprintf("创建容器失败: %v", err))
		return
	}
	shortID := resp.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	sendLog(fmt.Sprintf("容器已创建，ID: %s", shortID))

	sendLog("启动容器...")
	if err := r.app.DockerRepo.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		r.app.DockerRepo.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
		sendError(fmt.Sprintf("启动容器失败: %v", err))
		return
	}

	sendLog("容器启动成功！")
	r.app.CacheRepo.InvalidateContainers()
	sendSuccess(shortID)
}

func (r *handlers) handleContainerRunRaw(c *gin.Context) {
	var reqBody struct {
		Command string `json:"command"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	cmd := strings.TrimSpace(reqBody.Command)
	if cmd == "" {
		respond.Error(c, http.StatusBadRequest, "命令不能为空")
		return
	}

	// 按 shell 词法拆分后直接 exec docker，不经过 shell 解释器：
	// 分词之外的元字符（; | & ` $ 等）只作为普通参数传给 docker，无法形成命令注入。
	args, err := splitShellWords(cmd)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, "命令解析失败: "+err.Error())
		return
	}
	if len(args) < 2 || args[0] != "docker" || args[1] != "run" {
		respond.Error(c, http.StatusBadRequest, "只支持 docker run 命令")
		return
	}

	stream.SetSSEHeaders(c.Writer)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.Status(http.StatusInternalServerError)
		return
	}

	var writeMu sync.Mutex
	sendLog := func(msg string) {
		writeMu.Lock()
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "log", "message": msg})
		flusher.Flush()
		writeMu.Unlock()
	}
	sendError := func(msg string) {
		writeMu.Lock()
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "error", "message": msg})
		flusher.Flush()
		writeMu.Unlock()
	}
	sendSuccess := func(id string) {
		writeMu.Lock()
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "success", "id": id})
		flusher.Flush()
		writeMu.Unlock()
	}

	sendLog(fmt.Sprintf("执行命令: %s", cmd))

	execCmd := exec.CommandContext(c.Request.Context(), args[0], args[1:]...)

	stdout, err := execCmd.StdoutPipe()
	if err != nil {
		sendError(fmt.Sprintf("获取输出失败: %v", err))
		return
	}
	stderr, err := execCmd.StderrPipe()
	if err != nil {
		sendError(fmt.Sprintf("获取错误输出失败: %v", err))
		return
	}

	if err := execCmd.Start(); err != nil {
		sendError(fmt.Sprintf("启动命令失败: %v", err))
		return
	}

	var (
		idMu        sync.Mutex
		containerID string
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if len(line) == 64 || len(line) == 12 {
				id := line
				if len(id) > 12 {
					id = id[:12]
				}
				idMu.Lock()
				containerID = id
				idMu.Unlock()
			}
			sendLog(line)
		}
	}()

	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			sendLog(scanner.Text())
		}
	}()

	// 按 os/exec 契约：必须等待所有 StdoutPipe/StderrPipe 读完后再调用 Wait()
	wg.Wait()

	if err := execCmd.Wait(); err != nil {
		sendError(fmt.Sprintf("命令执行失败: %v", err))
		return
	}

	r.app.CacheRepo.InvalidateContainers()
	idMu.Lock()
	cid := containerID
	idMu.Unlock()
	if cid != "" {
		sendSuccess(cid)
	} else {
		sendSuccess("completed")
	}
}
