package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func registerRequestTraceRoutes(api *gin.RouterGroup) {
	trace := api.Group("/trace")
	trace.Use(middleware.AdminAuth(), middleware.SessionCookieOriginGuard(), middleware.DisableCache(), middleware.CriticalRateLimit())
	trace.POST("/stats", controller.GetRequestTraceStats)
	trace.POST("/requests", controller.GetRequestTraces)
	trace.POST("/detail", controller.GetRequestTraceDetail)
}
