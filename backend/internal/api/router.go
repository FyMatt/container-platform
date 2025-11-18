package api

import (
	"github.com/gin-gonic/gin"
	"github.com/container-platform/backend/internal/api/handler"
)

func SetupRouter() *gin.Engine {
	r := gin.Default()
	
	api := r.Group("/api/v1")
	{
		api.GET("/services", handler.ListServices)
	}
	
	return r
}