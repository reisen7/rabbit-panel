package container

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
	"github.com/gin-gonic/gin"

	"rabbit-panel/router/stream"
)

func (r *handlers) handleContainerRun(c *gin.Context) {
	var reqBody struct {
		Image   string `json:"image"`
		Name    string `json:"name"`
		Restart string `json:"restart"`
		Network string `json:"network"`
		Ports   []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"ports"`
		Env []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"env"`
		Volumes []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"volumes"`
	}

	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	if reqBody.Image == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "镜像名称不能为空"})
		return
	}

	ctx := c.Request.Context()

	// Pull image if needed
	_, _, err := r.app.DockerRepo.ImageInspectWithRaw(ctx, reqBody.Image)
	if err != nil {
		reader, err := r.app.DockerRepo.ImagePull(ctx, reqBody.Image, r.app.RegistryService.PullOptions(reqBody.Image))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("拉取镜像失败: %v", err)})
			return
		}
		_, _ = io.Copy(io.Discard, reader)
		_ = reader.Close()
	}

	// Build container config
	containerConfig := &container.Config{Image: reqBody.Image}
	for _, env := range reqBody.Env {
		if env.Key != "" {
			containerConfig.Env = append(containerConfig.Env, fmt.Sprintf("%s=%s", env.Key, env.Value))
		}
	}

	hostConfig := &container.HostConfig{}
	if len(reqBody.Ports) > 0 {
		portBindings := make(map[nat.Port][]nat.PortBinding)
		exposedPorts := make(map[nat.Port]struct{})
		for _, p := range reqBody.Ports {
			if p.Host != "" && p.Container != "" {
				cPort := nat.Port(p.Container + "/tcp")
				exposedPorts[cPort] = struct{}{}
				portBindings[cPort] = []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: p.Host}}
			}
		}
		containerConfig.ExposedPorts = exposedPorts
		hostConfig.PortBindings = portBindings
	}
	for _, v := range reqBody.Volumes {
		if v.Host != "" && v.Container != "" {
			hostConfig.Binds = append(hostConfig.Binds, fmt.Sprintf("%s:%s", v.Host, v.Container))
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
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("创建容器失败: %v", err)})
		return
	}

	if err := r.app.DockerRepo.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		r.app.DockerRepo.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("启动容器失败: %v", err)})
		return
	}

	r.app.CacheRepo.InvalidateContainers()
	c.JSON(http.StatusOK, gin.H{"status": "success", "id": resp.ID})
}

func (r *handlers) handleContainerRunStream(c *gin.Context) {
	var reqBody struct {
		Image   string `json:"image"`
		Name    string `json:"name"`
		Restart string `json:"restart"`
		Network string `json:"network"`
		Ports   []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"ports"`
		Env []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"env"`
		Volumes []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"volumes"`
	}

	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	if reqBody.Image == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "镜像名称不能为空"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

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
	_, _, err := r.app.DockerRepo.ImageInspectWithRaw(ctx, reqBody.Image)
	if err != nil {
		sendLog(fmt.Sprintf("镜像 %s 不存在，开始拉取...", reqBody.Image))
		reader, err := r.app.DockerRepo.ImagePull(ctx, reqBody.Image, r.app.RegistryService.PullOptions(reqBody.Image))
		if err != nil {
			sendError(fmt.Sprintf("拉取镜像失败: %v", err))
			return
		}
		pullErr := func() error {
			defer reader.Close()
			decoder := json.NewDecoder(reader)
			for {
				var status struct {
					Status   string `json:"status"`
					Progress string `json:"progress"`
					ID       string `json:"id"`
					Error    string `json:"error"`
				}
				if err := decoder.Decode(&status); err != nil {
					if err == io.EOF {
						return nil
					}
					return err
				}
				if status.Error != "" {
					return fmt.Errorf("%s", status.Error)
				}
				if status.Progress != "" {
					sendLog(fmt.Sprintf("%s: %s %s", status.ID, status.Status, status.Progress))
				} else if status.Status != "" {
					sendLog(status.Status)
				}
			}
		}()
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
	if len(reqBody.Ports) > 0 {
		portBindings := make(map[nat.Port][]nat.PortBinding)
		exposedPorts := make(map[nat.Port]struct{})
		for _, p := range reqBody.Ports {
			if p.Host != "" && p.Container != "" {
				cPort := nat.Port(p.Container + "/tcp")
				exposedPorts[cPort] = struct{}{}
				portBindings[cPort] = []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: p.Host}}
			}
		}
		containerConfig.ExposedPorts = exposedPorts
		hostConfig.PortBindings = portBindings
	}
	for _, v := range reqBody.Volumes {
		if v.Host != "" && v.Container != "" {
			hostConfig.Binds = append(hostConfig.Binds, fmt.Sprintf("%s:%s", v.Host, v.Container))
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
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	cmd := strings.TrimSpace(reqBody.Command)
	if cmd == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "命令不能为空"})
		return
	}

	// 按 shell 词法拆分后直接 exec docker，不经过 shell 解释器：
	// 分词之外的元字符（; | & ` $ 等）只作为普通参数传给 docker，无法形成命令注入。
	args, err := splitShellWords(cmd)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "命令解析失败: " + err.Error()})
		return
	}
	if len(args) < 2 || args[0] != "docker" || args[1] != "run" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只支持 docker run 命令"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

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
