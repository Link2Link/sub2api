package domain

// WindowStats 窗口期统计（某账号自窗口开始以来的本地用量）。
//
// 放在 domain 是因为 AntigravityQuotaWindow（同在 domain，供渠道监控快照序列化）引用它；
// service 通过类型别名 service.WindowStats 继续使用。
//
// cost: 账号口径费用（total_cost * account_rate_multiplier）
// standard_cost: 标准费用（total_cost，不含倍率）
// user_cost: 用户/API Key 口径费用（actual_cost，受分组倍率影响）
type WindowStats struct {
	Requests     int64   `json:"requests"`
	Tokens       int64   `json:"tokens"`
	Cost         float64 `json:"cost"`
	StandardCost float64 `json:"standard_cost"`
	UserCost     float64 `json:"user_cost"`
	// UpstreamErrors 仅今日统计填充；运维监控关闭时为 nil。
	UpstreamErrors *int64 `json:"upstream_errors,omitempty"`
}
