package handler

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// SetModelFrontierService 注入模型评测服务（wire 通过 ProvideHandlers 调用）。
func (h *UsageHandler) SetModelFrontierService(svc *service.ModelFrontierService) {
	h.modelFrontier = svc
}

// ModelFrontier 返回全站模型评测（成本/速度 vs 智能）。返回当前用户可绑定分组的折后报价。
// GET /api/v1/usage/model-frontier?window=7d
func (h *UsageHandler) ModelFrontier(c *gin.Context) {
	if h.modelFrontier == nil {
		response.Error(c, http.StatusServiceUnavailable, "Model frontier service not available")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "Authentication required")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	resp, err := h.modelFrontier.GetUserFrontier(c.Request.Context(), c.Query("window"), false, subject.UserID, h.apiKeyService)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, resp)
}
