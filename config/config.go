package config

import (
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/time/rate"
)

const (
	AdminUsername = "admin"
	AdminPassword = "admin123"
	JWTSecret     = "your-secret-key-change-in-production"
	UploadPath    = "./uploads"
	DBPath        = "./data.db" // SQLite 数据库文件
)

// TokenBlacklist 内存黑名单
var TokenBlacklist = struct {
	sync.RWMutex
	items map[string]time.Time
}{items: make(map[string]time.Time)}

// RateLimiter 登录限流
var LoginLimiter = rate.NewLimiter(rate.Every(time.Minute/5), 5) // 每分钟5次

type Claims struct {
	Username string `json:"username"`
	jwt.RegisteredClaims
}

func GenerateToken(username string) (string, error) {
	expirationTime := time.Now().Add(2 * time.Hour)
	claims := &Claims{
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expirationTime),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(JWTSecret))
}

// IsTokenBlacklisted 检查Token是否在黑名单
func IsTokenBlacklisted(token string) bool {
	TokenBlacklist.RLock()
	defer TokenBlacklist.RUnlock()
	_, exists := TokenBlacklist.items[token]
	return exists
}

// BlacklistToken 将Token加入黑名单
func BlacklistToken(token string) {
	TokenBlacklist.Lock()
	defer TokenBlacklist.Unlock()
	TokenBlacklist.items[token] = time.Now()
}

// CleanExpiredBlacklist 清理过期黑名单（可定时调用）
func CleanExpiredBlacklist() {
	TokenBlacklist.Lock()
	defer TokenBlacklist.Unlock()
	for token, t := range TokenBlacklist.items {
		if time.Since(t) > 2*time.Hour {
			delete(TokenBlacklist.items, token)
		}
	}
}
