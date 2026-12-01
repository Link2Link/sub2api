package service

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

const (
	antigravityQuotaGroupGemini      = "gemini"
	antigravityQuotaGroupArgonPrefix = "gemini-argon"
	antigravityQuotaGroupThirdParty  = "3p"
)

// antigravityModelStatsReader reads per-model usage of one account; implemented by the
// usage log repository (the same optional interface DashboardService relies on).
type antigravityModelStatsReader interface {
	GetModelStatsWithFiltersBySource(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8, source string) ([]usagestats.ModelStat, error)
}

// antigravityQuotaWindowDuration returns the length of an Antigravity quota window, 0 if unknown.
func antigravityQuotaWindowDuration(window string) time.Duration {
	switch window {
	case "5h":
		return 5 * time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	default:
		return 0
	}
}

func isAntigravityArgonModel(model string) bool {
	normalized := normalizeAntigravityModelName(model)
	return normalized == "gemini-4-argon" || strings.HasPrefix(normalized, "gemini-4-argon-")
}

// antigravityModelInQuotaGroup reports whether a request for the upstream model draws on the
// quota group. separateArgon is set when the summary reports Argon as its own group (Pro plans);
// otherwise Argon shares the Gemini quota. Image models have their own per-model quota and belong
// to no group. Unknown groups match nothing, so they get no figures rather than wrong ones.
func antigravityModelInQuotaGroup(groupKey, model string, separateArgon bool) bool {
	normalized := normalizeAntigravityModelName(model)
	if normalized == "" {
		return false
	}
	if !strings.HasPrefix(normalized, "gemini-") {
		return groupKey == antigravityQuotaGroupThirdParty
	}
	if isAntigravityGeminiImageModel(normalized) {
		return false
	}
	argon := isAntigravityArgonModel(normalized)
	switch {
	case groupKey == antigravityQuotaGroupGemini:
		return !argon || !separateArgon
	case strings.HasPrefix(groupKey, antigravityQuotaGroupArgonPrefix):
		return argon
	default:
		return false
	}
}

// sumAntigravityGroupWindowStats adds up the per-model usage of the group's models.
func sumAntigravityGroupWindowStats(groupKey string, models []usagestats.ModelStat, separateArgon bool) *WindowStats {
	stats := &WindowStats{}
	for _, m := range models {
		if !antigravityModelInQuotaGroup(groupKey, m.Model, separateArgon) {
			continue
		}
		stats.Requests += m.Requests
		stats.Tokens += m.TotalTokens
		stats.Cost += m.AccountCost
		stats.StandardCost += m.Cost
		stats.UserCost += m.ActualCost
	}
	return stats
}

// addAntigravityQuotaWindowStats fills every quota window with the local usage of its group's
// models since the window started (reset time minus window length). Together with the window's
// utilization it gives the estimated cost of the whole window. Called when the quota is fetched,
// so the figures are cached with, and taken at the same moment as, the utilization they pair with.
// Windows without a known start keep nil stats; a failed query only drops that window's stats.
func (s *AccountUsageService) addAntigravityQuotaWindowStats(ctx context.Context, accountID int64, groups []*AntigravityQuotaGroup, now time.Time) {
	if s == nil || s.usageLogRepo == nil || len(groups) == 0 {
		return
	}
	reader, ok := s.usageLogRepo.(antigravityModelStatsReader)
	if !ok {
		return
	}

	separateArgon := false
	for _, group := range groups {
		if group != nil && strings.HasPrefix(group.Key, antigravityQuotaGroupArgonPrefix) {
			separateArgon = true
		}
	}

	// Windows that started at the same moment share one query.
	type startQuery struct {
		models []usagestats.ModelStat
		err    error
	}
	queries := make(map[int64]*startQuery)
	for _, group := range groups {
		if group == nil {
			continue
		}
		for _, window := range group.Windows {
			if window == nil || window.ResetsAt == nil || !now.Before(*window.ResetsAt) {
				continue
			}
			duration := antigravityQuotaWindowDuration(window.Window)
			if duration == 0 {
				continue
			}
			start := window.ResetsAt.Add(-duration)
			if start.After(now) {
				continue
			}
			key := start.UnixNano()
			query, done := queries[key]
			if !done {
				models, err := reader.GetModelStatsWithFiltersBySource(ctx, start, now, 0, 0, accountID, 0, nil, nil, nil, usagestats.ModelSourceUpstream)
				if err != nil {
					slog.Warn("failed to get antigravity quota window stats", "account_id", accountID, "window_start", start, "error", err)
				}
				query = &startQuery{models: models, err: err}
				queries[key] = query
			}
			if query.err != nil {
				continue
			}
			window.WindowStats = sumAntigravityGroupWindowStats(group.Key, query.models, separateArgon)
		}
	}
}
