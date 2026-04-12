package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"container-platform/services"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

type DockerHandler struct {
	service *services.DockerService
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

func NewDockerHandler() (*DockerHandler, error) {
	svc, err := services.NewDockerService()
	if err != nil {
		return nil, err
	}
	return &DockerHandler{service: svc}, nil
}

// GetService 获取 DockerService 实例（用于监控等）
func (h *DockerHandler) GetService() *services.DockerService {
	return h.service
}

// ListContainers 支持按名称搜索
func (h *DockerHandler) ListContainers(c *gin.Context) {
	all := c.Query("all") == "true"
	search := c.Query("search")
	containers, err := h.service.ListContainers(all)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if search != "" {
		filtered := []types.Container{}
		for _, cont := range containers {
			for _, name := range cont.Names {
				if strings.Contains(strings.ToLower(name), strings.ToLower(search)) {
					filtered = append(filtered, cont)
					break
				}
			}
		}
		containers = filtered
	}
	c.JSON(http.StatusOK, containers)
}

// GetContainerDetail 获取容器详情（含配置、状态、网络等）
func (h *DockerHandler) GetContainerDetail(c *gin.Context) {
	id := c.Param("id")

	// 获取容器列表找到目标容器
	containers, err := h.service.ListContainers(true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var targetContainer *types.Container
	for _, cont := range containers {
		if cont.ID == id || strings.HasPrefix(cont.ID, id) {
			targetContainer = &cont
			break
		}
	}

	if targetContainer == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "容器未找到"})
		return
	}

	// 获取容器详情（inspect）
	inspect, err := h.service.InspectContainer(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 获取容器统计（实时资源使用）
	stats, err := h.service.GetContainerStats(id)
	if err != nil {
		// 非阻塞错误，只是没有实时数据
		stats = nil
	}

	// 组装响应
	detail := gin.H{
		"id":       targetContainer.ID,
		"short_id": targetContainer.ID[:12],
		"name":     strings.TrimPrefix(targetContainer.Names[0], "/"),
		"image":    targetContainer.Image,
		"image_id": targetContainer.ImageID,
		"command":  targetContainer.Command,
		"created":  time.Unix(targetContainer.Created, 0).Format("2006-01-02 15:04:05"),
		"ports":    targetContainer.Ports,
		"labels":   targetContainer.Labels,
		"state":    targetContainer.State,
		"status":   targetContainer.Status,
		"inspect": gin.H{
			"config": gin.H{
				"hostname":      inspect.Config.Hostname,
				"domainname":    inspect.Config.Domainname,
				"user":          inspect.Config.User,
				"env":           inspect.Config.Env,
				"cmd":           inspect.Config.Cmd,
				"entrypoint":    inspect.Config.Entrypoint,
				"working_dir":   inspect.Config.WorkingDir,
				"labels":        inspect.Config.Labels,
				"exposed_ports": inspect.Config.ExposedPorts,
			},
			"network_settings": gin.H{
				"ip_address":  inspect.NetworkSettings.IPAddress,
				"gateway":     inspect.NetworkSettings.Gateway,
				"mac_address": inspect.NetworkSettings.MacAddress,
				"ports":       inspect.NetworkSettings.Ports,
				"networks":    inspect.NetworkSettings.Networks,
			},
			"host_config": gin.H{
				"binds":          inspect.HostConfig.Binds,
				"port_bindings":  inspect.HostConfig.PortBindings,
				"restart_policy": inspect.HostConfig.RestartPolicy,
				"auto_remove":    inspect.HostConfig.AutoRemove,
				"privileged":     inspect.HostConfig.Privileged,
				"memory":         inspect.HostConfig.Memory,
				"memory_swap":    inspect.HostConfig.MemorySwap,
				"cpu_shares":     inspect.HostConfig.CPUShares,
				"cpu_quota":      inspect.HostConfig.CPUQuota,
				"cpu_period":     inspect.HostConfig.CPUPeriod,
				"cpu_count":      inspect.HostConfig.CPUCount,
				"cpuset_cpus":    inspect.HostConfig.CpusetCpus,
			},
			"state": gin.H{
				"status":      inspect.State.Status,
				"running":     inspect.State.Running,
				"paused":      inspect.State.Paused,
				"restarting":  inspect.State.Restarting,
				"oom_killed":  inspect.State.OOMKilled,
				"dead":        inspect.State.Dead,
				"pid":         inspect.State.Pid,
				"exit_code":   inspect.State.ExitCode,
				"error":       inspect.State.Error,
				"started_at":  inspect.State.StartedAt,
				"finished_at": inspect.State.FinishedAt,
				"health":      inspect.State.Health,
			},
			"mounts": inspect.Mounts,
		},
		"stats": stats,
	}

	c.JSON(http.StatusOK, detail)
}

// GetContainerProcesses 获取容器内进程（top命令）
func (h *DockerHandler) GetContainerProcesses(c *gin.Context) {
	id := c.Param("id")

	procs, err := h.service.GetContainerTop(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, procs)
}

// GetContainerStatsHistory 获取容器资源使用历史（修复：查询容器专用表）
func (h *DockerHandler) GetContainerStatsHistory(c *gin.Context) {
	id := c.Param("id")
	hours, _ := strconv.Atoi(c.DefaultQuery("hours", "1"))

	// 查询容器专用历史表
	history, err := services.GetContainerStatsHistory(id, hours)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"container_id": id,
		"hours":        hours,
		"data":         history,
		"count":        len(history),
	})
}

// CheckPortUsage 检查端口占用情况
func (h *DockerHandler) CheckPortUsage(c *gin.Context) {
	port := c.Query("port")
	if port == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少port参数"})
		return
	}

	// 获取所有容器检查端口映射
	containers, err := h.service.ListContainers(true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var usedBy []gin.H
	for _, cont := range containers {
		for _, p := range cont.Ports {
			if strconv.Itoa(int(p.PublicPort)) == port {
				usedBy = append(usedBy, gin.H{
					"container_id":   cont.ID,
					"container_name": strings.TrimPrefix(cont.Names[0], "/"),
					"private_port":   p.PrivatePort,
					"type":           p.Type,
				})
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"port":    port,
		"in_use":  len(usedBy) > 0,
		"used_by": usedBy,
	})
}

// CreateContainer 支持多端口、环境变量、挂载卷、CPU/内存限制
func (h *DockerHandler) CreateContainer(c *gin.Context) {
	var req struct {
		Name     string                   `json:"name" binding:"required"`
		Image    string                   `json:"image" binding:"required"`
		Ports    []map[string]interface{} `json:"ports"`
		Env      []string                 `json:"env"`
		Binds    []string                 `json:"binds"`
		CPULimit float64                  `json:"cpu_limit"`
		MemoryMB int64                    `json:"memory_mb"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 检查端口占用
	for _, p := range req.Ports {
		hostPort, _ := p["host"].(string)
		if hostPort != "" {
			portInt, _ := strconv.Atoi(hostPort)
			if portInt > 0 {
				// 检查是否被其他容器使用
				containers, _ := h.service.ListContainers(true)
				for _, cont := range containers {
					for _, cp := range cont.Ports {
						if int(cp.PublicPort) == portInt && strings.TrimPrefix(cont.Names[0], "/") != req.Name {
							c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("端口 %s 已被容器 %s 占用", hostPort, strings.TrimPrefix(cont.Names[0], "/"))})
							return
						}
					}
				}
			}
		}
	}

	// 自动创建宿主机挂载目录
	for _, bind := range req.Binds {
		parts := strings.SplitN(bind, ":", 2)
		if len(parts) < 2 {
			continue
		}
		hostPath := parts[0]
		if _, err := os.Stat(hostPath); os.IsNotExist(err) {
			if err := os.MkdirAll(hostPath, 0755); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("无法创建宿主机目录 %s: %v", hostPath, err)})
				return
			}
		}
	}

	config := &container.Config{
		Image: req.Image,
		Env:   req.Env,
	}

	exposedPorts := nat.PortSet{}
	portBindings := nat.PortMap{}
	for _, p := range req.Ports {
		hostPort, _ := p["host"].(string)
		containerPort, _ := p["container"].(string)
		proto, _ := p["protocol"].(string)
		if proto == "" {
			proto = "tcp"
		}
		port, err := nat.NewPort(proto, containerPort)
		if err != nil {
			continue
		}
		exposedPorts[port] = struct{}{}
		portBindings[port] = []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: hostPort}}
	}
	config.ExposedPorts = exposedPorts

	hostConfig := &container.HostConfig{
		PortBindings: portBindings,
		Binds:        req.Binds,
	}

	// 设置资源限制
	if req.CPULimit > 0 {
		hostConfig.Resources.NanoCPUs = int64(req.CPULimit * 1e9)
	}
	if req.MemoryMB > 0 {
		hostConfig.Resources.Memory = req.MemoryMB * 1024 * 1024
	}

	id, err := h.service.CreateContainer(config, hostConfig, req.Name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"id": id, "message": "容器创建成功"})
}

func (h *DockerHandler) StartContainer(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.StartContainer(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "容器已启动"})
}

func (h *DockerHandler) StopContainer(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.StopContainer(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "容器已停止"})
}

func (h *DockerHandler) RestartContainer(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.RestartContainer(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "容器已重启"})
}

func (h *DockerHandler) RemoveContainer(c *gin.Context) {
	id := c.Param("id")
	containers, _ := h.service.ListContainers(true)
	for _, cont := range containers {
		if cont.ID == id || strings.HasPrefix(cont.ID, id) {
			if cont.State == "running" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "请先停止容器再删除"})
				return
			}
			break
		}
	}
	if err := h.service.RemoveContainer(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "容器已删除"})
}

func (h *DockerHandler) GetLogs(c *gin.Context) {
	id := c.Param("id")
	tail, _ := strconv.Atoi(c.DefaultQuery("tail", "100"))
	since := c.Query("since") // 新增：时间范围过滤
	until := c.Query("until")

	options := types.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       strconv.Itoa(tail),
		Timestamps: true,
	}

	if since != "" {
		options.Since = since
	}
	if until != "" {
		options.Until = until
	}

	logs, err := h.service.GetLogsWithOptions(id, options)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.String(http.StatusOK, logs)
}

// LogsWebSocket WebSocket日志流（优化版）
func (h *DockerHandler) LogsWebSocket(c *gin.Context) {
	id := c.Param("id")
	tail, _ := strconv.Atoi(c.DefaultQuery("tail", "100"))
	follow := c.Query("follow") == "true"
	since := c.DefaultQuery("since", "")       // 新增
	until := c.DefaultQuery("until", "")       // 新增
	keywords := c.DefaultQuery("keywords", "") // 新增：关键词过滤

	log.Printf("[LogsWebSocket] 开始处理: id=%s, tail=%d, follow=%v, since=%s, until=%s", id, tail, follow, since, until)

	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("[LogsWebSocket] WebSocket升级失败: %v", err)
		return
	}

	// 使用更优雅的关闭方式
	closeChan := make(chan bool)
	defer func() {
		close(closeChan)
		time.Sleep(100 * time.Millisecond)
		ws.Close()
		log.Printf("[LogsWebSocket] 连接关闭")
	}()

	// 发送初始消息
	if err := ws.WriteMessage(websocket.TextMessage, []byte("--- 连接成功，正在获取日志 ---\n")); err != nil {
		log.Printf("[LogsWebSocket] 写入初始消息失败: %v", err)
		return
	}

	// 获取完整容器ID
	containers, err := h.service.ListContainers(true)
	if err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("获取容器列表失败: %v", err)))
		return
	}
	var fullID string
	for _, cont := range containers {
		if strings.HasPrefix(cont.ID, id) {
			fullID = cont.ID
			break
		}
	}
	if fullID == "" {
		ws.WriteMessage(websocket.TextMessage, []byte("容器不存在"))
		return
	}
	log.Printf("[LogsWebSocket] 找到完整容器ID: %s", fullID)

	options := types.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       strconv.Itoa(tail),
		Follow:     follow,
		Timestamps: true,
	}

	if since != "" {
		options.Since = since
	}
	if until != "" {
		options.Until = until
	}

	reader, err := h.service.GetLogsStreamWithOptions(fullID, options)
	if err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("获取日志流失败: %v", err)))
		return
	}
	defer reader.Close()
	log.Printf("[LogsWebSocket] 成功获取日志流，开始转发")

	// 使用带超时的读取，避免阻塞导致无法响应关闭信号
	buf := make([]byte, 4096)
	hasLog := false
	done := make(chan error, 1)

	// 在goroutine中读取日志
	go func() {
		for {
			n, err := reader.Read(buf)
			if n > 0 {
				hasLog = true
				data := buf[:n]

				// 如果有关键词，进行过滤高亮
				if keywords != "" {
					line := string(data)
					if strings.Contains(line, keywords) {
						// 高亮显示（ANSI红色背景）
						line = strings.ReplaceAll(line, keywords, fmt.Sprintf("\x1b[41m\x1b[37m%s\x1b[0m", keywords))
						data = []byte(line)
					}
				}

				if writeErr := ws.WriteMessage(websocket.TextMessage, data); writeErr != nil {
					log.Printf("[LogsWebSocket] 写入WebSocket失败: %v", writeErr)
					done <- writeErr
					return
				}
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()

	// 等待读取完成或连接关闭
	select {
	case err := <-done:
		if err == io.EOF {
			if !hasLog {
				ws.WriteMessage(websocket.TextMessage, []byte("(容器暂无日志输出)\n"))
			}
			ws.WriteMessage(websocket.TextMessage, []byte("\n--- 日志流结束 ---\n"))
			log.Printf("[LogsWebSocket] 日志流EOF")
		} else {
			log.Printf("[LogsWebSocket] 读取容器日志错误: %v", err)
			ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("\n--- 读取错误: %v ---\n", err)))
		}
	case <-closeChan:
		log.Printf("[LogsWebSocket] 收到关闭信号")
	}

	// 发送正常关闭消息
	ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "stream finished"), time.Now().Add(time.Second))
}

// ExecWebSocket 交互式终端（修复版）
func (h *DockerHandler) ExecWebSocket(c *gin.Context) {
	id := c.Param("id")
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("[ExecWebSocket] 升级失败: %v", err)
		return
	}

	// 延迟关闭，确保所有消息发送完毕
	defer func() {
		time.Sleep(100 * time.Millisecond)
		ws.Close()
	}()

	log.Printf("[ExecWebSocket] 容器 %s 终端连接已建立", id)

	// 尝试多种shell
	var cmd []string
	var execID string

	for _, shell := range [][]string{
		{"/bin/bash"},
		{"/bin/sh"},
		{"/bin/ash"},
	} {
		execID, err = h.service.ExecCreate(id, shell)
		if err == nil {
			cmd = shell
			break
		}
	}

	if err != nil {
		log.Printf("[ExecWebSocket] 创建exec失败: %v", err)
		ws.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31m[无法创建终端会话: "+err.Error()+"]\x1b[0m\r\n"))
		return
	}

	log.Printf("[ExecWebSocket] 使用命令: %v, ExecID: %s", cmd, execID)

	hr, err := h.service.ExecAttach(execID)
	if err != nil {
		log.Printf("[ExecWebSocket] 连接exec失败: %v", err)
		ws.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31m[连接终端失败: "+err.Error()+"]\x1b[0m\r\n"))
		return
	}
	defer hr.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 读取终端输出 -> WebSocket
	go func() {
		buf := make([]byte, 1024)
		for {
			select {
			case <-ctx.Done():
				return
			default:
				n, err := hr.Reader.Read(buf)
				if n > 0 {
					if writeErr := ws.WriteMessage(websocket.TextMessage, buf[:n]); writeErr != nil {
						log.Printf("[ExecWebSocket] 写入WebSocket失败: %v", writeErr)
						cancel()
						return
					}
				}
				if err != nil {
					if err != io.EOF {
						log.Printf("[ExecWebSocket] 读取终端错误: %v", err)
					}
					cancel()
					return
				}
			}
		}
	}()

	// WebSocket -> 终端输入
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			default:
				msgType, msg, err := ws.ReadMessage()
				if err != nil {
					if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
						log.Printf("[ExecWebSocket] WebSocket读取错误: %v", err)
					}
					cancel()
					return
				}
				if msgType == websocket.TextMessage {
					// 检查是否是resize消息
					var resizeMsg struct {
						Type string `json:"type"`
						Rows uint   `json:"rows"`
						Cols uint   `json:"cols"`
					}
					if err := json.Unmarshal(msg, &resizeMsg); err == nil && resizeMsg.Type == "resize" {
						_ = h.service.ExecResize(execID, resizeMsg.Rows, resizeMsg.Cols)
						continue
					}

					// 普通输入写入终端
					if _, err := hr.Conn.Write(msg); err != nil {
						log.Printf("[ExecWebSocket] 写入终端失败: %v", err)
						cancel()
						return
					}
				}
			}
		}
	}()

	// 等待上下文取消
	<-ctx.Done()
	log.Printf("[ExecWebSocket] 会话结束")
	ws.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31m[会话已结束]\x1b[0m\r\n"))
}

// UploadToContainer 上传文件到容器内
func (h *DockerHandler) UploadToContainer(c *gin.Context) {
	id := c.Param("id")
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未找到文件"})
		return
	}
	dstPath := c.PostForm("path")
	if dstPath == "" {
		dstPath = "/"
	}

	src, err := file.Open()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer src.Close()

	var buf bytes.Buffer
	io.Copy(&buf, src)

	err = h.service.CopyToContainer(id, dstPath, &buf, file.Filename)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "上传成功"})
}

func (h *DockerHandler) ListImages(c *gin.Context) {
	images, err := h.service.ListImages()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 添加镜像数量到响应头或单独接口
	c.Header("X-Image-Count", strconv.Itoa(len(images)))
	c.JSON(http.StatusOK, images)
}

func (h *DockerHandler) PullImage(c *gin.Context) {
	var req struct {
		Image string `json:"image" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	go h.service.PullImage(req.Image)
	c.JSON(http.StatusOK, gin.H{"message": "开始拉取镜像"})
}

func (h *DockerHandler) RemoveImage(c *gin.Context) {
	id := c.Param("id")
	inUse, _ := h.service.ImageInUse(id)
	if inUse {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该镜像正被容器使用，无法删除"})
		return
	}
	if err := h.service.RemoveImage(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "镜像已删除"})
}

// PullImageWebSocket 通过 WebSocket 推送拉取进度
func (h *DockerHandler) PullImageWebSocket(c *gin.Context) {
	imageName := c.Query("image")
	if imageName == "" {
		return
	}
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	reader, err := h.service.PullImageWithProgress(imageName)
	if err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte("Error: "+err.Error()))
		return
	}
	defer reader.Close()

	buf := make([]byte, 4096)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			ws.WriteMessage(websocket.TextMessage, buf[:n])
		}
		if err != nil {
			if err != io.EOF {
				ws.WriteMessage(websocket.TextMessage, []byte("\n--- 拉取出错 ---"))
			}
			break
		}
	}
}

// BuildImageWebSocket 通过WebSocket构建镜像并实时推送日志
func (h *DockerHandler) BuildImageWebSocket(c *gin.Context) {
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("[BuildImageWebSocket] 升级失败: %v", err)
		return
	}
	defer ws.Close()

	// 读取构建请求
	_, msg, err := ws.ReadMessage()
	if err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte("Error: 读取请求失败"))
		return
	}

	var req services.BuildImageRequest
	if err := json.Unmarshal(msg, &req); err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte("Error: 无效的JSON请求"))
		return
	}

	if req.Dockerfile == "" || req.Tag == "" {
		ws.WriteMessage(websocket.TextMessage, []byte("Error: Dockerfile内容和镜像标签不能为空"))
		return
	}

	log.Printf("[BuildImageWebSocket] 开始构建镜像: %s", req.Tag)

	// 创建日志通道
	logChan := make(chan string, 100)
	done := make(chan error, 1)

	// 在后台执行构建
	go h.service.BuildImageWithProgress(req, logChan, done)

	// 发送日志到WebSocket
	for logMsg := range logChan {
		if err := ws.WriteMessage(websocket.TextMessage, []byte(logMsg)); err != nil {
			log.Printf("[BuildImageWebSocket] 写入WebSocket失败: %v", err)
			break
		}
	}

	// 等待构建完成
	err = <-done
	if err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("\n--- 构建失败: %v ---\n", err)))
	} else {
		ws.WriteMessage(websocket.TextMessage, []byte("\n--- 构建成功 ---\n"))
	}

	time.Sleep(500 * time.Millisecond)
}

// GetBuildHistory 获取镜像构建历史
func (h *DockerHandler) GetBuildHistory(c *gin.Context) {
	history := services.GetBuildHistory()
	c.JSON(http.StatusOK, history)
}

// GetImageCount 获取镜像数量（供监控使用）
func (h *DockerHandler) GetImageCount(c *gin.Context) {
	count := h.service.GetImageCount()
	c.JSON(http.StatusOK, gin.H{"count": count})
}
