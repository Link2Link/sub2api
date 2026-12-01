package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// 用量返还：管理员把用户在站点时区自然日时段内「余额计费」的消耗退回余额。
//
// 时段 = [截止日 00:00 - (period_days-1) 天, 截止时刻)，截止时刻取预览时刻；执行时
// 回传预览的截止时刻，保证「所见即所退」。每条用量记录最多返还一次（由
// usage_refund_items 主键保证），与时段、筛选、比例无关。

const (
	// UsageRefundMaxRatioPercent 返还比例上限（全额）。
	UsageRefundMaxRatioPercent = 100

	// usageRefundPreviewMaxAge 预览截止时刻的有效期，超时需重新预览。
	usageRefundPreviewMaxAge = 30 * time.Minute
	// usageRefundPreviewMaxSkew 容忍多实例之间的时钟偏差。
	usageRefundPreviewMaxSkew = time.Minute
	// usageRefundBreakdownLimit 预览「分组 × 模型」明细的最大行数。
	usageRefundBreakdownLimit = 500
	// usageRefundRecentLimit 预览附带的最近返还单数量。
	usageRefundRecentLimit = 10
	// usageRefundMaxFilterValues 单个筛选维度最多可选的值数量。
	usageRefundMaxFilterValues = 200
	// usageRefundMaxModelLen 与 usage_logs 模型列宽度对齐（requested_model/model 均 ≤ 100）。
	usageRefundMaxModelLen = 100
	// usageRefundMaxNotesRunes 备注最大长度。
	usageRefundMaxNotesRunes = 500
	// usageRefundCacheInvalidateTimeout 提交后缓存失效的独立超时。
	usageRefundCacheInvalidateTimeout = 5 * time.Second
)

// usageRefundPeriodDays 允许的返还时段（自然日天数）。
var usageRefundPeriodDays = []int{1, 3, 7}

var (
	ErrUsageRefundInvalidPeriod   = infraerrors.BadRequest("USAGE_REFUND_INVALID_PERIOD", "period_days must be one of 1, 3, 7")
	ErrUsageRefundInvalidRatio    = infraerrors.BadRequest("USAGE_REFUND_INVALID_RATIO", "ratio_percent must be an integer between 1 and 100")
	ErrUsageRefundInvalidFilter   = infraerrors.BadRequest("USAGE_REFUND_INVALID_FILTER", "invalid group or model filter")
	ErrUsageRefundPreviewExpired  = infraerrors.Conflict("USAGE_REFUND_PREVIEW_EXPIRED", "usage refund preview expired, please preview again")
	ErrUsageRefundNothingToRefund = infraerrors.Conflict("USAGE_REFUND_NOTHING_TO_REFUND", "no refundable usage in the selected range")
	ErrUsageRefundSimpleMode      = infraerrors.Conflict("USAGE_REFUND_UNAVAILABLE_IN_SIMPLE_MODE", "usage refund is unavailable in simple run mode")
	ErrUsageRefundUnavailable     = infraerrors.ServiceUnavailable("USAGE_REFUND_UNAVAILABLE", "usage refund service is unavailable")
)

// UsageRefund 一次已完成的用量返还（审计单）。
type UsageRefund struct {
	ID             int64
	UserID         int64
	PeriodDays     int
	RangeStart     time.Time
	RangeEnd       time.Time
	GroupIDs       []int64
	Models         []string
	RatioPercent   int
	RequestCount   int64
	ConsumedAmount float64 // 被返还的消耗合计（按比例前）
	RefundAmount   float64 // 实际退回余额的金额
	BalanceBefore  *float64
	BalanceAfter   *float64
	RedeemCodeID   *int64
	OperatorUserID *int64
	Notes          string
	CreatedAt      time.Time
}

// UsageRefundBreakdownItem 预览明细中的一行：时段内某分组 × 某请求模型的余额计费消耗。
type UsageRefundBreakdownItem struct {
	GroupID          int64 // 0 = 无分组
	GroupName        string
	Model            string
	RefundableCount  int64
	RefundableAmount float64
	RefundedCount    int64
	RefundedAmount   float64
}

// UsageRefundPreview 返还预览。
type UsageRefundPreview struct {
	UserID        int64
	PeriodDays    int
	Timezone      string
	RangeStart    time.Time
	RangeEnd      time.Time
	Items         []UsageRefundBreakdownItem
	Truncated     bool
	RecentRefunds []UsageRefund
}

// UsageRefundApplyInput 执行返还的输入（来自管理端请求）。
type UsageRefundApplyInput struct {
	UserID         int64
	PeriodDays     int
	RangeEnd       time.Time
	GroupIDs       []int64
	Models         []string
	RatioPercent   int
	Notes          string
	OperatorUserID int64
}

// UsageRefundCommand 已校验、已归一化的返还命令，由仓储层在单个事务内执行。
type UsageRefundCommand struct {
	UserID         int64
	PeriodDays     int
	RangeStart     time.Time
	RangeEnd       time.Time
	GroupIDs       []int64
	Models         []string
	RatioPercent   int
	Notes          string
	OperatorUserID *int64
	RedeemCode     string
}

// UsageRefundRepository 用量返还持久化。
type UsageRefundRepository interface {
	// ListBreakdown 按「分组 × 请求模型」汇总时段内的余额计费消耗（区分可返还 / 已返还），
	// 最多返回 limit 行；truncated 表示还有更多行。
	ListBreakdown(ctx context.Context, userID int64, start, end time.Time, limit int) (items []UsageRefundBreakdownItem, truncated bool, err error)
	// ListRecentByUser 返回用户最近的返还单（按创建时间倒序）。
	ListRecentByUser(ctx context.Context, userID int64, limit int) ([]UsageRefund, error)
	// Apply 在单个事务内认领待返还记录、写返还单、加余额、写余额流水。
	// 无可返还记录或返还金额为 0 时返回 ErrUsageRefundNothingToRefund 且不写入任何数据；
	// 用户不存在（或已删除）时返回 ErrUserNotFound。
	Apply(ctx context.Context, cmd *UsageRefundCommand) (*UsageRefund, error)
}

// UsageRefundService 用量返还服务。
type UsageRefundService struct {
	repo                 UsageRefundRepository
	userRepo             UserRepository
	billingCacheService  *BillingCacheService
	authCacheInvalidator APIKeyAuthCacheInvalidator
	cfg                  *config.Config

	now      func() time.Time
	location func() *time.Location
}

// NewUsageRefundService 创建用量返还服务。
func NewUsageRefundService(
	repo UsageRefundRepository,
	userRepo UserRepository,
	billingCacheService *BillingCacheService,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	cfg *config.Config,
) *UsageRefundService {
	return &UsageRefundService{
		repo:                 repo,
		userRepo:             userRepo,
		billingCacheService:  billingCacheService,
		authCacheInvalidator: authCacheInvalidator,
		cfg:                  cfg,
		now:                  time.Now,
		location:             timezone.Location,
	}
}

// UsageRefundPeriodDays 返回允许的返还时段天数（副本）。
func UsageRefundPeriodDays() []int {
	return slices.Clone(usageRefundPeriodDays)
}

// UsageRefundRangeStart 计算自然日时段起点：截止时刻在 loc 中所在日的 00:00，再往前推 periodDays-1 天。
func UsageRefundRangeStart(end time.Time, periodDays int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	local := end.In(loc)
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	return dayStart.AddDate(0, 0, -(periodDays - 1))
}

// Preview 预览用户在时段内可返还的余额计费消耗。
func (s *UsageRefundService) Preview(ctx context.Context, userID int64, periodDays int) (*UsageRefundPreview, error) {
	if err := s.checkAvailable(); err != nil {
		return nil, err
	}
	if !slices.Contains(usageRefundPeriodDays, periodDays) {
		return nil, ErrUsageRefundInvalidPeriod
	}
	if s.userRepo != nil {
		if _, err := s.userRepo.GetByID(ctx, userID); err != nil {
			return nil, err
		}
	}

	loc := s.loc()
	end := s.now().Truncate(time.Microsecond).In(loc)
	start := UsageRefundRangeStart(end, periodDays, loc)

	items, truncated, err := s.repo.ListBreakdown(ctx, userID, start, end, usageRefundBreakdownLimit)
	if err != nil {
		return nil, fmt.Errorf("list usage refund breakdown: %w", err)
	}
	recent, err := s.repo.ListRecentByUser(ctx, userID, usageRefundRecentLimit)
	if err != nil {
		return nil, fmt.Errorf("list recent usage refunds: %w", err)
	}
	if items == nil {
		items = []UsageRefundBreakdownItem{}
	}
	if recent == nil {
		recent = []UsageRefund{}
	}
	return &UsageRefundPreview{
		UserID:        userID,
		PeriodDays:    periodDays,
		Timezone:      loc.String(),
		RangeStart:    start,
		RangeEnd:      end,
		Items:         items,
		Truncated:     truncated,
		RecentRefunds: recent,
	}, nil
}

// Apply 执行返还：校验 → 认领 → 加余额 → 写流水（单事务），提交后失效余额相关缓存。
func (s *UsageRefundService) Apply(ctx context.Context, input UsageRefundApplyInput) (*UsageRefund, error) {
	cmd, err := s.buildCommand(input)
	if err != nil {
		return nil, err
	}

	refund, err := s.repo.Apply(ctx, cmd)
	if err != nil {
		return nil, err
	}

	s.invalidateBalanceCaches(ctx, cmd.UserID)
	logger.LegacyPrintf("service.usage_refund",
		"usage refund applied: refund_id=%d user_id=%d operator=%d period_days=%d range=[%s,%s) ratio=%d%% requests=%d consumed=%.8f refunded=%.8f",
		refund.ID, refund.UserID, input.OperatorUserID, refund.PeriodDays,
		refund.RangeStart.Format(time.RFC3339), refund.RangeEnd.Format(time.RFC3339),
		refund.RatioPercent, refund.RequestCount, refund.ConsumedAmount, refund.RefundAmount)
	return refund, nil
}

func (s *UsageRefundService) buildCommand(input UsageRefundApplyInput) (*UsageRefundCommand, error) {
	if err := s.checkAvailable(); err != nil {
		return nil, err
	}
	if input.UserID <= 0 {
		return nil, ErrUserNotFound
	}
	if !slices.Contains(usageRefundPeriodDays, input.PeriodDays) {
		return nil, ErrUsageRefundInvalidPeriod
	}
	if input.RatioPercent < 1 || input.RatioPercent > UsageRefundMaxRatioPercent {
		return nil, ErrUsageRefundInvalidRatio
	}
	if input.RangeEnd.IsZero() {
		return nil, ErrUsageRefundPreviewExpired
	}

	now := s.now()
	if input.RangeEnd.After(now.Add(usageRefundPreviewMaxSkew)) || input.RangeEnd.Before(now.Add(-usageRefundPreviewMaxAge)) {
		return nil, ErrUsageRefundPreviewExpired
	}

	groupIDs, err := normalizeUsageRefundGroupIDs(input.GroupIDs)
	if err != nil {
		return nil, err
	}
	models, err := normalizeUsageRefundModels(input.Models)
	if err != nil {
		return nil, err
	}

	loc := s.loc()
	end := input.RangeEnd.Truncate(time.Microsecond).In(loc)
	start := UsageRefundRangeStart(end, input.PeriodDays, loc)
	if !start.Before(end) {
		// 截止时刻恰为今天 00:00 且只返还今天：区间为空。
		return nil, ErrUsageRefundNothingToRefund
	}

	code, err := GenerateRedeemCode()
	if err != nil {
		return nil, fmt.Errorf("generate usage refund ledger code: %w", err)
	}

	cmd := &UsageRefundCommand{
		UserID:       input.UserID,
		PeriodDays:   input.PeriodDays,
		RangeStart:   start,
		RangeEnd:     end,
		GroupIDs:     groupIDs,
		Models:       models,
		RatioPercent: input.RatioPercent,
		Notes:        truncateUsageRefundNotes(input.Notes),
		RedeemCode:   code,
	}
	if input.OperatorUserID > 0 {
		operator := input.OperatorUserID
		cmd.OperatorUserID = &operator
	}
	return cmd, nil
}

func (s *UsageRefundService) checkAvailable() error {
	if s == nil || s.repo == nil {
		return ErrUsageRefundUnavailable
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return ErrUsageRefundSimpleMode
	}
	return nil
}

func (s *UsageRefundService) loc() *time.Location {
	if s.location != nil {
		if loc := s.location(); loc != nil {
			return loc
		}
	}
	return time.Local
}

// invalidateBalanceCaches 余额已在数据库提交，失效 API Key 认证快照与余额缓存，
// 使后续请求的余额预检立即看到返还后的余额（与 UpdateUserBalance 一致）。
func (s *UsageRefundService) invalidateBalanceCaches(ctx context.Context, userID int64) {
	cacheCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), usageRefundCacheInvalidateTimeout)
	defer cancel()
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(cacheCtx, userID)
	}
	if s.billingCacheService != nil {
		if err := s.billingCacheService.InvalidateUserBalance(cacheCtx, userID); err != nil {
			logger.LegacyPrintf("service.usage_refund", "invalidate user balance cache failed: user_id=%d err=%v", userID, err)
		}
	}
}

// normalizeUsageRefundGroupIDs 去重并升序；0 表示「无分组」，负数非法。
func normalizeUsageRefundGroupIDs(ids []int64) ([]int64, error) {
	if len(ids) > usageRefundMaxFilterValues {
		return nil, ErrUsageRefundInvalidFilter
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id < 0 {
			return nil, ErrUsageRefundInvalidFilter
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

// normalizeUsageRefundModels 去空白、去重并排序；空串忽略，超长非法。
func normalizeUsageRefundModels(models []string) ([]string, error) {
	if len(models) > usageRefundMaxFilterValues {
		return nil, ErrUsageRefundInvalidFilter
	}
	out := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if utf8.RuneCountInString(model) > usageRefundMaxModelLen {
			return nil, ErrUsageRefundInvalidFilter
		}
		if !slices.Contains(out, model) {
			out = append(out, model)
		}
	}
	slices.Sort(out)
	return out, nil
}

func truncateUsageRefundNotes(notes string) string {
	notes = strings.TrimSpace(notes)
	if utf8.RuneCountInString(notes) <= usageRefundMaxNotesRunes {
		return notes
	}
	return string([]rune(notes)[:usageRefundMaxNotesRunes])
}
