package usagestats

import "time"

// ModelEffortKey identifies one (requested model, reasoning effort) bucket used by
// the model frontier charts. Effort is the normalized forwarded reasoning effort
// (lower-cased; empty string when the request carried none).
type ModelEffortKey struct {
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
}

// ModelFrontierCostStat is the platform-wide cost aggregate of one
// (model, reasoning effort) bucket inside a time window.
//
// BilledRequests / BilledTokens / ActualCost only count rows that were actually
// charged to the user (actual_cost > 0), so failed-billing placeholders and free
// traffic do not drag the per-token price towards zero. Requests counts every
// text-token request of the bucket. DecayedRequests weights each request by
// exponential time decay relative to the window end, and LastUsedAt records the
// newest request timestamp in the bucket for idle-expiry checks.
type ModelFrontierCostStat struct {
	ModelEffortKey
	Requests        int64      `json:"requests"`
	BilledRequests  int64      `json:"billed_requests"`
	BilledTokens    int64      `json:"billed_tokens"`
	ActualCost      float64    `json:"actual_cost"`
	GroupIDs        []int64    `json:"-"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`
	DecayedRequests float64    `json:"decayed_requests"`
}

// ModelFrontierTPSStat is the average end-to-end output TPS over the most recent
// N valid samples of one (model, reasoning effort) bucket.
type ModelFrontierTPSStat struct {
	ModelEffortKey
	SampleCount  int64    `json:"sample_count"`
	AvgOutputTPS *float64 `json:"avg_output_tps,omitempty"`
}
