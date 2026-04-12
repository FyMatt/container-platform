package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"

	"container-platform/config"

	"github.com/docker/docker/api/types"
	_ "github.com/mattn/go-sqlite3"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
)

var db *sql.DB

func InitDB() {
	var err error
	db, err = sql.Open("sqlite3", config.DBPath)
	if err != nil {
		log.Fatal(err)
	}
	createTable := `CREATE TABLE IF NOT EXISTS monitor (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
		cpu REAL,
		mem REAL,
		disk REAL
	);`
	db.Exec(createTable)

	// 新增：容器监控表
	createContainerTable := `CREATE TABLE IF NOT EXISTS container_stats (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		container_id TEXT,
		container_name TEXT,
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
		cpu_percent REAL,
		mem_percent REAL,
		mem_usage BIGINT,
		mem_limit BIGINT
	);`
	db.Exec(createContainerTable)

	// 创建索引提高查询效率
	db.Exec("CREATE INDEX IF NOT EXISTS idx_container_stats_id_time ON container_stats(container_id, timestamp)")
}

// CollectContainerStats 收集所有运行中容器的资源使用
func CollectContainerStats(dockerService *DockerService) {
	if dockerService == nil {
		return
	}

	ctx := context.Background()
	containers, err := dockerService.cli.ContainerList(ctx, types.ContainerListOptions{})
	if err != nil {
		log.Printf("[Monitor] 获取容器列表失败: %v", err)
		return
	}

	for _, container := range containers {
		if container.State != "running" {
			continue
		}

		// 获取容器统计
		stats, err := dockerService.cli.ContainerStats(ctx, container.ID, false)
		if err != nil {
			continue
		}

		var statsJSON types.StatsJSON
		if err := json.NewDecoder(stats.Body).Decode(&statsJSON); err != nil {
			stats.Body.Close()
			continue
		}
		stats.Body.Close()

		// 计算 CPU 使用率
		cpuDelta := float64(statsJSON.CPUStats.CPUUsage.TotalUsage) - float64(statsJSON.PreCPUStats.CPUUsage.TotalUsage)
		systemDelta := float64(statsJSON.CPUStats.SystemUsage) - float64(statsJSON.PreCPUStats.SystemUsage)
		cpuPercent := 0.0
		if systemDelta > 0 && cpuDelta > 0 {
			cpuPercent = (cpuDelta / systemDelta) * float64(len(statsJSON.CPUStats.CPUUsage.PercpuUsage)) * 100
		}

		// 计算内存使用率
		memUsage := float64(statsJSON.MemoryStats.Usage)
		memLimit := float64(statsJSON.MemoryStats.Limit)
		memPercent := 0.0
		if memLimit > 0 {
			memPercent = (memUsage / memLimit) * 100
		}

		// 存入数据库
		_, err = db.Exec(
			"INSERT INTO container_stats(container_id, container_name, cpu_percent, mem_percent, mem_usage, mem_limit) VALUES(?,?,?,?,?,?)",
			container.ID[:12], // 短ID
			strings.TrimPrefix(container.Names[0], "/"),
			cpuPercent,
			memPercent,
			statsJSON.MemoryStats.Usage,
			statsJSON.MemoryStats.Limit,
		)
		if err != nil {
			log.Printf("[Monitor] 保存容器 %s 统计失败: %v", container.ID[:12], err)
		}
	}
}

// GetContainerStatsHistory 获取特定容器的历史资源数据
func GetContainerStatsHistory(containerID string, hours int) ([]map[string]interface{}, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}

	// 支持短ID匹配（前12位）
	containerPattern := containerID
	if len(containerID) > 12 {
		containerPattern = containerID[:12]
	}

	rows, err := db.Query(
		`SELECT timestamp, cpu_percent, mem_percent, mem_usage, mem_limit 
		 FROM container_stats 
		 WHERE container_id LIKE ? 
		   AND timestamp > datetime('now', ?) 
		 ORDER BY timestamp ASC`,
		containerPattern+"%",
		fmt.Sprintf("-%d hours", hours),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []map[string]interface{}
	for rows.Next() {
		var ts string
		var cpuPercent, memPercent float64
		var memUsage, memLimit int64

		err := rows.Scan(&ts, &cpuPercent, &memPercent, &memUsage, &memLimit)
		if err != nil {
			continue
		}

		result = append(result, map[string]interface{}{
			"time": ts,
			"cpu":  cpuPercent,
			"mem":  memPercent,
		})
	}

	return result, nil
}

func StartMonitorCollector(dockerService *DockerService) {
	ticker := time.NewTicker(1 * time.Minute)
	go func() {
		for range ticker.C {
			// 1. 收集系统数据（原有逻辑）
			data, err := GetSystemStats()
			if err == nil {
				db.Exec("INSERT INTO monitor(cpu, mem, disk) VALUES(?,?,?)",
					data.CPUUsage, data.MemUsage, data.DiskUsage)
				// 清理旧数据（保留24小时）
				db.Exec("DELETE FROM monitor WHERE timestamp < datetime('now', '-1 day')")
			}

			// 2. 新增：收集容器数据
			if dockerService != nil {
				CollectContainerStats(dockerService)
				// 清理容器旧数据（保留7天）
				db.Exec("DELETE FROM container_stats WHERE timestamp < datetime('now', '-7 day')")
			}
		}
	}()
}

// CPUInfo CPU详细信息
type CPUInfo struct {
	PhysicalCores int     `json:"physical_cores"` // 物理核心数
	LogicalCores  int     `json:"logical_cores"`  // 逻辑线程数
	UsagePercent  float64 `json:"usage_percent"`  // 使用率
	Mhz           float64 `json:"mhz"`            // 频率
}

// LoadAverage 系统负载
type LoadAverage struct {
	Load1  float64 `json:"load1"`  // 1分钟负载
	Load5  float64 `json:"load5"`  // 5分钟负载
	Load15 float64 `json:"load15"` // 15分钟负载
}

// NetworkIO 网络IO统计
type NetworkIO struct {
	BytesSent   uint64  `json:"bytes_sent"`   // 发送字节数
	BytesRecv   uint64  `json:"bytes_recv"`   // 接收字节数
	SentSpeed   float64 `json:"sent_speed"`   // 发送速度 MB/s
	RecvSpeed   float64 `json:"recv_speed"`   // 接收速度 MB/s
	PacketsSent uint64  `json:"packets_sent"` // 发送包数
	PacketsRecv uint64  `json:"packets_recv"` // 接收包数
}

// SystemUptime 系统运行时间
type SystemUptime struct {
	Uptime       uint64 `json:"uptime_seconds"` // 总秒数
	UptimeFormat string `json:"uptime_format"`  // 格式化显示（X天X小时X分钟）
	BootTime     uint64 `json:"boot_time"`      // 启动时间戳
}

// EnhancedMonitorData 增强的监控数据
type EnhancedMonitorData struct {
	CPUUsage  float64 `json:"cpu_usage"`  // 保留字段，兼容旧版
	MemUsage  float64 `json:"mem_usage"`  // 保留字段
	DiskUsage float64 `json:"disk_usage"` // 保留字段
	MemTotal  uint64  `json:"mem_total"`  // 保留字段
	MemUsed   uint64  `json:"mem_used"`   // 保留字段
	DiskTotal uint64  `json:"disk_total"` // 保留字段
	DiskUsed  uint64  `json:"disk_used"`  // 保留字段

	// 新增详细字段
	CPU    CPUInfo     `json:"cpu"`
	Load   LoadAverage `json:"load"`
	Memory struct {
		Total       uint64  `json:"total"`
		Used        uint64  `json:"used"`
		Free        uint64  `json:"free"`
		UsedPercent float64 `json:"used_percent"`
	} `json:"memory"`
	Disk struct {
		Total       uint64  `json:"total"`
		Used        uint64  `json:"used"`
		Free        uint64  `json:"free"`
		UsedPercent float64 `json:"used_percent"`
	} `json:"disk"`
	Network NetworkIO    `json:"network"`
	Uptime  SystemUptime `json:"uptime"`
}

// GetSystemStats 获取增强的系统监控数据
func GetSystemStats() (*EnhancedMonitorData, error) {
	data := &EnhancedMonitorData{}

	// CPU信息（详细）
	cpuInfo, err := cpu.Info()
	if err == nil && len(cpuInfo) > 0 {
		data.CPU.Mhz = cpuInfo[0].Mhz
	}

	// CPU核心数
	physicalCores, _ := cpu.Counts(false)
	logicalCores, _ := cpu.Counts(true)
	data.CPU.PhysicalCores = physicalCores
	data.CPU.LogicalCores = logicalCores

	// CPU使用率
	cpuPercent, err := cpu.Percent(0, false)
	if err == nil && len(cpuPercent) > 0 {
		data.CPU.UsagePercent = cpuPercent[0]
		data.CPUUsage = cpuPercent[0] // 兼容旧版
	}

	// 内存信息
	memInfo, err := mem.VirtualMemory()
	if err == nil {
		data.Memory.Total = memInfo.Total / 1024 / 1024 // MB
		data.Memory.Used = memInfo.Used / 1024 / 1024
		data.Memory.Free = memInfo.Free / 1024 / 1024
		data.Memory.UsedPercent = memInfo.UsedPercent
		data.MemUsage = memInfo.UsedPercent
		data.MemTotal = data.Memory.Total
		data.MemUsed = data.Memory.Used
	}

	// 磁盘信息
	diskInfo, err := disk.Usage("/")
	if err == nil {
		data.Disk.Total = diskInfo.Total / 1024 / 1024
		data.Disk.Used = diskInfo.Used / 1024 / 1024
		data.Disk.Free = diskInfo.Free / 1024 / 1024
		data.Disk.UsedPercent = diskInfo.UsedPercent
		data.DiskUsage = diskInfo.UsedPercent
		data.DiskTotal = data.Disk.Total
		data.DiskUsed = data.Disk.Used
	}

	// 系统负载
	loadAvg, err := load.Avg()
	if err == nil {
		data.Load.Load1 = loadAvg.Load1
		data.Load.Load5 = loadAvg.Load5
		data.Load.Load15 = loadAvg.Load15
	}

	// 网络IO（获取所有接口的统计）
	netIO, err := net.IOCounters(false)
	if err == nil && len(netIO) > 0 {
		data.Network.BytesSent = netIO[0].BytesSent
		data.Network.BytesRecv = netIO[0].BytesRecv
		data.Network.PacketsSent = netIO[0].PacketsSent
		data.Network.PacketsRecv = netIO[0].PacketsRecv

		// 计算速度（与上次采样比较，这里简化处理，直接计算总量并格式化为MB）
		data.Network.SentSpeed = float64(netIO[0].BytesSent) / 1024 / 1024
		data.Network.RecvSpeed = float64(netIO[0].BytesRecv) / 1024 / 1024
	}

	// 系统运行时间
	uptimeInfo, err := host.Uptime()
	if err == nil {
		data.Uptime.Uptime = uptimeInfo
		data.Uptime.BootTime, _ = host.BootTime()
		data.Uptime.UptimeFormat = formatUptime(uptimeInfo)
	}

	return data, nil
}

// formatUptime 格式化运行时间
func formatUptime(seconds uint64) string {
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	minutes := (seconds % 3600) / 60

	if days > 0 {
		return fmt.Sprintf("%d天%d小时%d分钟", days, hours, minutes)
	} else if hours > 0 {
		return fmt.Sprintf("%d小时%d分钟", hours, minutes)
	}
	return fmt.Sprintf("%d分钟", minutes)
}

type MonitorData struct {
	CPUUsage  float64 `json:"cpu_usage"`
	MemUsage  float64 `json:"mem_usage"`
	MemTotal  uint64  `json:"mem_total"`
	MemUsed   uint64  `json:"mem_used"`
	DiskUsage float64 `json:"disk_usage"`
	DiskTotal uint64  `json:"disk_total"`
	DiskUsed  uint64  `json:"disk_used"`
}

func GetMonitorHistory() ([]map[string]interface{}, error) {
	rows, err := db.Query("SELECT timestamp, cpu, mem, disk FROM monitor ORDER BY timestamp DESC LIMIT 1440")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []map[string]interface{}
	for rows.Next() {
		var ts string
		var cpu, mem, disk float64
		rows.Scan(&ts, &cpu, &mem, &disk)
		result = append(result, map[string]interface{}{"time": ts, "cpu": cpu, "mem": mem, "disk": disk})
	}
	return result, nil
}

// GetNetworkSpeed 获取实时网络速度（需要两次采样）
func GetNetworkSpeed() (sentSpeed, recvSpeed float64, err error) {
	// 第一次采样
	io1, err := net.IOCounters(false)
	if err != nil || len(io1) == 0 {
		return 0, 0, err
	}

	time.Sleep(1 * time.Second)

	// 第二次采样
	io2, err := net.IOCounters(false)
	if err != nil || len(io2) == 0 {
		return 0, 0, err
	}

	sentSpeed = float64(io2[0].BytesSent-io1[0].BytesSent) / 1024 // KB/s
	recvSpeed = float64(io2[0].BytesRecv-io1[0].BytesRecv) / 1024 // KB/s

	return sentSpeed, recvSpeed, nil
}

// GetImageCount 获取本地镜像数量
func GetImageCount() int {
	return runtime.NumGoroutine() // 占位，实际在docker_service中实现
}
