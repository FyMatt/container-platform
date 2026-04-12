package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"container-platform/services"

	"github.com/gin-gonic/gin"
)

type K8sHandler struct {
	service *services.K8sService
}

func NewK8sHandler() (*K8sHandler, error) {
	svc, err := services.NewK8sService()
	if err != nil {
		return nil, err
	}
	return &K8sHandler{service: svc}, nil
}

func timeAgo(t time.Time) string {
	duration := time.Since(t)
	if duration < time.Minute {
		return "刚刚"
	} else if duration < time.Hour {
		return fmt.Sprintf("%d分钟前", int(duration.Minutes()))
	} else if duration < 24*time.Hour {
		return fmt.Sprintf("%d小时前", int(duration.Hours()))
	}
	return fmt.Sprintf("%d天前", int(duration.Hours()/24))
}

func (h *K8sHandler) ListDeployments(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusOK, gin.H{"items": []interface{}{}, "note": "K8s服务未配置"})
		return
	}
	deployments, err := h.service.ListDeployments()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"items": []interface{}{}, "error": err.Error()})
		return
	}
	var enhanced []gin.H
	for _, d := range deployments.Items {
		item := gin.H{
			"name":           d.Name,
			"image":          d.Spec.Template.Spec.Containers[0].Image,
			"replicas":       *d.Spec.Replicas,
			"ready_replicas": d.Status.ReadyReplicas,
			"age":            timeAgo(d.CreationTimestamp.Time),
		}
		ports := []string{}
		for _, container := range d.Spec.Template.Spec.Containers {
			for _, p := range container.Ports {
				ports = append(ports, fmt.Sprintf("%d/%s", p.ContainerPort, p.Protocol))
			}
		}
		item["ports"] = ports
		enhanced = append(enhanced, item)
	}
	c.JSON(http.StatusOK, gin.H{"items": enhanced, "total": len(enhanced)})
}

// GetDeploymentDetail 获取Deployment详细信息
func (h *K8sHandler) GetDeploymentDetail(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	name := c.Param("name")
	detail, err := h.service.GetDeploymentDetail(name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, detail)
}

// UpdateDeployment 更新Deployment配置（支持滚动更新挂载卷）
func (h *K8sHandler) UpdateDeployment(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	name := c.Param("name")

	var req services.UpdateDeploymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := h.service.PatchDeploymentVolumes(name, req.Volumes, req.EnvVars); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "Deployment配置已更新（滚动更新中）",
		"note":    "Pod将按滚动更新策略重启以应用新配置",
	})
}

// ListNodes 获取集群节点列表
func (h *K8sHandler) ListNodes(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	nodes, err := h.service.ListNodes()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, nodes)
}

// CreateDeployment 支持端口和卷挂载，并自动处理镜像拉取
func (h *K8sHandler) CreateDeployment(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	var req struct {
		Name     string                 `json:"name" binding:"required"`
		Image    string                 `json:"image" binding:"required"`
		Replicas int32                  `json:"replicas"`
		Ports    []services.PortMapping `json:"ports"`
		Volumes  []struct {
			HostPath  string `json:"host_path"`
			MountPath string `json:"mount_path"`
			ReadOnly  bool   `json:"read_only"`
			SubPath   string `json:"sub_path"`
		} `json:"volumes"`
		Env map[string]string `json:"env"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Replicas == 0 {
		req.Replicas = 1
	}

	// 确保镜像存在（本地拉取并加载到minikube）
	if err := h.service.EnsureImage(req.Image); err != nil {
		// 仅记录日志，不阻断流程，因为K8s可能会自动拉取
		fmt.Printf("确保镜像存在时出错（可忽略）: %v\n", err)
	}

	// 转换卷配置
	var volumes []services.VolumeMount
	for _, v := range req.Volumes {
		volumes = append(volumes, services.VolumeMount{
			HostPath:  v.HostPath,
			MountPath: v.MountPath,
			ReadOnly:  v.ReadOnly,
			SubPath:   v.SubPath,
		})
	}
	if err := h.service.CreateDeploymentWithPorts(req.Name, req.Image, req.Replicas, req.Ports, volumes, req.Env); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 为每个端口创建 Service（NodePort 类型）
	for _, p := range req.Ports {
		svcName := fmt.Sprintf("%s-%s", req.Name, p.Name)
		h.service.CreateService(svcName, p.ContainerPort, 0)
	}
	c.JSON(http.StatusOK, gin.H{"message": "Deployment创建成功"})
}

func (h *K8sHandler) ScaleDeployment(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	name := c.Param("name")
	var req struct {
		Replicas int32 `json:"replicas"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.service.ScaleDeployment(name, req.Replicas); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "扩缩容完成"})
}

func (h *K8sHandler) DeleteDeployment(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	name := c.Param("name")
	if err := h.service.DeleteApp(name); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "应用已删除"})
}

// ListPodsDetailed 获取详细的Pod列表
func (h *K8sHandler) ListPodsDetailed(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusOK, gin.H{"items": []interface{}{}})
		return
	}
	appName := c.Param("name")
	pods, err := h.service.ListPodsDetailed(appName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, pods)
}

func (h *K8sHandler) ListPods(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusOK, gin.H{"items": []interface{}{}})
		return
	}
	appName := c.Param("name")
	pods, err := h.service.GetPodsByApp(appName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var result []gin.H
	for _, pod := range pods.Items {
		restarts := int32(0)
		if len(pod.Status.ContainerStatuses) > 0 {
			restarts = pod.Status.ContainerStatuses[0].RestartCount
		}
		result = append(result, gin.H{
			"name":     pod.Name,
			"status":   string(pod.Status.Phase),
			"ip":       pod.Status.PodIP,
			"restarts": restarts,
			"age":      timeAgo(pod.CreationTimestamp.Time),
		})
	}
	c.JSON(http.StatusOK, result)
}

func (h *K8sHandler) GetPodLogs(c *gin.Context) {
	podName := c.Param("pod")
	tail, _ := strconv.ParseInt(c.DefaultQuery("tail", "100"), 10, 64)
	logs, err := h.service.GetPodLogs(podName, tail)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.String(http.StatusOK, logs)
}

// ExposeService 暴露服务，支持指定nodePort
func (h *K8sHandler) ExposeService(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	var req struct {
		Name     string `json:"name"`
		Port     int32  `json:"port"`
		NodePort int32  `json:"node_port"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误: " + err.Error()})
		return
	}
	if req.Name == "" || req.Port == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数 name/port"})
		return
	}

	actualNodePort, err := h.service.CreateOrUpdateService(req.Name, req.Port, req.NodePort)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	nodeIP, _ := h.service.GetNodeIP()
	address := fmt.Sprintf("http://%s:%d", nodeIP, actualNodePort)

	c.JSON(http.StatusOK, gin.H{
		"message":   "Service 暴露成功",
		"address":   address,
		"node_port": actualNodePort,
	})
}

func (h *K8sHandler) GetServiceAddress(c *gin.Context) {
	name := c.Param("name")
	nodeIP, err := h.service.GetNodeIP()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	nodePort, err := h.service.GetServiceNodePort(name)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"address": "", "error": "Service未找到"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"address":   fmt.Sprintf("http://%s:%d", nodeIP, nodePort),
		"node_ip":   nodeIP,
		"node_port": nodePort,
	})
}

// GetHostPathVolumes 获取所有HostPath卷（用于文件管理）
func (h *K8sHandler) GetHostPathVolumes(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}
	volumes, err := h.service.GetAllHostPathVolumes()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, volumes)
}

// GetK8sEvents 获取集群事件
func (h *K8sHandler) GetK8sEvents(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}

	namespace := c.DefaultQuery("namespace", "default")
	events, err := h.service.GetK8sEvents(namespace)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items": events,
		"count": len(events),
	})
}

// GetDeploymentEvents 获取特定Deployment相关的事件
func (h *K8sHandler) GetDeploymentEvents(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}

	name := c.Param("deployment")
	events, err := h.service.GetDeploymentEvents(name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"deployment": name,
		"items":      events,
		"count":      len(events),
	})
}

// GetNetworkTopology 获取网络拓扑
func (h *K8sHandler) GetNetworkTopology(c *gin.Context) {
	if !h.service.IsAvailable() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "K8s服务未连接"})
		return
	}

	topology, err := h.service.GetNetworkTopology()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, topology)
}
