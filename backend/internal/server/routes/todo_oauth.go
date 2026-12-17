package routes

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	ratelimit "github.com/Wei-Shaw/sub2api/internal/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

// Registration is opt-in. A calendar token is never a web, management,
// MCP or MeteorAgent session.
func RegisterTodoOAuth(v1 *gin.RouterGroup, oauth *handler.TodoOAuth, cache *redis.Client, jwt middleware.JWTAuthMiddleware, audit middleware.AuditLogMiddleware, settings *service.SettingService, panel *middleware.PanelRateLimiter) {
	limit := ratelimit.NewRateLimiter(cache)
	public := v1.Group("/todo/oauth", func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Next() })
	public.POST("/token", limit.LimitWithOptions("todo-token", 60, time.Minute, mcpRateLimitOptions), oauth.Token)
	public.POST("/revoke", limit.LimitWithOptions("todo-revoke", 60, time.Minute, mcpRateLimitOptions), oauth.Revoke)
	public.GET("/status", limit.LimitWithOptions("todo-status", 120, time.Minute, mcpRateLimitOptions), oauth.Status)
	browser := v1.Group("/user/todo", gin.HandlerFunc(jwt), middleware.BackendModeUserGuard(settings), panel.Global())
	browser.POST("/options", limit.LimitWithOptions("todo-options", 60, time.Minute, mcpRateLimitOptions), oauth.Options)
	browser.POST("/decision", limit.LimitWithOptions("todo-decision", 20, time.Minute, mcpRateLimitOptions), gin.HandlerFunc(audit), oauth.Decide)
}
