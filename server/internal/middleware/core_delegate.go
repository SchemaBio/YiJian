package middleware

import (
	"net/http"
	"time"

	octmw "github.com/SchemaBio/Octopus/pkg/middleware"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/retention"
	"github.com/gin-gonic/gin"
)

type RateLimiter = octmw.RateLimiter

func CORS(cfg *config.ServerConfig) gin.HandlerFunc     { return octmw.CORS(cfg) }
func CSRF() gin.HandlerFunc                             { return octmw.CSRF() }
func Logger() gin.HandlerFunc                           { return octmw.Logger() }
func Recovery() gin.HandlerFunc                         { return octmw.Recovery() }
func NewRateLimiter(maxReqs int, window time.Duration) *RateLimiter {
	return octmw.NewRateLimiter(maxReqs, window)
}
func IPRateLimit(maxReqs int, window time.Duration) gin.HandlerFunc {
	return octmw.IPRateLimit(maxReqs, window)
}
func TimeoutExceptLongRunning(next http.Handler, d time.Duration) http.Handler {
	return octmw.TimeoutExceptLongRunning(next, d)
}
func SkipRequestTimeout(path string) bool { return octmw.SkipRequestTimeout(path) }
func ResearchPolicy(cfg *config.Config) gin.HandlerFunc {
	return octmw.ResearchPolicy(cfg, retention.Tracker())
}
