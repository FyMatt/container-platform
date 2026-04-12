package services

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/jsonmessage"
)

type DockerService struct {
	cli *client.Client
	ctx context.Context
}

// BuildRecord 构建历史记录
type BuildRecord struct {
	ID        string    `json:"id"`
	ImageName string    `json:"image_name"`
	Status    string    `json:"status"` // success, failed, building
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
	Log       string    `json:"log"`
	ErrorMsg  string    `json:"error_msg,omitempty"`
}

var (
	buildHistory []BuildRecord
	buildMutex   sync.RWMutex
)

func NewDockerService() (*DockerService, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &DockerService{
		cli: cli,
		ctx: context.Background(),
	}, nil
}

func (d *DockerService) ListImages() ([]types.ImageSummary, error) {
	return d.cli.ImageList(d.ctx, types.ImageListOptions{})
}

func (d *DockerService) PullImage(imageName string) error {
	reader, err := d.cli.ImagePull(d.ctx, imageName, types.ImagePullOptions{})
	if err != nil {
		return err
	}
	defer reader.Close()
	_, _ = io.Copy(io.Discard, reader)
	return nil
}

func (d *DockerService) RemoveImage(imageID string) error {
	_, err := d.cli.ImageRemove(d.ctx, imageID, types.ImageRemoveOptions{Force: false})
	return err
}

func (d *DockerService) ImageInUse(imageID string) (bool, error) {
	containers, err := d.cli.ContainerList(d.ctx, types.ContainerListOptions{All: true})
	if err != nil {
		return false, err
	}
	for _, c := range containers {
		if c.ImageID == imageID {
			return true, nil
		}
	}
	return false, nil
}

func (d *DockerService) ListContainers(all bool) ([]types.Container, error) {
	return d.cli.ContainerList(d.ctx, types.ContainerListOptions{All: all})
}

// InspectContainer 获取容器详细信息
func (d *DockerService) InspectContainer(containerID string) (types.ContainerJSON, error) {
	return d.cli.ContainerInspect(d.ctx, containerID)
}

// GetContainerStats 获取容器实时资源统计
func (d *DockerService) GetContainerStats(containerID string) (*types.StatsJSON, error) {
	stats, err := d.cli.ContainerStats(d.ctx, containerID, false)
	if err != nil {
		return nil, err
	}
	defer stats.Body.Close()

	var statsJSON types.StatsJSON
	decoder := json.NewDecoder(stats.Body)
	if err := decoder.Decode(&statsJSON); err != nil {
		return nil, err
	}

	return &statsJSON, nil
}

// GetContainerTop 获取容器内进程（top命令）
// 返回类型使用 container.ContainerTopOKBody
func (d *DockerService) GetContainerTop(containerID string) (container.ContainerTopOKBody, error) {
	return d.cli.ContainerTop(d.ctx, containerID, []string{"-aux"})
}

func (d *DockerService) CreateContainer(config *container.Config, hostConfig *container.HostConfig, name string) (string, error) {
	resp, err := d.cli.ContainerCreate(d.ctx, config, hostConfig, nil, nil, name)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (d *DockerService) StartContainer(containerID string) error {
	return d.cli.ContainerStart(d.ctx, containerID, types.ContainerStartOptions{})
}

func (d *DockerService) StopContainer(containerID string) error {
	timeout := 10
	return d.cli.ContainerStop(d.ctx, containerID, container.StopOptions{Timeout: &timeout})
}

func (d *DockerService) RestartContainer(containerID string) error {
	timeout := 10
	return d.cli.ContainerRestart(d.ctx, containerID, container.StopOptions{Timeout: &timeout})
}

func (d *DockerService) RemoveContainer(containerID string) error {
	return d.cli.ContainerRemove(d.ctx, containerID, types.ContainerRemoveOptions{Force: true})
}

func (d *DockerService) GetLogs(containerID string, tail int) (string, error) {
	options := types.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       strconv.Itoa(tail),
		Timestamps: true,
	}
	return d.GetLogsWithOptions(containerID, options)
}

// GetLogsWithOptions 获取日志（支持更多选项）
func (d *DockerService) GetLogsWithOptions(containerID string, options types.ContainerLogsOptions) (string, error) {
	reader, err := d.cli.ContainerLogs(d.ctx, containerID, options)
	if err != nil {
		return "", err
	}
	defer reader.Close()

	buf := new(strings.Builder)
	_, err = io.Copy(buf, reader)
	return buf.String(), err
}

// GetLogsStream 获取日志流（用于WebSocket）
func (d *DockerService) GetLogsStream(containerID string, tail int, follow bool) (io.ReadCloser, error) {
	options := types.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       strconv.Itoa(tail),
		Follow:     follow,
		Timestamps: true,
	}
	return d.cli.ContainerLogs(d.ctx, containerID, options)
}

// GetLogsStreamWithOptions 获取日志流（支持更多选项）
func (d *DockerService) GetLogsStreamWithOptions(containerID string, options types.ContainerLogsOptions) (io.ReadCloser, error) {
	return d.cli.ContainerLogs(d.ctx, containerID, options)
}

func (d *DockerService) ExecCreate(containerID string, cmd []string) (string, error) {
	execConfig := types.ExecConfig{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
		Cmd:          cmd,
	}
	execResp, err := d.cli.ContainerExecCreate(d.ctx, containerID, execConfig)
	if err != nil {
		return "", err
	}
	return execResp.ID, nil
}

func (d *DockerService) ExecAttach(execID string) (types.HijackedResponse, error) {
	return d.cli.ContainerExecAttach(d.ctx, execID, types.ExecStartCheck{Tty: true})
}

// CopyToContainer 上传文件到容器
func (d *DockerService) CopyToContainer(containerID, dstPath string, content io.Reader, fileName string) error {
	// 创建tar归档
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	// 读取内容
	contentBytes, err := io.ReadAll(content)
	if err != nil {
		return err
	}

	hdr := &tar.Header{
		Name: fileName,
		Mode: 0644,
		Size: int64(len(contentBytes)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := tw.Write(contentBytes); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}

	return d.cli.CopyToContainer(d.ctx, containerID, dstPath, &buf, types.CopyToContainerOptions{})
}

// ExecResize 调整exec会话的终端大小
func (d *DockerService) ExecResize(execID string, rows, cols uint) error {
	return d.cli.ContainerExecResize(d.ctx, execID, types.ResizeOptions{
		Height: rows,
		Width:  cols,
	})
}

// PullImageWithProgress 返回一个 io.ReadCloser 用于读取拉取进度 JSON 流
func (d *DockerService) PullImageWithProgress(imageName string) (io.ReadCloser, error) {
	return d.cli.ImagePull(d.ctx, imageName, types.ImagePullOptions{})
}

// BuildImageRequest 构建镜像请求参数
type BuildImageRequest struct {
	// FromImage  string            `json:"from_image"` // 基础镜像
	Dockerfile string            `json:"dockerfile"` // Dockerfile内容
	Tag        string            `json:"tag"`        // 新镜像标签
	BuildArgs  map[string]string `json:"build_args"` // 构建参数
	NoCache    bool              `json:"no_cache"`   // 不使用缓存
}

// BuildImageWithProgress 构建镜像并返回实时日志流
func (d *DockerService) BuildImageWithProgress(req BuildImageRequest, logChan chan<- string, done chan<- error) {
	defer close(logChan)

	// 记录构建开始
	buildID := fmt.Sprintf("build_%d", time.Now().Unix())
	record := BuildRecord{
		ID:        buildID,
		ImageName: req.Tag,
		Status:    "building",
		StartTime: time.Now(),
	}
	addBuildRecord(record)

	// 构建Dockerfile
	dockerfileContent := req.Dockerfile

	// 创建构建上下文（tar包）
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)

	// 添加Dockerfile
	hdr := &tar.Header{
		Name: "Dockerfile",
		Mode: 0644,
		Size: int64(len(dockerfileContent)),
	}
	tw.WriteHeader(hdr)
	tw.Write([]byte(dockerfileContent))
	tw.Close()

	// 构建选项
	buildOptions := types.ImageBuildOptions{
		Tags:       []string{req.Tag},
		NoCache:    req.NoCache,
		Remove:     true,
		PullParent: false,
	}

	if len(req.BuildArgs) > 0 {
		buildOptions.BuildArgs = make(map[string]*string)
		for k, v := range req.BuildArgs {
			val := v
			buildOptions.BuildArgs[k] = &val
		}
	}

	// 执行构建
	resp, err := d.cli.ImageBuild(d.ctx, &buf, buildOptions)
	if err != nil {
		logChan <- fmt.Sprintf("Error: %v\n", err)
		updateBuildRecord(buildID, "failed", "", err.Error())
		done <- err
		return
	}
	defer resp.Body.Close()

	// 解析构建输出
	var logBuilder strings.Builder
	decoder := json.NewDecoder(resp.Body)

	for {
		var message jsonmessage.JSONMessage
		if err := decoder.Decode(&message); err != nil {
			if err == io.EOF {
				break
			}
			logChan <- fmt.Sprintf("Parse error: %v\n", err)
			continue
		}

		if message.Stream != "" {
			logChan <- message.Stream
			logBuilder.WriteString(message.Stream)
		}
		if message.Error != nil {
			errMsg := fmt.Sprintf("Build error: %s\n", message.Error.Message)
			logChan <- errMsg
			updateBuildRecord(buildID, "failed", logBuilder.String(), message.Error.Message)
			done <- fmt.Errorf(message.Error.Message)
			return
		}
		// 修复：Progress 是 *JSONProgress 类型，需要检查 nil
		if message.Status != "" && message.Progress != nil {
			progressStr := message.Progress.String()
			if progressStr != "" {
				msg := fmt.Sprintf("%s: %s\n", message.Status, progressStr)
				logChan <- msg
			} else {
				msg := fmt.Sprintf("%s\n", message.Status)
				logChan <- msg
			}
		} else if message.Status != "" {
			msg := fmt.Sprintf("%s\n", message.Status)
			logChan <- msg
		}
	}

	// 构建成功
	updateBuildRecord(buildID, "success", logBuilder.String(), "")
	logChan <- "--- Build completed successfully ---\n"
	done <- nil
}

// addBuildRecord 添加构建记录
func addBuildRecord(record BuildRecord) {
	buildMutex.Lock()
	defer buildMutex.Unlock()

	buildHistory = append(buildHistory, record)
	// 只保留最近20条记录
	if len(buildHistory) > 20 {
		buildHistory = buildHistory[1:]
	}
}

// updateBuildRecord 更新构建记录
func updateBuildRecord(id, status, log, errMsg string) {
	buildMutex.Lock()
	defer buildMutex.Unlock()

	for i := range buildHistory {
		if buildHistory[i].ID == id {
			buildHistory[i].Status = status
			buildHistory[i].EndTime = time.Now()
			if log != "" {
				buildHistory[i].Log = log
			}
			if errMsg != "" {
				buildHistory[i].ErrorMsg = errMsg
			}
			break
		}
	}
}

// GetBuildHistory 获取构建历史
func GetBuildHistory() []BuildRecord {
	buildMutex.RLock()
	defer buildMutex.RUnlock()

	// 返回副本
	result := make([]BuildRecord, len(buildHistory))
	copy(result, buildHistory)
	return result
}

// GetImageCount 获取本地镜像数量
func (d *DockerService) GetImageCount() int {
	images, err := d.cli.ImageList(d.ctx, types.ImageListOptions{})
	if err != nil {
		return 0
	}
	return len(images)
}
