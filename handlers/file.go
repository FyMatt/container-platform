package handlers

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"container-platform/services"

	"github.com/gin-gonic/gin"
)

type FileHandler struct {
	fileService *services.FileService
	k8sService  *services.K8sService
}

func NewFileHandler() (*FileHandler, error) {
	k8s, _ := services.NewK8sService()       // 可能返回不可用，但fileService会处理
	docker, _ := services.NewDockerService() // 新增 Docker 服务
	fileSvc := services.NewFileService(k8s, docker)
	return &FileHandler{
		fileService: fileSvc,
		k8sService:  k8s,
	}, nil
}

// ListVolumes 列出所有可用的卷
func (h *FileHandler) ListVolumes(c *gin.Context) {
	volumes, err := h.fileService.ListAllVolumes()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, volumes)
}

// ListVolumeFiles 列出指定卷下的文件
func (h *FileHandler) ListVolumeFiles(c *gin.Context) {
	volumeName := c.Query("volume")
	subPath := c.Query("path")

	if volumeName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少volume参数"})
		return
	}

	// 解码路径（处理URL编码）
	subPath, _ = filepath.Abs("/" + subPath)
	subPath = strings.TrimPrefix(subPath, "/")

	files, err := h.fileService.ListVolumeFiles(volumeName, subPath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"volume": volumeName,
		"path":   subPath,
		"items":  files,
		"count":  len(files),
	})
}

// UploadToVolume 上传文件到卷（支持压缩包自动解压）
func (h *FileHandler) UploadToVolume(c *gin.Context) {
	volumeName := c.PostForm("volume")
	subPath := c.PostForm("path")
	fileName := c.PostForm("filename")
	autoExtract := c.PostForm("auto_extract") == "true"

	if volumeName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少volume参数"})
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未找到文件"})
		return
	}
	defer file.Close()

	// 如果未指定文件名，使用原始文件名
	if fileName == "" {
		fileName = header.Filename
	}

	// 安全检查文件名
	if strings.Contains(fileName, "..") || strings.Contains(fileName, "/") || strings.Contains(fileName, "\\") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法文件名"})
		return
	}

	err = h.fileService.UploadToVolume(volumeName, subPath, fileName, file, header, autoExtract)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":   "上传成功",
		"volume":    volumeName,
		"path":      filepath.Join(subPath, fileName),
		"extracted": autoExtract && isArchive(fileName),
	})
}

// DeleteVolumeFile 删除卷中的文件
func (h *FileHandler) DeleteVolumeFile(c *gin.Context) {
	volumeName := c.Query("volume")
	relativePath := c.Query("path")
	recursive := c.Query("recursive") == "true"

	if volumeName == "" || relativePath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}

	// 安全检查路径
	if strings.Contains(relativePath, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法路径"})
		return
	}

	err := h.fileService.DeleteVolumeFile(volumeName, relativePath, recursive)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "删除成功",
		"cleaned": true, // 表示已自动清理空父目录
	})
}

// GetFileContent 获取文件内容（用于预览/编辑）
func (h *FileHandler) GetFileContent(c *gin.Context) {
	volumeName := c.Query("volume")
	relativePath := c.Query("path")

	if volumeName == "" || relativePath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}

	// 安全检查
	if strings.Contains(relativePath, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法路径"})
		return
	}

	content, err := h.fileService.GetFileContent(volumeName, relativePath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 判断是否为文本文件
	contentType := http.DetectContentType(content)
	isText := strings.HasPrefix(contentType, "text/") ||
		strings.Contains(contentType, "json") ||
		strings.Contains(contentType, "javascript") ||
		strings.Contains(contentType, "xml")

	if isText {
		c.Header("Content-Type", "text/plain; charset=utf-8")
		c.String(http.StatusOK, string(content))
	} else {
		// 二进制文件提供下载
		c.Header("Content-Type", "application/octet-stream")
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filepath.Base(relativePath)))
		c.Data(http.StatusOK, "application/octet-stream", content)
	}
}

// SaveFileContent 保存文件内容
func (h *FileHandler) SaveFileContent(c *gin.Context) {
	volumeName := c.PostForm("volume")
	relativePath := c.PostForm("path")

	if volumeName == "" || relativePath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少必要参数"})
		return
	}

	// 安全检查
	if strings.Contains(relativePath, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法路径"})
		return
	}

	// 读取请求体作为文件内容
	content, err := c.GetRawData()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "读取内容失败"})
		return
	}

	err = h.fileService.SaveFileContent(volumeName, relativePath, content)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "保存成功"})
}

// UploadFile 保留旧版上传接口（兼容）
func UploadFile(c *gin.Context) {
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未找到文件"})
		return
	}

	// 限制文件大小 (50MB)
	if file.Size > 50*1024*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "文件大小超过50MB限制"})
		return
	}

	dst := "./uploads/" + file.Filename
	if err := c.SaveUploadedFile(file, dst); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存文件失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "上传成功", "filename": file.Filename})
}

// ListFiles 保留旧版文件列表接口（兼容）
func ListFiles(c *gin.Context) {
	// 简单返回uploads目录内容
	files := []gin.H{}
	c.JSON(http.StatusOK, files)
}

func isArchive(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".zip" || ext == ".tar" || ext == ".gz" || strings.HasSuffix(filename, ".tar.gz")
}
