package handlers

import (
	"net/http"

	"container-platform/config"
	"container-platform/middleware"

	"github.com/gin-gonic/gin"
)

func Login(c *gin.Context) {
	clientIP := middleware.GetClientIP(c)

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	// 验证用户名密码
	if req.Username != config.AdminUsername || req.Password != config.AdminPassword {
		// 记录失败，检查是否触发锁定
		isLocked, remaining := middleware.RecordLoginFailure(clientIP)
		if isLocked {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "登录尝试过多，请15分钟后再试"})
			return
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户名或密码错误", "remaining_attempts": remaining})
		return
	}

	// 登录成功：重置该IP的失败记录
	middleware.ResetLoginFailures(clientIP)

	token, err := config.GenerateToken(req.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}

	// 设置HttpOnly Cookie
	c.SetCookie("token", token, 7200, "/", "", false, true)
	c.JSON(http.StatusOK, gin.H{"token": token, "message": "登录成功"})
}

func Logout(c *gin.Context) {
	token, exists := c.Get("token")
	if exists {
		config.BlacklistToken(token.(string))
	}
	c.SetCookie("token", "", -1, "/", "", false, true)
	c.JSON(http.StatusOK, gin.H{"message": "已登出"})
}
