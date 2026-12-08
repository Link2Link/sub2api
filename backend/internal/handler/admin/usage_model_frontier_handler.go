package admin

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// SetModelFrontierService 注入模型评测服务（wire 通过 ProvideAdminHandlers 调用）。
func (h *UsageHandler) SetModelFrontierService(svc *service.ModelFrontierService) {
	h.modelFrontier = svc
}

func (h *UsageHandler) modelFrontierAvailable(c *gin.Context) bool {
	if h.modelFrontier == nil {
		response.Error(c, http.StatusServiceUnavailable, "Model frontier service not available")
		return false
	}
	return true
}

// ModelFrontier 返回全站模型评测（含请求量/费用与未匹配模型诊断）。
// GET /api/v1/admin/usage/model-frontier?window=7d
func (h *UsageHandler) ModelFrontier(c *gin.Context) {
	if !h.modelFrontierAvailable(c) {
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "Authentication required")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	resp, err := h.modelFrontier.GetUserFrontier(c.Request.Context(), c.Query("window"), true, subject.UserID, h.apiKeyService)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, resp)
}

// GetModelFrontierConfig 返回 Artificial Analysis 数据源配置（不回显 API Key）。
// GET /api/v1/admin/usage/model-frontier/config
func (h *UsageHandler) GetModelFrontierConfig(c *gin.Context) {
	if !h.modelFrontierAvailable(c) {
		return
	}
	view, err := h.modelFrontier.GetConfig(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// UpdateModelFrontierConfig 保存 API Key 与别名规则；API Key 变更时立即尝试拉取一次。
// PUT /api/v1/admin/usage/model-frontier/config
func (h *UsageHandler) UpdateModelFrontierConfig(c *gin.Context) {
	if !h.modelFrontierAvailable(c) {
		return
	}
	var req service.ModelFrontierConfigUpdate
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	view, err := h.modelFrontier.UpdateConfig(c.Request.Context(), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

// RefreshModelFrontierSource 立即重新拉取 Artificial Analysis 目录。
// POST /api/v1/admin/usage/model-frontier/refresh
func (h *UsageHandler) RefreshModelFrontierSource(c *gin.Context) {
	if !h.modelFrontierAvailable(c) {
		return
	}
	view, err := h.modelFrontier.RefreshSource(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}
