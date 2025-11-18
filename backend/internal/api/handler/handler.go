package handler

import (
	"github.com/gin-gonic/gin"
	"github.com/container-platform/backend/internal/service"
)

func ListServices(c *gin.Context) {
	instances, err := service.ListServices()
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, instances)
}