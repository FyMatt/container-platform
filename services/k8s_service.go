package services

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/homedir"

	dockertypes "github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
)

type K8sService struct {
	clientset *kubernetes.Clientset
	ctx       context.Context
	available bool
	dockerCli *client.Client
}

type PortMapping struct {
	Name          string          `json:"name"`
	ContainerPort int32           `json:"container_port"`
	Protocol      corev1.Protocol `json:"protocol"`
}

// VolumeMountDetail 卷挂载详细信息
type VolumeMountDetail struct {
	VolumeName string `json:"volume_name"`
	HostPath   string `json:"host_path"`
	MountPath  string `json:"mount_path"`
	ReadOnly   bool   `json:"read_only"`
	SubPath    string `json:"sub_path"`
	VolumeType string `json:"volume_type"` // hostpath, pvc, configmap, secret, emptydir
}

// DeploymentDetail Deployment详细信息
type DeploymentDetail struct {
	Name           string              `json:"name"`
	Namespace      string              `json:"namespace"`
	Image          string              `json:"image"`
	Replicas       int32               `json:"replicas"`
	ReadyReplicas  int32               `json:"ready_replicas"`
	Strategy       string              `json:"strategy"`
	Volumes        []VolumeMountDetail `json:"volumes"`
	EnvVars        map[string]string   `json:"env_vars"`
	ResourceLimits struct {
		CPU    string `json:"cpu"`
		Memory string `json:"memory"`
	} `json:"resource_limits"`
	NodeSelector map[string]string `json:"node_selector"`
	Age          string            `json:"age"`
	CreationTime time.Time         `json:"creation_time"`
	Status       string            `json:"status"`
}

// PodInfo Pod详细信息
type PodInfo struct {
	Name       string            `json:"name"`
	Status     string            `json:"status"`
	Phase      string            `json:"phase"`
	NodeName   string            `json:"node_name"`
	HostIP     string            `json:"host_ip"`
	PodIP      string            `json:"pod_ip"`
	Restarts   int32             `json:"restarts"`
	Age        string            `json:"age"`
	Conditions []PodCondition    `json:"conditions"`
	Containers []ContainerStatus `json:"containers"`
}

type PodCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type ContainerStatus struct {
	Name         string `json:"name"`
	Ready        bool   `json:"ready"`
	RestartCount int32  `json:"restart_count"`
	State        string `json:"state"`
	Message      string `json:"message"`
}

// NodeInfo 节点信息
type NodeInfo struct {
	Name       string            `json:"name"`
	Status     string            `json:"status"`
	InternalIP string            `json:"internal_ip"`
	ExternalIP string            `json:"external_ip"`
	CPU        int64             `json:"cpu_capacity"`
	Memory     int64             `json:"memory_capacity"`
	Pods       int64             `json:"pod_count"`
	Labels     map[string]string `json:"labels"`
}

// UpdateDeploymentRequest 更新Deployment请求
type UpdateDeploymentRequest struct {
	Volumes []VolumeMountDetail `json:"volumes"`
	EnvVars map[string]string   `json:"env_vars"`
	// 可以扩展更多可更新字段
}

// EventInfo K8s事件信息
type EventInfo struct {
	Type      string `json:"type"`      // Normal, Warning
	Reason    string `json:"reason"`    // 原因
	Message   string `json:"message"`   // 消息
	Object    string `json:"object"`    // 关联对象
	Namespace string `json:"namespace"` // 命名空间
	Count     int32  `json:"count"`     // 发生次数
	FirstSeen string `json:"first_seen"`
	LastSeen  string `json:"last_seen"`
}

// NetworkTopology 网络拓扑信息
type NetworkTopology struct {
	Nodes    []TopologyNode    `json:"nodes"`
	Edges    []TopologyEdge    `json:"edges"`
	Services []TopologyService `json:"services"`
}

type TopologyNode struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`   // deployment, pod, service, node
	Status   string `json:"status"` // running, pending, failed
	IP       string `json:"ip"`
	NodeName string `json:"node_name"`
}

type TopologyEdge struct {
	Source string `json:"source"` // ID
	Target string `json:"target"` // ID
	Type   string `json:"type"`   // traffic, owns, exposes
}

type TopologyService struct {
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	ClusterIP  string            `json:"cluster_ip"`
	ExternalIP string            `json:"external_ip"`
	Ports      []TopologyPort    `json:"ports"`
	Selector   map[string]string `json:"selector"`
}

type TopologyPort struct {
	Port       int32 `json:"port"`
	TargetPort int32 `json:"target_port"`
	NodePort   int32 `json:"node_port"`
}

func NewK8sService() (*K8sService, error) {
	var kubeconfig string
	if home := homedir.HomeDir(); home != "" {
		kubeconfig = filepath.Join(home, ".kube", "config")
	}
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return &K8sService{available: false, ctx: context.Background()}, nil
	}
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return &K8sService{available: false, ctx: context.Background()}, nil
	}

	// 初始化docker客户端（用于镜像管理）
	dockerCli, _ := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())

	return &K8sService{
		clientset: clientset,
		ctx:       context.Background(),
		available: true,
		dockerCli: dockerCli,
	}, nil
}

func (k *K8sService) IsAvailable() bool { return k.available }

// EnsureImage 确保镜像存在：先检查本地，不存在则拉取，并尝试加载到minikube
func (k *K8sService) EnsureImage(imageName string) error {
	if k.dockerCli == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 1. 检查本地是否有镜像
	images, err := k.dockerCli.ImageList(ctx, dockertypes.ImageListOptions{})
	if err != nil {
		return fmt.Errorf("获取镜像列表失败: %v", err)
	}

	imageExists := false
	for _, img := range images {
		for _, tag := range img.RepoTags {
			if tag == imageName || (tag == imageName+":latest" && !contains(imageName, ":")) {
				imageExists = true
				break
			}
		}
		if imageExists {
			break
		}
	}

	if !imageExists {
		// 本地没有，拉取镜像
		reader, err := k.dockerCli.ImagePull(ctx, imageName, dockertypes.ImagePullOptions{})
		if err != nil {
			return fmt.Errorf("拉取镜像失败: %v", err)
		}
		// 必须读取完数据，否则拉取不会完成
		io.Copy(io.Discard, reader)
		reader.Close()
		fmt.Printf("[K8s] 镜像 %s 拉取完成\n", imageName)
	} else {
		fmt.Printf("[K8s] 镜像 %s 已存在于本地\n", imageName)
	}

	// 2. 尝试加载到minikube（如果是minikube环境）
	// 使用后台进程执行，不阻塞主流程
	go func() {
		cmd := exec.Command("minikube", "image", "load", imageName)
		output, err := cmd.CombinedOutput()
		if err == nil {
			fmt.Printf("[K8s] 镜像 %s 已加载到minikube\n", imageName)
		} else {
			// 静默失败，可能不是minikube环境或minikube未启动
			_ = output
		}
	}()

	return nil
}

func contains(s, substr string) bool {
	return len(s) > 0 && len(substr) > 0 && (s == substr || len(s) > len(substr) && (s[:len(substr)] == substr || s[len(s)-len(substr):] == substr || findInString(s, substr)))
}

func findInString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

type VolumeMount struct {
	HostPath  string
	MountPath string
	ReadOnly  bool
	SubPath   string
}

// CreateDeploymentWithPorts 支持端口、卷挂载和环境变量，自动创建本地目录（使用相对路径）
func (k *K8sService) CreateDeploymentWithPorts(name, image string, replicas int32, ports []PortMapping, volumes []VolumeMount, envVars map[string]string) error {
	if !k.available {
		return fmt.Errorf("K8s服务未连接")
	}

	// 获取当前工作目录
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("获取工作目录失败: %v", err)
	}

	// 自动创建本地宿主机目录（支持相对路径自动转换）
	for i, vm := range volumes {
		hostPath := vm.HostPath

		// 如果是相对路径（不以 / 开头），转换为绝对路径：cwd/uploads/hostPath
		if !filepath.IsAbs(hostPath) {
			hostPath = filepath.Join(cwd, "uploads", hostPath)
			volumes[i].HostPath = hostPath // 更新回结构体，供后续使用
			log.Printf("[K8s] 相对路径转换为绝对路径: %s -> %s", vm.HostPath, hostPath)
		} else if strings.HasPrefix(hostPath, "/home/") && !strings.HasPrefix(hostPath, cwd) {
			// 如果是 /home/xxx/ 这种绝对路径，但不是当前工作目录，提取最后一级作为相对路径
			// 例如 /home/ubuntu/cloud-platform/uploads/nginx-web -> 转换为 cwd/uploads/nginx-web
			base := filepath.Base(hostPath)
			hostPath = filepath.Join(cwd, "uploads", base)
			volumes[i].HostPath = hostPath // 更新回结构体
			log.Printf("[K8s] 外部home路径转换为工作目录: %s -> %s", vm.HostPath, hostPath)
		}

		// 确保目录存在，如果不存在则创建（权限755，允许容器内非root用户读取）
		if err := os.MkdirAll(hostPath, 0755); err != nil {
			return fmt.Errorf("无法创建宿主机目录 %s: %v", hostPath, err)
		}

		// 确保目录权限正确（755 允许其他人读取，这是 Nginx 需要的）
		if err := os.Chmod(hostPath, 0755); err != nil {
			log.Printf("[K8s] 警告：无法设置目录权限 %s: %v", hostPath, err)
		} else {
			log.Printf("[K8s] 已创建/确认宿主机目录: %s (权限 755)", hostPath)
		}
	}

	containerPorts := []corev1.ContainerPort{}
	for _, p := range ports {
		containerPorts = append(containerPorts, corev1.ContainerPort{
			Name:          p.Name,
			ContainerPort: p.ContainerPort,
			Protocol:      p.Protocol,
		})
	}
	if len(containerPorts) == 0 {
		containerPorts = append(containerPorts, corev1.ContainerPort{Name: "http", ContainerPort: 80, Protocol: corev1.ProtocolTCP})
	}

	// 构建环境变量
	var env []corev1.EnvVar
	for k, v := range envVars {
		env = append(env, corev1.EnvVar{Name: k, Value: v})
	}

	// 构建卷（使用转换后的绝对路径）
	var k8sVolumes []corev1.Volume
	var k8sVolumeMounts []corev1.VolumeMount
	for i, vm := range volumes {
		volName := fmt.Sprintf("volume-%d", i)
		volType := corev1.HostPathDirectoryOrCreate
		k8sVolumes = append(k8sVolumes, corev1.Volume{
			Name: volName,
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{
					Path: vm.HostPath, // 现在这是绝对路径了
					Type: &volType,
				},
			},
		})
		mount := corev1.VolumeMount{
			Name:      volName,
			MountPath: vm.MountPath,
			ReadOnly:  vm.ReadOnly,
		}
		if vm.SubPath != "" {
			mount.SubPath = vm.SubPath
		}
		k8sVolumeMounts = append(k8sVolumeMounts, mount)
	}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"app": name}},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RollingUpdateDeploymentStrategyType,
				RollingUpdate: &appsv1.RollingUpdateDeployment{
					MaxSurge:       &intstr.IntOrString{Type: intstr.String, StrVal: "25%"},
					MaxUnavailable: &intstr.IntOrString{Type: intstr.String, StrVal: "25%"},
				},
			},
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:            name,
						Image:           image,
						Ports:           containerPorts,
						ImagePullPolicy: corev1.PullIfNotPresent,
						VolumeMounts:    k8sVolumeMounts,
						Env:             env,
					}},
					Volumes: k8sVolumes,
				},
			},
		},
	}
	_, err = k.clientset.AppsV1().Deployments("default").Create(k.ctx, deployment, metav1.CreateOptions{})
	return err
}

// GetDeploymentDetail 获取Deployment详细信息（包含挂载卷等）
func (k *K8sService) GetDeploymentDetail(name string) (*DeploymentDetail, error) {
	if !k.available {
		return nil, fmt.Errorf("K8s服务未连接")
	}

	deploy, err := k.clientset.AppsV1().Deployments("default").Get(k.ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	detail := &DeploymentDetail{
		Name:          deploy.Name,
		Namespace:     deploy.Namespace,
		Replicas:      *deploy.Spec.Replicas,
		ReadyReplicas: deploy.Status.ReadyReplicas,
		Strategy:      string(deploy.Spec.Strategy.Type),
		NodeSelector:  deploy.Spec.Template.Spec.NodeSelector,
		CreationTime:  deploy.CreationTimestamp.Time,
		Age:           timeAgo(deploy.CreationTimestamp.Time),
		Status:        "Unknown",
		EnvVars:       make(map[string]string),
		Volumes:       []VolumeMountDetail{},
	}

	// 状态判断
	if deploy.Status.ReadyReplicas == *deploy.Spec.Replicas {
		detail.Status = "Running"
	} else if deploy.Status.ReadyReplicas > 0 {
		detail.Status = "Partial"
	} else {
		detail.Status = "Pending"
	}

	// 获取容器信息（取第一个容器）
	if len(deploy.Spec.Template.Spec.Containers) > 0 {
		container := deploy.Spec.Template.Spec.Containers[0]
		detail.Image = container.Image

		// 资源限制
		if container.Resources.Limits != nil {
			if cpu, ok := container.Resources.Limits["cpu"]; ok {
				detail.ResourceLimits.CPU = cpu.String()
			}
			if mem, ok := container.Resources.Limits["memory"]; ok {
				detail.ResourceLimits.Memory = mem.String()
			}
		}

		// 环境变量
		for _, env := range container.Env {
			if env.Value != "" {
				detail.EnvVars[env.Name] = env.Value
			}
		}

		// 卷挂载映射
		volMap := make(map[string]string)
		volTypeMap := make(map[string]string)
		for _, vol := range deploy.Spec.Template.Spec.Volumes {
			volType := "unknown"
			source := ""
			if vol.HostPath != nil {
				volType = "hostpath"
				source = vol.HostPath.Path
			} else if vol.PersistentVolumeClaim != nil {
				volType = "pvc"
				source = vol.PersistentVolumeClaim.ClaimName
			} else if vol.ConfigMap != nil {
				volType = "configmap"
				source = vol.ConfigMap.Name
			} else if vol.Secret != nil {
				volType = "secret"
				source = vol.Secret.SecretName
			} else if vol.EmptyDir != nil {
				volType = "emptydir"
				source = "empty"
			}
			volMap[vol.Name] = source
			volTypeMap[vol.Name] = volType
		}

		// 匹配VolumeMounts
		for _, mount := range container.VolumeMounts {
			volDetail := VolumeMountDetail{
				VolumeName: mount.Name,
				MountPath:  mount.MountPath,
				ReadOnly:   mount.ReadOnly,
				SubPath:    mount.SubPath,
			}
			if source, ok := volMap[mount.Name]; ok {
				volDetail.HostPath = source
			}
			if vtype, ok := volTypeMap[mount.Name]; ok {
				volDetail.VolumeType = vtype
			}
			detail.Volumes = append(detail.Volumes, volDetail)
		}
	}

	return detail, nil
}

// PatchDeploymentVolumes 滚动更新Deployment的挂载卷配置（支持相对路径）
func (k *K8sService) PatchDeploymentVolumes(name string, volumes []VolumeMountDetail, envVars map[string]string) error {
	if !k.available {
		return fmt.Errorf("K8s服务未连接")
	}

	// 获取当前工作目录（用于相对路径转换）
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("获取工作目录失败: %v", err)
	}

	// 获取当前Deployment
	deploy, err := k.clientset.AppsV1().Deployments("default").Get(k.ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}

	// 确保至少有一个容器
	if len(deploy.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("Deployment中没有容器")
	}

	// 构建新的卷和挂载（处理相对路径）
	var newVolumes []corev1.Volume
	var newMounts []corev1.VolumeMount

	for i, vol := range volumes {
		volName := fmt.Sprintf("patched-volume-%d", i)
		if vol.VolumeName != "" {
			volName = vol.VolumeName
		}

		// 处理路径转换（相对路径 -> 绝对路径）
		hostPath := vol.HostPath
		if !filepath.IsAbs(hostPath) {
			hostPath = filepath.Join(cwd, "uploads", hostPath)
			log.Printf("[K8s] Patch: 相对路径转换: %s -> %s", vol.HostPath, hostPath)
		}

		// 自动创建宿主机目录
		if hostPath != "" && (vol.VolumeType == "" || vol.VolumeType == "hostpath") {
			if err := os.MkdirAll(hostPath, 0755); err != nil {
				return fmt.Errorf("创建宿主机目录 %s 失败: %v", hostPath, err)
			}
			_ = os.Chmod(hostPath, 0755) // 确保权限
		}

		// 根据类型创建卷
		var volume corev1.Volume
		switch vol.VolumeType {
		case "pvc":
			volume = corev1.Volume{
				Name: volName,
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
						ClaimName: hostPath, // 对于PVC，HostPath字段实际存储的是ClaimName
					},
				},
			}
		case "configmap":
			volume = corev1.Volume{
				Name: volName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: hostPath,
						},
					},
				},
			}
		case "secret":
			volume = corev1.Volume{
				Name: volName,
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: hostPath,
					},
				},
			}
		case "emptydir":
			volume = corev1.Volume{
				Name: volName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			}
		default: // hostpath
			hostPathType := corev1.HostPathDirectoryOrCreate
			volume = corev1.Volume{
				Name: volName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: hostPath,
						Type: &hostPathType,
					},
				},
			}
		}

		newVolumes = append(newVolumes, volume)

		mount := corev1.VolumeMount{
			Name:      volName,
			MountPath: vol.MountPath,
			ReadOnly:  vol.ReadOnly,
		}
		if vol.SubPath != "" {
			mount.SubPath = vol.SubPath
		}
		newMounts = append(newMounts, mount)
	}

	// 更新Deployment
	deploy.Spec.Template.Spec.Volumes = newVolumes
	container := &deploy.Spec.Template.Spec.Containers[0]
	container.VolumeMounts = newMounts

	// 更新环境变量（完全替换）
	if envVars != nil {
		var newEnv []corev1.EnvVar
		for k, v := range envVars {
			newEnv = append(newEnv, corev1.EnvVar{Name: k, Value: v})
		}
		container.Env = newEnv
	}

	// 使用Update进行滚动更新
	_, err = k.clientset.AppsV1().Deployments("default").Update(k.ctx, deploy, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新Deployment失败: %v", err)
	}

	return nil
}

// ListPodsDetailed 获取详细的Pod列表
func (k *K8sService) ListPodsDetailed(appName string) ([]PodInfo, error) {
	if !k.available {
		return nil, fmt.Errorf("K8s服务未连接")
	}

	labelSelector := fmt.Sprintf("app=%s", appName)
	pods, err := k.clientset.CoreV1().Pods("default").List(k.ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, err
	}

	var result []PodInfo
	for _, pod := range pods.Items {
		info := PodInfo{
			Name:     pod.Name,
			Phase:    string(pod.Status.Phase),
			NodeName: pod.Spec.NodeName,
			HostIP:   pod.Status.HostIP,
			PodIP:    pod.Status.PodIP,
			Age:      timeAgo(pod.CreationTimestamp.Time),
		}

		// 重启次数
		for _, cs := range pod.Status.ContainerStatuses {
			info.Restarts += cs.RestartCount
			cStatus := ContainerStatus{
				Name:         cs.Name,
				Ready:        cs.Ready,
				RestartCount: cs.RestartCount,
			}

			// 容器状态
			if cs.State.Running != nil {
				cStatus.State = "Running"
			} else if cs.State.Waiting != nil {
				cStatus.State = "Waiting"
				cStatus.Message = cs.State.Waiting.Reason
			} else if cs.State.Terminated != nil {
				cStatus.State = "Terminated"
				cStatus.Message = cs.State.Terminated.Reason
			}

			info.Containers = append(info.Containers, cStatus)
			if cs.Ready {
				info.Status = "Running"
			}
		}

		// 条件
		for _, cond := range pod.Status.Conditions {
			info.Conditions = append(info.Conditions, PodCondition{
				Type:   string(cond.Type),
				Status: string(cond.Status),
				Reason: cond.Reason,
			})
		}

		result = append(result, info)
	}

	return result, nil
}

// ListNodes 获取集群节点列表
func (k *K8sService) ListNodes() ([]NodeInfo, error) {
	if !k.available {
		return nil, fmt.Errorf("K8s服务未连接")
	}

	nodes, err := k.clientset.CoreV1().Nodes().List(k.ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	var result []NodeInfo
	for _, node := range nodes.Items {
		info := NodeInfo{
			Name:   node.Name,
			Status: "Unknown",
			Labels: node.Labels,
		}

		// 节点状态
		for _, cond := range node.Status.Conditions {
			if cond.Type == corev1.NodeReady {
				if cond.Status == corev1.ConditionTrue {
					info.Status = "Ready"
				} else {
					info.Status = "NotReady"
				}
			}
		}

		// 地址
		for _, addr := range node.Status.Addresses {
			if addr.Type == corev1.NodeInternalIP {
				info.InternalIP = addr.Address
			} else if addr.Type == corev1.NodeExternalIP {
				info.ExternalIP = addr.Address
			}
		}

		// 容量
		info.CPU = node.Status.Capacity.Cpu().Value()
		info.Memory = node.Status.Capacity.Memory().Value() / 1024 / 1024 // MB

		// Pod数量（需要统计）
		pods, err := k.clientset.CoreV1().Pods("").List(k.ctx, metav1.ListOptions{
			FieldSelector: fmt.Sprintf("spec.nodeName=%s", node.Name),
		})
		if err == nil {
			info.Pods = int64(len(pods.Items))
		}

		result = append(result, info)
	}

	return result, nil
}

// GetAllHostPathVolumes 获取所有HostPath类型的挂载卷（用于文件管理）
func (k *K8sService) GetAllHostPathVolumes() (map[string]string, error) {
	if !k.available {
		return nil, fmt.Errorf("K8s服务未连接")
	}

	volumes := make(map[string]string) // name -> hostPath

	// 获取所有Deployment
	deployments, err := k.clientset.AppsV1().Deployments("default").List(k.ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	for _, deploy := range deployments.Items {
		for _, vol := range deploy.Spec.Template.Spec.Volumes {
			if vol.HostPath != nil && vol.HostPath.Path != "" {
				// 使用格式：deploymentName/volumeName -> path
				key := fmt.Sprintf("%s/%s", deploy.Name, vol.Name)
				volumes[key] = vol.HostPath.Path
			}
		}
	}

	// 也可以获取StatefulSet, DaemonSet等，这里简化处理
	return volumes, nil
}

// GetK8sEvents 获取集群事件
func (k *K8sService) GetK8sEvents(namespace string) ([]EventInfo, error) {
	if !k.available {
		return nil, fmt.Errorf("K8s服务未连接")
	}

	if namespace == "" {
		namespace = "default"
	}

	events, err := k.clientset.CoreV1().Events(namespace).List(k.ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	var result []EventInfo
	for _, e := range events.Items {
		info := EventInfo{
			Type:      e.Type,
			Reason:    e.Reason,
			Message:   e.Message,
			Object:    fmt.Sprintf("%s/%s", e.InvolvedObject.Kind, e.InvolvedObject.Name),
			Namespace: e.Namespace,
			Count:     e.Count,
		}
		if e.FirstTimestamp.Time.IsZero() {
			info.FirstSeen = "Unknown"
		} else {
			info.FirstSeen = timeAgo(e.FirstTimestamp.Time)
		}
		if e.LastTimestamp.Time.IsZero() {
			info.LastSeen = "Unknown"
		} else {
			info.LastSeen = timeAgo(e.LastTimestamp.Time)
		}
		result = append(result, info)
	}

	return result, nil
}

// GetDeploymentEvents 获取特定Deployment相关的事件
func (k *K8sService) GetDeploymentEvents(deploymentName string) ([]EventInfo, error) {
	if !k.available {
		return nil, fmt.Errorf("K8s服务未连接")
	}

	fieldSelector := fmt.Sprintf("involvedObject.name=%s,involvedObject.kind=Deployment", deploymentName)
	events, err := k.clientset.CoreV1().Events("default").List(k.ctx, metav1.ListOptions{
		FieldSelector: fieldSelector,
	})
	if err != nil {
		return nil, err
	}

	var result []EventInfo
	for _, e := range events.Items {
		info := EventInfo{
			Type:      e.Type,
			Reason:    e.Reason,
			Message:   e.Message,
			Object:    fmt.Sprintf("%s/%s", e.InvolvedObject.Kind, e.InvolvedObject.Name),
			Namespace: e.Namespace,
			Count:     e.Count,
		}
		if e.FirstTimestamp.Time.IsZero() {
			info.FirstSeen = "Unknown"
		} else {
			info.FirstSeen = timeAgo(e.FirstTimestamp.Time)
		}
		if e.LastTimestamp.Time.IsZero() {
			info.LastSeen = "Unknown"
		} else {
			info.LastSeen = timeAgo(e.LastTimestamp.Time)
		}
		result = append(result, info)
	}

	return result, nil
}

// GetNetworkTopology 获取网络拓扑
func (k *K8sService) GetNetworkTopology() (*NetworkTopology, error) {
	if !k.available {
		return nil, fmt.Errorf("K8s服务未连接")
	}

	topology := &NetworkTopology{
		Nodes:    []TopologyNode{},
		Edges:    []TopologyEdge{},
		Services: []TopologyService{},
	}

	// 获取所有节点
	nodes, err := k.clientset.CoreV1().Nodes().List(k.ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, node := range nodes.Items {
		status := "Unknown"
		for _, cond := range node.Status.Conditions {
			if cond.Type == corev1.NodeReady {
				if cond.Status == corev1.ConditionTrue {
					status = "Ready"
				} else {
					status = "NotReady"
				}
			}
		}
		topology.Nodes = append(topology.Nodes, TopologyNode{
			ID:     node.Name,
			Name:   node.Name,
			Type:   "node",
			Status: status,
		})
	}

	// 获取所有Deployment和Pod
	deployments, err := k.clientset.AppsV1().Deployments("default").List(k.ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	for _, deploy := range deployments.Items {
		// 添加Deployment节点
		deployNode := TopologyNode{
			ID:   fmt.Sprintf("deploy-%s", deploy.Name),
			Name: deploy.Name,
			Type: "deployment",
		}
		if deploy.Status.ReadyReplicas == *deploy.Spec.Replicas {
			deployNode.Status = "running"
		} else if deploy.Status.ReadyReplicas > 0 {
			deployNode.Status = "partial"
		} else {
			deployNode.Status = "pending"
		}
		topology.Nodes = append(topology.Nodes, deployNode)

		// 获取关联的Pods
		pods, err := k.clientset.CoreV1().Pods("default").List(k.ctx, metav1.ListOptions{
			LabelSelector: fmt.Sprintf("app=%s", deploy.Name),
		})
		if err == nil {
			for _, pod := range pods.Items {
				podNode := TopologyNode{
					ID:       pod.Name,
					Name:     pod.Name,
					Type:     "pod",
					IP:       pod.Status.PodIP,
					NodeName: pod.Spec.NodeName,
				}
				if pod.Status.Phase == corev1.PodRunning {
					podNode.Status = "running"
				} else if pod.Status.Phase == corev1.PodPending {
					podNode.Status = "pending"
				} else {
					podNode.Status = "failed"
				}
				topology.Nodes = append(topology.Nodes, podNode)

				// Deployment -> Pod 关系
				topology.Edges = append(topology.Edges, TopologyEdge{
					Source: deployNode.ID,
					Target: pod.Name,
					Type:   "owns",
				})

				// Pod -> Node 关系
				if pod.Spec.NodeName != "" {
					topology.Edges = append(topology.Edges, TopologyEdge{
						Source: pod.Name,
						Target: pod.Spec.NodeName,
						Type:   "runs_on",
					})
				}
			}
		}
	}

	// 获取所有Services
	services, err := k.clientset.CoreV1().Services("default").List(k.ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	for _, svc := range services.Items {
		topoSvc := TopologyService{
			Name:      svc.Name,
			Type:      string(svc.Spec.Type),
			ClusterIP: svc.Spec.ClusterIP,
			Selector:  svc.Spec.Selector,
		}

		// 提取端口信息
		for _, port := range svc.Spec.Ports {
			topoSvc.Ports = append(topoSvc.Ports, TopologyPort{
				Port:       port.Port,
				TargetPort: port.TargetPort.IntVal,
				NodePort:   port.NodePort,
			})
		}

		// 获取ExternalIP（如果是LoadBalancer）
		if len(svc.Status.LoadBalancer.Ingress) > 0 {
			topoSvc.ExternalIP = svc.Status.LoadBalancer.Ingress[0].IP
		}

		topology.Services = append(topology.Services, topoSvc)

		// Service到Pod的连接
		if len(svc.Spec.Selector) > 0 {
			// 查找匹配的Pods
			pods, err := k.clientset.CoreV1().Pods("default").List(k.ctx, metav1.ListOptions{
				LabelSelector: metav1.FormatLabelSelector(&metav1.LabelSelector{MatchLabels: svc.Spec.Selector}),
			})
			if err == nil {
				for _, pod := range pods.Items {
					topology.Edges = append(topology.Edges, TopologyEdge{
						Source: fmt.Sprintf("service-%s", svc.Name),
						Target: pod.Name,
						Type:   "exposes",
					})
				}
			}
		}
	}

	return topology, nil
}

func (k *K8sService) CreateService(name string, port, nodePort int32) error {
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeNodePort,
			Selector: map[string]string{"app": name},
			Ports: []corev1.ServicePort{{
				Port:       port,
				TargetPort: intstr.FromInt(int(port)),
				NodePort:   nodePort,
			}},
		},
	}
	_, err := k.clientset.CoreV1().Services("default").Create(k.ctx, service, metav1.CreateOptions{})
	return err
}

func (k *K8sService) CreateOrUpdateService(name string, port, nodePort int32) (int32, error) {
	if !k.available {
		return 0, fmt.Errorf("K8s服务未连接")
	}
	svcClient := k.clientset.CoreV1().Services("default")

	_, err := svcClient.Get(k.ctx, name, metav1.GetOptions{})
	if err == nil {
		err = svcClient.Delete(k.ctx, name, metav1.DeleteOptions{})
		if err != nil && !k8serrors.IsNotFound(err) {
			return 0, fmt.Errorf("删除旧Service失败: %v", err)
		}
	}

	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeNodePort,
			Selector: map[string]string{"app": name},
			Ports: []corev1.ServicePort{{
				Port:       port,
				TargetPort: intstr.FromInt(int(port)),
				NodePort:   nodePort,
			}},
		},
	}
	svc, err := svcClient.Create(k.ctx, service, metav1.CreateOptions{})
	if err != nil {
		return 0, fmt.Errorf("创建Service失败: %v", err)
	}
	actualNodePort := svc.Spec.Ports[0].NodePort
	if nodePort != 0 && actualNodePort != nodePort {
		svcClient.Delete(k.ctx, name, metav1.DeleteOptions{})
		return 0, fmt.Errorf("指定的NodePort %d 不可用（可能被占用或超出范围），已自动分配 %d，请重试或使用其他端口", nodePort, actualNodePort)
	}
	return actualNodePort, nil
}

func (k *K8sService) ListDeployments() (*appsv1.DeploymentList, error) {
	if !k.available {
		return &appsv1.DeploymentList{}, nil
	}
	return k.clientset.AppsV1().Deployments("default").List(k.ctx, metav1.ListOptions{})
}

func (k *K8sService) ScaleDeployment(name string, replicas int32) error {
	deployment, err := k.clientset.AppsV1().Deployments("default").Get(k.ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	deployment.Spec.Replicas = &replicas
	_, err = k.clientset.AppsV1().Deployments("default").Update(k.ctx, deployment, metav1.UpdateOptions{})
	return err
}

func (k *K8sService) DeleteApp(name string) error {
	_ = k.clientset.CoreV1().Services("default").Delete(k.ctx, name, metav1.DeleteOptions{})
	return k.clientset.AppsV1().Deployments("default").Delete(k.ctx, name, metav1.DeleteOptions{})
}

func (k *K8sService) GetPodsByApp(appName string) (*corev1.PodList, error) {
	labelSelector := fmt.Sprintf("app=%s", appName)
	return k.clientset.CoreV1().Pods("default").List(k.ctx, metav1.ListOptions{LabelSelector: labelSelector})
}

func (k *K8sService) GetPodLogs(podName string, tailLines int64) (string, error) {
	req := k.clientset.CoreV1().Pods("default").GetLogs(podName, &corev1.PodLogOptions{TailLines: &tailLines})
	podLogs, err := req.Stream(k.ctx)
	if err != nil {
		return "", err
	}
	defer podLogs.Close()
	buf := new(bytes.Buffer)
	_, err = io.Copy(buf, podLogs)
	return buf.String(), err
}

func (k *K8sService) GetNodeIP() (string, error) {
	nodes, err := k.clientset.CoreV1().Nodes().List(k.ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	if len(nodes.Items) == 0 {
		return "", fmt.Errorf("no nodes found")
	}
	for _, addr := range nodes.Items[0].Status.Addresses {
		if addr.Type == corev1.NodeInternalIP {
			return addr.Address, nil
		}
	}
	return "", fmt.Errorf("no internal IP")
}

func (k *K8sService) GetServiceNodePort(name string) (int32, error) {
	svc, err := k.clientset.CoreV1().Services("default").Get(k.ctx, name, metav1.GetOptions{})
	if err != nil {
		return 0, err
	}
	if len(svc.Spec.Ports) > 0 {
		return svc.Spec.Ports[0].NodePort, nil
	}
	return 0, fmt.Errorf("no ports")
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
