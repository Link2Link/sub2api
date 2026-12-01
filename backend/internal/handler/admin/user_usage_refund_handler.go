package admin

import (
	"context"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// SetUsageRefundService 注入用量返还服务（由 ProvideAdminHandlers 调用，避免改动构造函数签名）。
func (h *UserHandler) SetUsageRefundService(svc *service.UsageRefundService) {
	h.usageRefundService = svc
}

// UsageRefundRequest 执行用量返还请求。
// range_end 必须原样回传预览响应中的 range_end，保证执行范围与预览一致。
type UsageRefundRequest struct {
	PeriodDays   int       `json:"period_days"`
	RangeEnd     time.Time `json:"range_end"`
	GroupIDs     []int64   `json:"group_ids"`
	Models       []string  `json:"models"`
	RatioPercent int       `json:"ratio_percent"`
	Notes        string    `json:"notes"`
}

// UsageRefundResponse 返还单。不含前后余额：余额读取由 users.balance.read 单独授权。
type UsageRefundResponse struct {
	ID             int64     `json:"id"`
	UserID         int64     `json:"user_id"`
	PeriodDays     int       `json:"period_days"`
	RangeStart     time.Time `json:"range_start"`
	RangeEnd       time.Time `json:"range_end"`
	GroupIDs       []int64   `json:"group_ids"`
	Models         []string  `json:"models"`
	RatioPercent   int       `json:"ratio_percent"`
	RequestCount   int64     `json:"request_count"`
	ConsumedAmount float64   `json:"consumed_amount"`
	RefundAmount   float64   `json:"refund_amount"`
	OperatorUserID *int64    `json:"operator_user_id"`
	Notes          string    `json:"notes"`
	CreatedAt      time.Time `json:"created_at"`
}

// UsageRefundBreakdownItemResponse 预览明细行。
type UsageRefundBreakdownItemResponse struct {
	GroupID          int64   `json:"group_id"`
	GroupName        string  `json:"group_name"`
	Model            string  `json:"model"`
	RefundableCount  int64   `json:"refundable_count"`
	RefundableAmount float64 `json:"refundable_amount"`
	RefundedCount    int64   `json:"refunded_count"`
	RefundedAmount   float64 `json:"refunded_amount"`
}

// UsageRefundPreviewResponse 返还预览。
type UsageRefundPreviewResponse struct {
	UserID        int64                              `json:"user_id"`
	PeriodDays    int                                `json:"period_days"`
	PeriodOptions []int                              `json:"period_options"`
	Timezone      string                             `json:"timezone"`
	RangeStart    time.Time                          `json:"range_start"`
	RangeEnd      time.Time                          `json:"range_end"`
	Items         []UsageRefundBreakdownItemResponse `json:"items"`
	Truncated     bool                               `json:"truncated"`
	RecentRefunds []UsageRefundResponse              `json:"recent_refunds"`
}

// PreviewUsageRefund 预览用户在自然日时段内可返还的余额计费消耗。
// GET /api/v1/admin/users/:id/usage-refund/preview?period_days=1|3|7
func (h *UserHandler) PreviewUsageRefund(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}
	periodDays, err := strconv.Atoi(c.DefaultQuery("period_days", "1"))
	if err != nil {
		response.ErrorFrom(c, service.ErrUsageRefundInvalidPeriod)
		return
	}
	if h.usageRefundService == nil {
		response.ErrorFrom(c, service.ErrUsageRefundUnavailable)
		return
	}

	preview, err := h.usageRefundService.Preview(c.Request.Context(), userID, periodDays)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, usageRefundPreviewResponseFromService(preview))
}

// ApplyUsageRefund 执行用量返还：把预览范围内（可按分组/模型筛选、按比例）未返还过的余额计费消耗退回余额。
// POST /api/v1/admin/users/:id/usage-refund
func (h *UserHandler) ApplyUsageRefund(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	var req UsageRefundRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if h.usageRefundService == nil {
		response.ErrorFrom(c, service.ErrUsageRefundUnavailable)
		return
	}

	var operatorUserID int64
	if subject, ok := middleware.GetAuthSubjectFromContext(c); ok {
		operatorUserID = subject.UserID
	}

	idempotencyPayload := struct {
		UserID int64              `json:"user_id"`
		Body   UsageRefundRequest `json:"body"`
	}{
		UserID: userID,
		Body:   req,
	}
	executeAdminIdempotentJSON(c, "admin.users.usage_refund.apply", idempotencyPayload, service.DefaultWriteIdempotencyTTL(), func(ctx context.Context) (any, error) {
		refund, execErr := h.usageRefundService.Apply(ctx, service.UsageRefundApplyInput{
			UserID:         userID,
			PeriodDays:     req.PeriodDays,
			RangeEnd:       req.RangeEnd,
			GroupIDs:       req.GroupIDs,
			Models:         req.Models,
			RatioPercent:   req.RatioPercent,
			Notes:          req.Notes,
			OperatorUserID: operatorUserID,
		})
		if execErr != nil {
			return nil, execErr
		}
		return usageRefundResponseFromService(refund), nil
	})
}

func usageRefundResponseFromService(refund *service.UsageRefund) UsageRefundResponse {
	if refund == nil {
		return UsageRefundResponse{GroupIDs: []int64{}, Models: []string{}}
	}
	groupIDs := refund.GroupIDs
	if groupIDs == nil {
		groupIDs = []int64{}
	}
	models := refund.Models
	if models == nil {
		models = []string{}
	}
	return UsageRefundResponse{
		ID:             refund.ID,
		UserID:         refund.UserID,
		PeriodDays:     refund.PeriodDays,
		RangeStart:     refund.RangeStart,
		RangeEnd:       refund.RangeEnd,
		GroupIDs:       groupIDs,
		Models:         models,
		RatioPercent:   refund.RatioPercent,
		RequestCount:   refund.RequestCount,
		ConsumedAmount: refund.ConsumedAmount,
		RefundAmount:   refund.RefundAmount,
		OperatorUserID: refund.OperatorUserID,
		Notes:          refund.Notes,
		CreatedAt:      refund.CreatedAt,
	}
}

func usageRefundPreviewResponseFromService(preview *service.UsageRefundPreview) UsageRefundPreviewResponse {
	out := UsageRefundPreviewResponse{
		PeriodOptions: service.UsageRefundPeriodDays(),
		Items:         []UsageRefundBreakdownItemResponse{},
		RecentRefunds: []UsageRefundResponse{},
	}
	if preview == nil {
		return out
	}
	out.UserID = preview.UserID
	out.PeriodDays = preview.PeriodDays
	out.Timezone = preview.Timezone
	out.RangeStart = preview.RangeStart
	out.RangeEnd = preview.RangeEnd
	out.Truncated = preview.Truncated
	for _, item := range preview.Items {
		out.Items = append(out.Items, UsageRefundBreakdownItemResponse(item))
	}
	for i := range preview.RecentRefunds {
		out.RecentRefunds = append(out.RecentRefunds, usageRefundResponseFromService(&preview.RecentRefunds[i]))
	}
	return out
}
