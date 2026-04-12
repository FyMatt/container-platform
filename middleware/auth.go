package middleware

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"container-platform/config"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

// IPFailureRecord 记录单个IP的失败次数和锁定时间
type IPFailureRecord struct {
	FailCount    int       // 连续失败次数
	LockedUntil  time.Time // 锁定到期时间，零值表示未锁定
	LastFailTime time.Time // 最后一次失败时间（用于清理）
}

// IPFailureTracker IP失败追踪器
var IPFailureTracker = struct {
	sync.RWMutex
	records map[string]*IPFailureRecord
}{
	records: make(map[string]*IPFailureRecord),
}

const (
	maxFailures     = 5                // 最大失败次数
	lockDuration    = 15 * time.Minute // 锁定时间15分钟
	failWindow      = 10 * time.Minute // 失败计数窗口（超过此时间窗口未再次失败则重置计数）
	cleanupInterval = 10 * time.Minute // 清理间隔
)

func init() {
	// 启动后台清理goroutine
	go func() {
		ticker := time.NewTicker(cleanupInterval)
		for range ticker.C {
			cleanExpiredRecords()
		}
	}()
}

// cleanExpiredRecords 清理过期的失败记录（超过窗口时间且未锁定的）
func cleanExpiredRecords() {
	IPFailureTracker.Lock()
	defer IPFailureTracker.Unlock()
	now := time.Now()
	for ip, rec := range IPFailureTracker.records {
		// 如果已锁定且未过期，跳过
		if rec.LockedUntil.After(now) {
			continue
		}
		// 如果未锁定且最后一次失败时间超过窗口，删除记录
		if rec.LockedUntil.IsZero() && now.Sub(rec.LastFailTime) > failWindow {
			delete(IPFailureTracker.records, ip)
		}
		// 如果锁定已过期，重置记录（删除或重置计数）
		if !rec.LockedUntil.IsZero() && rec.LockedUntil.Before(now) {
			delete(IPFailureTracker.records, ip)
		}
	}
}

// IsIPLocked 检查IP是否被锁定
func IsIPLocked(ip string) bool {
	IPFailureTracker.RLock()
	defer IPFailureTracker.RUnlock()
	rec, exists := IPFailureTracker.records[ip]
	if !exists {
		return false
	}
	if !rec.LockedUntil.IsZero() && time.Now().Before(rec.LockedUntil) {
		return true
	}
	return false
}

// RecordLoginFailure 记录登录失败，返回是否触发锁定
func RecordLoginFailure(ip string) (isLockedNow bool, remainingAttempts int) {
	IPFailureTracker.Lock()
	defer IPFailureTracker.Unlock()

	now := time.Now()
	rec, exists := IPFailureTracker.records[ip]
	if !exists {
		rec = &IPFailureRecord{FailCount: 1, LastFailTime: now}
		IPFailureTracker.records[ip] = rec
		return false, maxFailures - 1
	}

	// 如果之前锁定已过期，重置计数
	if !rec.LockedUntil.IsZero() && rec.LockedUntil.Before(now) {
		rec.FailCount = 1
		rec.LockedUntil = time.Time{}
		rec.LastFailTime = now
		return false, maxFailures - 1
	}

	// 如果当前未锁定，增加计数
	if rec.LockedUntil.IsZero() {
		rec.FailCount++
		rec.LastFailTime = now
		if rec.FailCount >= maxFailures {
			rec.LockedUntil = now.Add(lockDuration)
			rec.FailCount = 0
			return true, 0
		}
		return false, maxFailures - rec.FailCount
	}

	// 已锁定状态
	return true, 0
}

// ResetLoginFailures 登录成功后重置失败记录
func ResetLoginFailures(ip string) {
	IPFailureTracker.Lock()
	defer IPFailureTracker.Unlock()
	delete(IPFailureTracker.records, ip)
}

// GetClientIP 获取客户端真实IP（支持代理）
func GetClientIP(c *gin.Context) string {
	// 尝试从 X-Forwarded-For 获取
	if xff := c.GetHeader("X-Forwarded-For"); xff != "" {
		ips := strings.Split(xff, ",")
		if len(ips) > 0 {
			return strings.TrimSpace(ips[0])
		}
	}
	if xri := c.GetHeader("X-Real-IP"); xri != "" {
		return xri
	}
	return c.ClientIP()
}

// RateLimitMiddleware 登录限流中间件（基于IP失败锁定）
func RateLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 仅对登录接口进行限流检查
		if c.Request.URL.Path == "/api/login" && c.Request.Method == "POST" {
			clientIP := GetClientIP(c)
			if IsIPLocked(clientIP) {
				c.JSON(http.StatusTooManyRequests, gin.H{"error": "登录尝试过多，请稍后再试"})
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

// JWTAuth JWT认证中间件
func JWTAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		var tokenString string

		// 优先从Header获取
		authHeader := c.GetHeader("Authorization")
		if authHeader != "" {
			tokenString = strings.Replace(authHeader, "Bearer ", "", 1)
		} else {
			// 从Cookie获取
			cookie, err := c.Cookie("token")
			if err == nil {
				tokenString = cookie
			}
		}

		if tokenString == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "missing token"})
			c.Abort()
			return
		}

		// 检查黑名单
		if config.IsTokenBlacklisted(tokenString) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "token expired or invalidated"})
			c.Abort()
			return
		}

		claims := &config.Claims{}
		token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (interface{}, error) {
			return []byte(config.JWTSecret), nil
		})

		if err != nil || !token.Valid {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
			c.Abort()
			return
		}

		c.Set("username", claims.Username)
		c.Set("token", tokenString)
		c.Next()
	}
}
