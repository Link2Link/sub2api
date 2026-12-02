package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type usageRefundHandlerRepoStub struct {
	cmds     []*service.UsageRefundCommand
	applyErr error
}

func (s *usageRefundHandlerRepoStub) ListBreakdown(context.Context, int64, time.Time, time.Time, int) ([]service.UsageRefundBreakdownItem, bool, error) {
	return []service.UsageRefundBreakdownItem{{GroupID: 3, GroupName: "Claude", Model: "claude-sonnet", RefundableCount: 4, RefundableAmount: 1.5}}, false, nil
}

func (s *usageRefundHandlerRepoStub) ListRecentByUser(context.Context, int64, int) ([]service.UsageRefund, error) {
	return nil, nil
}

func (s *usageRefundHandlerRepoStub) Apply(_ context.Context, cmd *service.UsageRefundCommand) (*service.UsageRefund, error) {
	s.cmds = append(s.cmds, cmd)
	if s.applyErr != nil {
		return nil, s.applyErr
	}
	before, after := 1.0, 1.75
	return &service.UsageRefund{
		ID: 11, UserID: cmd.UserID, PeriodDays: cmd.PeriodDays, RangeStart: cmd.RangeStart, RangeEnd: cmd.RangeEnd,
		GroupIDs: cmd.GroupIDs, Models: cmd.Models, RatioPercent: cmd.RatioPercent, RequestCount: 4,
		ConsumedAmount: 1.5, RefundAmount: 0.75, BalanceBefore: &before, BalanceAfter: &after,
		OperatorUserID: cmd.OperatorUserID, Notes: cmd.Notes,
	}, nil
}

func setupUsageRefundRouter(repo service.UsageRefundRepository, withService bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h := NewUserHandler(newStubAdminService(), nil, nil, nil, nil, nil, nil)
	if withService {
		h.SetUsageRefundService(service.NewUsageRefundService(repo, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}))
	}
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
		c.Next()
	})
	router.GET("/api/v1/admin/users/:id/usage-refund/preview", h.PreviewUsageRefund)
	router.POST("/api/v1/admin/users/:id/usage-refund", h.ApplyUsageRefund)
	return router
}

func decodeUsageRefundBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body
}

func TestUsageRefundHandler_PreviewThenApplyRoundTripsRangeEnd(t *testing.T) {
	repo := &usageRefundHandlerRepoStub{}
	router := setupUsageRefundRouter(repo, true)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/users/7/usage-refund/preview?period_days=3", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var preview struct {
		Data UsageRefundPreviewResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &preview))
	require.Equal(t, int64(7), preview.Data.UserID)
	require.Equal(t, 3, preview.Data.PeriodDays)
	require.Equal(t, []int{1, 3, 7}, preview.Data.PeriodOptions)
	require.Len(t, preview.Data.Items, 1)
	require.Equal(t, "Claude", preview.Data.Items[0].GroupName)
	require.NotNil(t, preview.Data.RecentRefunds)
	require.True(t, preview.Data.RangeStart.Before(preview.Data.RangeEnd))
	// 预览不下发余额
	require.NotContains(t, rec.Body.String(), "balance")

	payload, err := json.Marshal(map[string]any{
		"period_days":   3,
		"range_end":     preview.Data.RangeEnd,
		"group_ids":     []int64{3},
		"models":        []string{"claude-sonnet"},
		"ratio_percent": 50,
		"notes":         "outage",
	})
	require.NoError(t, err)
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/7/usage-refund", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Len(t, repo.cmds, 1)
	cmd := repo.cmds[0]
	require.Equal(t, int64(7), cmd.UserID)
	require.True(t, cmd.RangeEnd.Equal(preview.Data.RangeEnd), "apply must reuse the previewed range_end")
	require.True(t, cmd.RangeStart.Equal(preview.Data.RangeStart), "apply must derive the same range_start")
	require.Equal(t, []int64{3}, cmd.GroupIDs)
	require.Equal(t, []string{"claude-sonnet"}, cmd.Models)
	require.Equal(t, 50, cmd.RatioPercent)
	require.NotNil(t, cmd.OperatorUserID)
	require.Equal(t, int64(42), *cmd.OperatorUserID)

	body := decodeUsageRefundBody(t, rec)
	data, ok := body["data"].(map[string]any)
	require.True(t, ok)
	require.InDelta(t, 0.75, data["refund_amount"], 1e-9)
	require.InDelta(t, 4, data["request_count"], 1e-9)
	// 执行响应同样不含前后余额
	require.NotContains(t, rec.Body.String(), "balance")
}

func TestUsageRefundHandler_ErrorMapping(t *testing.T) {
	t.Run("invalid period", func(t *testing.T) {
		router := setupUsageRefundRouter(&usageRefundHandlerRepoStub{}, true)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/users/7/usage-refund/preview?period_days=abc", nil))
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, "USAGE_REFUND_INVALID_PERIOD", decodeUsageRefundBody(t, rec)["reason"])
	})

	t.Run("nothing to refund", func(t *testing.T) {
		router := setupUsageRefundRouter(&usageRefundHandlerRepoStub{applyErr: service.ErrUsageRefundNothingToRefund}, true)
		payload := []byte(`{"period_days":1,"range_end":"` + time.Now().Format(time.RFC3339Nano) + `","ratio_percent":100}`)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/7/usage-refund", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, "USAGE_REFUND_NOTHING_TO_REFUND", decodeUsageRefundBody(t, rec)["reason"])
	})

	t.Run("expired preview", func(t *testing.T) {
		repo := &usageRefundHandlerRepoStub{}
		router := setupUsageRefundRouter(repo, true)
		payload := []byte(`{"period_days":1,"range_end":"` + time.Now().Add(-time.Hour).Format(time.RFC3339Nano) + `","ratio_percent":100}`)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/7/usage-refund", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusConflict, rec.Code)
		require.Equal(t, "USAGE_REFUND_PREVIEW_EXPIRED", decodeUsageRefundBody(t, rec)["reason"])
		require.Empty(t, repo.cmds)
	})

	t.Run("malformed range_end", func(t *testing.T) {
		router := setupUsageRefundRouter(&usageRefundHandlerRepoStub{}, true)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/7/usage-refund", bytes.NewReader([]byte(`{"period_days":1,"range_end":"yesterday","ratio_percent":100}`)))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("service not wired", func(t *testing.T) {
		router := setupUsageRefundRouter(nil, false)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/users/7/usage-refund/preview?period_days=1", nil))
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, "USAGE_REFUND_UNAVAILABLE", decodeUsageRefundBody(t, rec)["reason"])
	})
}
