package handlers

import (
	"net/http"

	"container-platform/services"

	"github.com/gin-gonic/gin"
)

func GetMonitorData(c *gin.Context) {
	data, err := services.GetSystemStats()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, data)
}

func GetMonitorHistory(c *gin.Context) {
	history, err := services.GetMonitorHistory()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, history)
}

// GetNetworkSpeed 获取实时网络速度（需要1秒采样）
func GetNetworkSpeed(c *gin.Context) {
	sent, recv, err := services.GetNetworkSpeed()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"sent_speed_kb": sent,
		"recv_speed_kb": recv,
		"sent_speed_mb": sent / 1024,
		"recv_speed_mb": recv / 1024,
	})
}
