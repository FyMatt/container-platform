package services

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
)

// VolumeFileInfo 卷中的文件信息
type VolumeFileInfo struct {
	Name        string    `json:"name"`
	Path        string    `json:"path"`
	FullPath    string    `json:"full_path"`
	Size        int64     `json:"size"`
	IsDir       bool      `json:"is_dir"`
	ModTime     time.Time `json:"mod_time"`
	Permissions string    `json:"permissions"`
	VolumeName  string    `json:"volume_name"`
	VolumePath  string    `json:"volume_path"`
	Source      string    `json:"source"` // "k8s" 或 "docker" 或 "local"
}

// VolumeInfo 卷信息
type VolumeInfo struct {
	Name        string `json:"name"`
	HostPath    string `json:"host_path"`
	DisplayName string `json:"display_name"`
	Source      string `json:"source"` // "k8s" 或 "docker" 或 "local"
	Container   string `json:"container,omitempty"`
	MountPath   string `json:"mount_path,omitempty"`
	IsMinikube  bool   `json:"is_minikube,omitempty"` // 标记是否是 Minikube 环境
}

// FileService 文件服务
type FileService struct {
	k8sService    *K8sService
	dockerService *DockerService
	isMinikube    bool // 缓存是否 Minikube 环境
}

// NewFileService 创建文件服务实例
func NewFileService(k8s *K8sService, docker *DockerService) *FileService {
	fs := &FileService{
		k8sService:    k8s,
		dockerService: docker,
	}
	// 检测是否是 Minikube 环境
	fs.isMinikube = fs.detectMinikube()
	return fs
}

// detectMinikube 检测当前 K8s 是否是 Minikube
func (f *FileService) detectMinikube() bool {
	if f.k8sService == nil || !f.k8sService.IsAvailable() {
		return false
	}
	// 通过检查 node 名称是否包含 minikube
	nodes, err := f.k8sService.ListNodes()
	if err != nil {
		return false
	}
	for _, node := range nodes {
		if strings.Contains(strings.ToLower(node.Name), "minikube") {
			return true
		}
	}
	return false
}

// ListAllVolumes 列出所有可用的卷（K8s + Docker）
func (f *FileService) ListAllVolumes() ([]VolumeInfo, error) {
	var volumes []VolumeInfo
	seenPaths := make(map[string]bool) // 用于去重

	// 1. 获取 K8s HostPath 卷
	if f.k8sService != nil && f.k8sService.IsAvailable() {
		k8sVolumes, err := f.k8sService.GetAllHostPathVolumes()
		if err == nil {
			for name, path := range k8sVolumes {
				if !seenPaths[path] {
					seenPaths[path] = true
					volumes = append(volumes, VolumeInfo{
						Name:        name,
						HostPath:    path,
						DisplayName: fmt.Sprintf("[K8s] %s", name),
						Source:      "k8s",
						IsMinikube:  f.isMinikube, // 标记 Minikube 环境
					})
				}
			}
		}
	}

	// 2. 获取 Docker Bind Mounts（新增）
	if f.dockerService != nil {
		dockerVolumes, err := f.getDockerBindMounts()
		if err == nil {
			for _, vol := range dockerVolumes {
				if !seenPaths[vol.HostPath] {
					seenPaths[vol.HostPath] = true
					volumes = append(volumes, vol)
				}
			}
		}
	}

	// 3. 如果没有 K8s 和 Docker，返回默认 uploads 目录
	if len(volumes) == 0 {
		cwd, _ := os.Getwd()
		uploadsPath := filepath.Join(cwd, "uploads")
		volumes = append(volumes, VolumeInfo{
			Name:        "uploads",
			HostPath:    uploadsPath,
			DisplayName: "[本地] uploads",
			Source:      "local",
			IsMinikube:  false,
		})
	}

	return volumes, nil
}

// getDockerBindMounts 获取 Docker 容器的 Bind Mounts
func (f *FileService) getDockerBindMounts() ([]VolumeInfo, error) {
	ctx := context.Background()
	containers, err := f.dockerService.cli.ContainerList(ctx, types.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}

	var volumes []VolumeInfo
	for _, container := range containers {
		containerJSON, err := f.dockerService.cli.ContainerInspect(ctx, container.ID)
		if err != nil {
			continue
		}

		for _, mount := range containerJSON.Mounts {
			if mount.Type != "bind" {
				continue
			}

			volName := fmt.Sprintf("%s/%s",
				strings.TrimPrefix(container.Names[0], "/"),
				filepath.Base(mount.Destination),
			)

			volumes = append(volumes, VolumeInfo{
				Name:     volName,
				HostPath: mount.Source,
				DisplayName: fmt.Sprintf("[Docker] %s → %s",
					strings.TrimPrefix(container.Names[0], "/"),
					mount.Destination,
				),
				Source:     "docker",
				Container:  strings.TrimPrefix(container.Names[0], "/"),
				MountPath:  mount.Destination,
				IsMinikube: false, // Docker 卷一定不是 Minikube
			})
		}
	}

	return volumes, nil
}

// ListVolumeFiles 列出指定卷下的文件（支持 Minikube）
func (f *FileService) ListVolumeFiles(volumeName, subPath string) ([]VolumeFileInfo, error) {
	// 获取卷信息
	volumes, err := f.ListAllVolumes()
	if err != nil {
		return nil, err
	}

	var volume *VolumeInfo
	for _, v := range volumes {
		if v.Name == volumeName {
			volume = &v
			break
		}
	}

	if volume == nil {
		return nil, fmt.Errorf("卷 %s 不存在", volumeName)
	}

	// 根据来源选择操作方式
	if volume.Source == "k8s" && volume.IsMinikube {
		// K8s + Minikube：从 Minikube 虚拟机读取文件列表
		return f.listMinikubeFiles(volume.HostPath, subPath, volumeName)
	}

	// Docker 或本地：直接读取本机文件
	return f.listLocalFiles(volume.HostPath, subPath, volumeName, volume.Source)
}

// listLocalFiles 读取本机文件列表（Docker/本地）
func (f *FileService) listLocalFiles(hostPath, subPath, volumeName, source string) ([]VolumeFileInfo, error) {
	targetPath := filepath.Join(hostPath, subPath)
	targetPath = filepath.Clean(targetPath)

	// 安全检查
	if !strings.HasPrefix(targetPath, hostPath) {
		return nil, fmt.Errorf("非法路径：超出卷范围")
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		return nil, fmt.Errorf("路径不存在: %v", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("路径不是目录")
	}

	var files []VolumeFileInfo
	err = filepath.Walk(targetPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}

		relPath, _ := filepath.Rel(targetPath, path)
		if relPath == "." {
			if path == targetPath {
				return nil
			}
			relPath = ""
		}

		if filepath.Dir(path) == targetPath || (subPath == "" && path == targetPath) {
			if path != targetPath {
				perm := info.Mode().String()
				files = append(files, VolumeFileInfo{
					Name:        info.Name(),
					Path:        relPath,
					FullPath:    path,
					Size:        info.Size(),
					IsDir:       info.IsDir(),
					ModTime:     info.ModTime(),
					Permissions: perm,
					VolumeName:  volumeName,
					VolumePath:  hostPath,
					Source:      source,
				})
			}
		}

		if info.IsDir() && path != targetPath {
			return filepath.SkipDir
		}

		return nil
	})

	return files, err
}

// listMinikubeFiles 从 Minikube 虚拟机读取文件列表
func (f *FileService) listMinikubeFiles(hostPath, subPath, volumeName string) ([]VolumeFileInfo, error) {
	targetPath := filepath.Join(hostPath, subPath)

	// 使用 minikube ssh 执行 ls 命令
	cmd := exec.Command("minikube", "ssh", "--",
		fmt.Sprintf("ls -la %s 2>/dev/null || echo 'ERROR'", targetPath))
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("无法访问 Minikube 路径: %v", err)
	}

	outputStr := string(output)
	if strings.Contains(outputStr, "ERROR") || strings.Contains(outputStr, "No such file") {
		// 目录不存在，返回空列表（不是错误，可能是还没上传文件）
		return []VolumeFileInfo{}, nil
	}

	// 解析 ls -la 输出
	var files []VolumeFileInfo
	lines := strings.Split(outputStr, "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		// 跳过 . 和 ..
		name := fields[8]
		if name == "." || name == ".." {
			continue
		}

		isDir := fields[0][0] == 'd'
		size := int64(0)
		if !isDir {
			size = parseInt64(fields[4])
		}

		files = append(files, VolumeFileInfo{
			Name:        name,
			Path:        name,
			FullPath:    filepath.Join(targetPath, name),
			Size:        size,
			IsDir:       isDir,
			ModTime:     time.Now(), // Minikube 不返回精确时间，简化处理
			Permissions: fields[0],
			VolumeName:  volumeName,
			VolumePath:  hostPath,
			Source:      "k8s",
		})
	}

	return files, nil
}

// UploadToVolume 上传文件到指定卷（支持 Minikube 自动同步）
func (f *FileService) UploadToVolume(volumeName, subPath, fileName string, file multipart.File, fileHeader *multipart.FileHeader, autoExtract bool) error {
	// 获取卷信息
	volumes, err := f.ListAllVolumes()
	if err != nil {
		return err
	}

	var volume *VolumeInfo
	for _, v := range volumes {
		if v.Name == volumeName {
			volume = &v
			break
		}
	}

	if volume == nil {
		return fmt.Errorf("卷 %s 不存在", volumeName)
	}

	// 根据来源选择上传方式
	if volume.Source == "k8s" && volume.IsMinikube {
		// K8s + Minikube：上传到 Minikube 虚拟机
		return f.uploadToMinikube(volume.HostPath, subPath, fileName, file, fileHeader, autoExtract)
	}

	// Docker 或本地：上传到本机
	return f.uploadToLocal(volume.HostPath, subPath, fileName, file, fileHeader, autoExtract)
}

// uploadToLocal 上传到本机（原有逻辑，保留自动创建目录功能）
func (f *FileService) uploadToLocal(hostPath, subPath, fileName string, file multipart.File, fileHeader *multipart.FileHeader, autoExtract bool) error {
	targetDir := filepath.Join(hostPath, subPath)
	targetDir = filepath.Clean(targetDir)

	// 安全检查
	if !strings.HasPrefix(targetDir, hostPath) && !strings.HasPrefix(hostPath, targetDir) {
		if !strings.HasPrefix(targetDir, hostPath) {
			return fmt.Errorf("非法路径")
		}
	}

	// 自动创建目录（本机 Docker 需要这个功能）
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return fmt.Errorf("创建目录失败: %v", err)
	}

	// 安全检查文件名
	if strings.Contains(fileName, "..") || strings.Contains(fileName, "/") || strings.Contains(fileName, "\\") {
		return fmt.Errorf("非法文件名")
	}

	// 保存文件
	dstPath := filepath.Join(targetDir, fileName)
	dst, err := os.Create(dstPath)
	if err != nil {
		return fmt.Errorf("创建文件失败: %v", err)
	}
	defer dst.Close()

	_, err = io.Copy(dst, file)
	if err != nil {
		return fmt.Errorf("写入文件失败: %v", err)
	}
	dst.Close()

	// 自动解压
	if autoExtract && isArchive(fileName) {
		if err := f.extractArchive(dstPath, targetDir); err == nil {
			os.Remove(dstPath) // 解压后删除原文件
		}
	}

	return nil
}

// uploadToMinikube 上传到 Minikube 虚拟机
func (f *FileService) uploadToMinikube(hostPath, subPath, fileName string, file multipart.File, fileHeader *multipart.FileHeader, autoExtract bool) error {
	// 1. 先保存到本机临时目录
	tmpDir := filepath.Join(os.TempDir(), "k8s-uploads")
	os.MkdirAll(tmpDir, 0755)
	tmpFile := filepath.Join(tmpDir, fileName)

	dst, err := os.Create(tmpFile)
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %v", err)
	}
	_, err = io.Copy(dst, file)
	dst.Close()
	if err != nil {
		return fmt.Errorf("写入临时文件失败: %v", err)
	}
	defer os.Remove(tmpFile) // 清理临时文件

	// 2. 在 Minikube 中创建目标目录
	targetDir := filepath.Join(hostPath, subPath)
	mkdirCmd := exec.Command("minikube", "ssh", "--",
		fmt.Sprintf("sudo mkdir -p %s && sudo chmod 777 %s", targetDir, targetDir))
	if output, err := mkdirCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("创建 Minikube 目录失败: %v, %s", err, string(output))
	}

	// 3. 使用 minikube cp 复制文件
	targetPath := filepath.Join(targetDir, fileName)
	cpCmd := exec.Command("minikube", "cp", tmpFile, "minikube:"+targetPath)
	if output, err := cpCmd.CombinedOutput(); err != nil {
		// 如果 minikube cp 失败，尝试使用 ssh + base64 备用方案
		if err := f.uploadViaSSH(tmpFile, targetPath); err != nil {
			return fmt.Errorf("上传到 Minikube 失败: %v, %s", err, string(output))
		}
	}

	// 4. 设置权限
	chmodCmd := exec.Command("minikube", "ssh", "--",
		fmt.Sprintf("sudo chmod 644 %s", targetPath))
	chmodCmd.Run()

	// 5. 自动解压（在 Minikube 中执行）
	if autoExtract && isArchive(fileName) {
		extractDir := filepath.Join(targetDir, strings.TrimSuffix(fileName, filepath.Ext(fileName)))
		if ext := filepath.Ext(fileName); ext == ".gz" && strings.HasSuffix(fileName, ".tar.gz") {
			extractDir = filepath.Join(targetDir, strings.TrimSuffix(fileName, ".tar.gz"))
		}

		var extractCmd *exec.Cmd
		if strings.HasSuffix(fileName, ".zip") {
			extractCmd = exec.Command("minikube", "ssh", "--",
				fmt.Sprintf("cd %s && sudo unzip -o %s -d %s && sudo rm %s",
					targetDir, fileName, extractDir, fileName))
		} else if strings.HasSuffix(fileName, ".tar.gz") || strings.HasSuffix(fileName, ".tgz") {
			extractCmd = exec.Command("minikube", "ssh", "--",
				fmt.Sprintf("cd %s && sudo mkdir -p %s && sudo tar -xzf %s -C %s && sudo rm %s",
					targetDir, extractDir, fileName, extractDir, fileName))
		} else if strings.HasSuffix(fileName, ".tar") {
			extractCmd = exec.Command("minikube", "ssh", "--",
				fmt.Sprintf("cd %s && sudo mkdir -p %s && sudo tar -xf %s -C %s && sudo rm %s",
					targetDir, extractDir, fileName, extractDir, fileName))
		}

		if extractCmd != nil {
			extractCmd.Run()
		}
	}

	return nil
}

// uploadViaSSH 通过 SSH + base64 上传（备用方案）
func (f *FileService) uploadViaSSH(localPath, remotePath string) error {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(data)

	cmd := exec.Command("minikube", "ssh", "--",
		fmt.Sprintf("echo '%s' | base64 -d | sudo tee %s > /dev/null && sudo chmod 644 %s",
			encoded, remotePath, remotePath))
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("SSH 上传失败: %v, %s", err, string(output))
	}
	return nil
}

// DeleteVolumeFile 删除卷中的文件（支持 Minikube）
func (f *FileService) DeleteVolumeFile(volumeName, relativePath string, recursive bool) error {
	volumes, err := f.ListAllVolumes()
	if err != nil {
		return err
	}

	var volume *VolumeInfo
	for _, v := range volumes {
		if v.Name == volumeName {
			volume = &v
			break
		}
	}

	if volume == nil {
		return fmt.Errorf("卷不存在")
	}

	targetPath := filepath.Join(volume.HostPath, relativePath)
	targetPath = filepath.Clean(targetPath)

	// 安全检查：不能删除卷根目录
	if targetPath == volume.HostPath || targetPath == volume.HostPath+"/" {
		return fmt.Errorf("不能删除卷的根目录")
	}

	if volume.Source == "k8s" && volume.IsMinikube {
		// Minikube 中删除
		rmFlag := "-f"
		if recursive {
			rmFlag = "-rf"
		}
		cmd := exec.Command("minikube", "ssh", "--",
			fmt.Sprintf("sudo rm %s %s", rmFlag, targetPath))
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("删除失败: %v, %s", err, string(output))
		}
		return nil
	}

	// 本机删除（原有逻辑）
	if !strings.HasPrefix(targetPath, volume.HostPath) {
		return fmt.Errorf("非法路径")
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		return fmt.Errorf("文件不存在: %v", err)
	}

	if info.IsDir() && !recursive {
		entries, err := os.ReadDir(targetPath)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return fmt.Errorf("目录不为空，如需删除请使用递归删除")
		}
	}

	return os.RemoveAll(targetPath)
}

// GetFileContent 获取文件内容（支持 Minikube）
func (f *FileService) GetFileContent(volumeName, relativePath string) ([]byte, error) {
	volumes, err := f.ListAllVolumes()
	if err != nil {
		return nil, err
	}

	var volume *VolumeInfo
	for _, v := range volumes {
		if v.Name == volumeName {
			volume = &v
			break
		}
	}

	if volume == nil {
		return nil, fmt.Errorf("卷不存在")
	}

	targetPath := filepath.Join(volume.HostPath, relativePath)
	targetPath = filepath.Clean(targetPath)

	if volume.Source == "k8s" && volume.IsMinikube {
		// 从 Minikube 读取
		cmd := exec.Command("minikube", "ssh", "--",
			fmt.Sprintf("sudo cat %s 2>/dev/null || echo 'ERROR_FILE_NOT_FOUND'", targetPath))
		output, err := cmd.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("读取失败: %v", err)
		}
		if strings.Contains(string(output), "ERROR_FILE_NOT_FOUND") {
			return nil, fmt.Errorf("文件不存在")
		}
		return output, nil
	}

	// 本机读取
	if !strings.HasPrefix(targetPath, volume.HostPath) {
		return nil, fmt.Errorf("非法路径")
	}
	return os.ReadFile(targetPath)
}

// SaveFileContent 保存文件内容（支持 Minikube）
func (f *FileService) SaveFileContent(volumeName, relativePath string, content []byte) error {
	volumes, err := f.ListAllVolumes()
	if err != nil {
		return err
	}

	var volume *VolumeInfo
	for _, v := range volumes {
		if v.Name == volumeName {
			volume = &v
			break
		}
	}

	if volume == nil {
		return fmt.Errorf("卷不存在")
	}

	targetPath := filepath.Join(volume.HostPath, relativePath)
	targetPath = filepath.Clean(targetPath)

	if volume.Source == "k8s" && volume.IsMinikube {
		// 保存到 Minikube（使用 base64 避免特殊字符问题）
		encoded := base64.StdEncoding.EncodeToString(content)

		// 先创建父目录
		parentDir := filepath.Dir(targetPath)
		mkdirCmd := exec.Command("minikube", "ssh", "--",
			fmt.Sprintf("sudo mkdir -p %s", parentDir))
		mkdirCmd.Run()

		// 写入文件
		cmd := exec.Command("minikube", "ssh", "--",
			fmt.Sprintf("echo '%s' | base64 -d | sudo tee %s > /dev/null && sudo chmod 644 %s",
				encoded, targetPath, targetPath))
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("保存失败: %v, %s", err, string(output))
		}
		return nil
	}

	// 本机保存
	if !strings.HasPrefix(targetPath, volume.HostPath) {
		return fmt.Errorf("非法路径")
	}
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(targetPath, content, 0644)
}

// 辅助函数：解析 int64
func parseInt64(s string) int64 {
	i, _ := strconv.ParseInt(s, 10, 64)
	return i
}

// 辅助函数：判断是否是压缩包
func isArchive(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".zip" || ext == ".tar" || ext == ".gz" || strings.HasSuffix(filename, ".tar.gz")
}

// extractArchive 解压文件（本机使用）
func (f *FileService) extractArchive(srcPath, destDir string) error {
	if strings.HasSuffix(srcPath, ".zip") {
		return f.extractZip(srcPath, destDir)
	} else if strings.HasSuffix(srcPath, ".tar.gz") || strings.HasSuffix(srcPath, ".tgz") {
		return f.extractTarGz(srcPath, destDir)
	} else if strings.HasSuffix(srcPath, ".tar") {
		return f.extractTar(srcPath, destDir)
	}
	return fmt.Errorf("不支持的压缩格式")
}

func (f *FileService) extractZip(srcPath, destDir string) error {
	r, err := zip.OpenReader(srcPath)
	if err != nil {
		return err
	}
	defer r.Close()

	os.MkdirAll(destDir, 0755)

	for _, file := range r.File {
		if strings.Contains(file.Name, "..") {
			continue
		}

		targetPath := filepath.Join(destDir, file.Name)

		if file.FileInfo().IsDir() {
			os.MkdirAll(targetPath, file.Mode())
			continue
		}

		os.MkdirAll(filepath.Dir(targetPath), 0755)

		srcFile, err := file.Open()
		if err != nil {
			continue
		}

		dstFile, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, file.Mode())
		if err != nil {
			srcFile.Close()
			continue
		}

		io.Copy(dstFile, srcFile)
		dstFile.Close()
		srcFile.Close()
	}
	return nil
}

func (f *FileService) extractTar(srcPath, destDir string) error {
	file, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer file.Close()

	tr := tar.NewReader(file)
	os.MkdirAll(destDir, 0755)

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		if strings.Contains(header.Name, "..") {
			continue
		}

		targetPath := filepath.Join(destDir, header.Name)

		switch header.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(targetPath, os.FileMode(header.Mode))
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(targetPath), 0755)
			dstFile, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(header.Mode))
			if err != nil {
				continue
			}
			io.Copy(dstFile, tr)
			dstFile.Close()
		}
	}
	return nil
}

func (f *FileService) extractTarGz(srcPath, destDir string) error {
	file, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gzReader.Close()

	tr := tar.NewReader(gzReader)
	os.MkdirAll(destDir, 0755)

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		if strings.Contains(header.Name, "..") {
			continue
		}

		targetPath := filepath.Join(destDir, header.Name)

		switch header.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(targetPath, os.FileMode(header.Mode))
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(targetPath), 0755)
			dstFile, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(header.Mode))
			if err != nil {
				continue
			}
			io.Copy(dstFile, tr)
			dstFile.Close()
		}
	}
	return nil
}
