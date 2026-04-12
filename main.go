package main

import (
	"log"
	"os"
	"time"

	"container-platform/config"
	"container-platform/handlers"
	"container-platform/middleware"
	"container-platform/services"

	"github.com/gin-gonic/gin"
)

func main() {
	os.MkdirAll(config.UploadPath, 0755)
	// 初始化数据库
	services.InitDB()

	// 定时清理黑名单
	go func() {
		for {
			time.Sleep(10 * time.Minute)
			config.CleanExpiredBlacklist()
		}
	}()

	// 定时采集监控数据
	dockerHandler, err := handlers.NewDockerHandler()
	if err != nil {
		log.Printf("Docker服务初始化失败: %v", err)
	} else {
		// 通过公共方法获取 service
		go services.StartMonitorCollector(dockerHandler.GetService())
	}

	r := gin.Default()
	r.Static("/static", "./static")
	r.Static("/uploads", "./uploads")

	// 登录接口（加限流）
	r.POST("/api/login", middleware.RateLimitMiddleware(), handlers.Login)

	api := r.Group("/api").Use(middleware.JWTAuth())
	{
		// 登出
		api.POST("/logout", handlers.Logout)

		// Docker管理
		docker, err := handlers.NewDockerHandler()
		if err != nil {
			log.Printf("Docker服务初始化失败: %v", err)
		} else {
			api.GET("/containers", docker.ListContainers)
			api.POST("/containers", docker.CreateContainer)
			api.POST("/containers/:id/start", docker.StartContainer)
			api.POST("/containers/:id/stop", docker.StopContainer)
			api.POST("/containers/:id/restart", docker.RestartContainer)
			api.DELETE("/containers/:id", docker.RemoveContainer)
			api.GET("/containers/:id/logs", docker.GetLogs)
			api.GET("/containers/:id/logs/stream", docker.LogsWebSocket) // WebSocket日志流
			api.GET("/containers/:id/exec", docker.ExecWebSocket)        // 终端WebSocket
			api.POST("/containers/:id/upload", docker.UploadToContainer) // 上传文件到容器

			// 新增：容器详情相关接口
			api.GET("/containers/:id/detail", docker.GetContainerDetail)              // 获取容器详情（含进程、资源）
			api.GET("/containers/:id/processes", docker.GetContainerProcesses)        // 获取容器内进程
			api.GET("/containers/:id/stats/history", docker.GetContainerStatsHistory) // 容器资源历史

			// 镜像管理
			api.GET("/images", docker.ListImages)
			api.POST("/images/pull", docker.PullImage)
			api.DELETE("/images/:id", docker.RemoveImage)
			api.GET("/images/pull/stream", docker.PullImageWebSocket) // WebSocket拉取镜像
			api.GET("/images/count", docker.GetImageCount)            // 获取镜像数量

			// 新增：镜像构建相关
			api.GET("/images/build/stream", docker.BuildImageWebSocket) // WebSocket构建镜像
			api.GET("/images/build/history", docker.GetBuildHistory)    // 获取构建历史

			// 新增：网络管理相关
			api.GET("/network/ports/check", docker.CheckPortUsage) // 检查端口占用
		}

		// K8s管理
		k8s, err := handlers.NewK8sHandler()
		if err != nil {
			log.Printf("K8s服务初始化失败: %v", err)
		} else {
			api.GET("/deployments", k8s.ListDeployments)
			api.POST("/deployments", k8s.CreateDeployment)
			api.POST("/deployments/:name/scale", k8s.ScaleDeployment)
			api.DELETE("/deployments/:name", k8s.DeleteDeployment)
			api.GET("/deployments/:name/pods", k8s.ListPods)
			api.GET("/deployments/:name/detail", k8s.GetDeploymentDetail) // 获取Deployment详情（含挂载卷）
			api.POST("/deployments/:name/update", k8s.UpdateDeployment)   // 更新Deployment配置（滚动更新）

			// 新增：K8s事件接口
			api.GET("/k8s/events", k8s.GetK8sEvents)                    // 获取集群事件
			api.GET("/k8s/events/:deployment", k8s.GetDeploymentEvents) // 获取特定应用事件

			api.GET("/pods/:pod/logs", k8s.GetPodLogs)
			api.POST("/services", k8s.ExposeService) // 独立暴露Service
			api.GET("/services/:name/address", k8s.GetServiceAddress)
			api.GET("/nodes", k8s.ListNodes)                     // 获取节点列表
			api.GET("/network/topology", k8s.GetNetworkTopology) // 获取网络拓扑
		}

		// 文件管理（新版卷文件管理器）
		fileHandler, err := handlers.NewFileHandler()
		if err != nil {
			log.Printf("文件服务初始化失败: %v", err)
		} else {
			api.GET("/volumes", fileHandler.ListVolumes)                    // 列出所有卷
			api.GET("/volumes/files", fileHandler.ListVolumeFiles)          // 列出卷内文件
			api.POST("/volumes/upload", fileHandler.UploadToVolume)         // 上传到卷（支持解压）
			api.DELETE("/volumes/files", fileHandler.DeleteVolumeFile)      // 删除文件
			api.GET("/volumes/files/content", fileHandler.GetFileContent)   // 获取文件内容
			api.POST("/volumes/files/content", fileHandler.SaveFileContent) // 保存文件内容
		}

		// 保留旧版文件接口（兼容）
		api.POST("/upload", handlers.UploadFile)
		api.GET("/files", handlers.ListFiles)

		// 监控数据（增强版）
		api.GET("/monitor", handlers.GetMonitorData)
		api.GET("/monitor/history", handlers.GetMonitorHistory)
		api.GET("/monitor/network", handlers.GetNetworkSpeed) // 获取实时网络速度
	}

	r.GET("/", func(c *gin.Context) {
		c.Redirect(302, "/static/login.html")
	})

	log.Println("Server starting on :8080")
	r.Run(":8080")
}
