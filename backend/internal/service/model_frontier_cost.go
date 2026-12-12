package service

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"
)

// A repeatable 10k-token request, scaled to a million after pricing. Pricing
// one giant request would accidentally select long-context tiers.
type frontierCostMix struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cache_read"`
	CacheWrite int `json:"cache_write"`
}

func standardFrontierMix() frontierCostMix {
	return frontierCostMix{Input: 30, Output: 10, CacheRead: 55, CacheWrite: 5}
}

type frontierGroupCost struct {
	GroupID        int64   `json:"group_id"`
	GroupName      string  `json:"group_name"`
	RateMultiplier float64 `json:"rate_multiplier"` // user/group rate including the group peak factor
	CostPerMillion float64 `json:"cost_per_million_tokens"`
}

type frontierUserGroups interface {
	GetAvailableGroups(context.Context, int64) ([]Group, error)
	GetUserGroupRates(context.Context, int64) (map[int64]float64, error)
}

// GetUserFrontier adds private quotes only to the per-request copy. Neither
// the shared window cache nor the AA/TPS aggregation is keyed by user.
func (s *ModelFrontierService) GetUserFrontier(ctx context.Context, window string, admin bool, userID int64, access frontierUserGroups) (*ModelFrontierResponse, error) {
	resp, err := s.GetFrontier(ctx, window, admin)
	if err != nil {
		return nil, err
	}
	groups, err := access.GetAvailableGroups(ctx, userID)
	if err != nil {
		return nil, err
	}
	rates, err := access.GetUserGroupRates(ctx, userID)
	if err != nil {
		return nil, err
	}
	at := s.now()
	for i := range groups {
		group := &groups[i]
		rate, ok := rates[group.ID]
		if !ok {
			rate = group.RateMultiplier
		}
		rate *= group.PeakMultiplierAt(at)
		platforms := map[string]string{}
		if channels := s.resolver.channelService; channels != nil {
			channel, err := channels.GetChannelForGroup(ctx, group.ID)
			if err != nil {
				return nil, err
			}
			for _, m := range channel.SupportedModels() {
				if isPlatformPricingMatch(group.Platform, m.Platform) {
					platforms[strings.ToLower(m.Name)] = m.Platform
				}
			}
		}
		for j := range resp.Points {
			p := &resp.Points[j]
			if !p.costEligible {
				continue
			}
			platform := platforms[strings.ToLower(p.Model)]
			if platform == "" {
				if !p.seenGroups[group.ID] && matchGroupModelPricing(group, p.Model) == nil {
					continue
				}
				platform = group.Platform
			}
			if quote := s.quoteGroupCost(WithResolvedTargetPlatform(ctx, platform), group, p, rate, resp.CostMix, at); quote != nil {
				p.GroupCosts = append(p.GroupCosts, *quote)
			}
		}
	}
	for i := range resp.Points {
		costs := resp.Points[i].GroupCosts
		sort.Slice(costs, func(i, j int) bool {
			if costs[i].CostPerMillion == costs[j].CostPerMillion {
				return costs[i].GroupID < costs[j].GroupID
			}
			return costs[i].CostPerMillion < costs[j].CostPerMillion
		})
	}
	return resp, nil
}

func (s *ModelFrontierService) quoteGroupCost(ctx context.Context, group *Group, point *ModelFrontierPoint, rate float64, mix frontierCostMix, at time.Time) *frontierGroupCost {
	model := point.Model
	if channels := s.resolver.channelService; channels != nil {
		mapping := channels.ResolveChannelMapping(ctx, group.ID, model)
		// Estimate the mapped route at the standard tier. The actual upstream response
		// is unavailable until a request completes.
		if mapping.BillingModelSource != BillingModelSourceRequested && mapping.MappedModel != "" {
			model = mapping.MappedModel
		}
		if channels.IsModelRestricted(ctx, group.ID, model) {
			return nil
		}
	}
	resolved := s.resolver.Resolve(ctx, PricingInput{Model: model, Group: group, GroupID: &group.ID})
	if resolved.Mode != BillingModeToken {
		return nil
	}
	tokens := UsageTokens{InputTokens: 100 * mix.Input, OutputTokens: 100 * mix.Output, CacheReadTokens: 100 * mix.CacheRead, CacheCreationTokens: 100 * mix.CacheWrite}
	pricingContext := 1
	if resolved.longContextPricingEnabled {
		pricingContext = tokens.InputTokens + tokens.CacheReadTokens + tokens.CacheCreationTokens
	}
	price := s.resolver.GetIntervalPricing(resolved, pricingContext)
	if price == nil {
		return nil
	}
	explicit := explicitContextPricingFields(resolved, pricingContext)
	if !s.billing.HasIdentifiedTokenPricing(model) && (!explicit.input || !explicit.output) {
		return nil
	}
	card := s.billing.pricingService.GetIdentifiedModelPricing(model)
	if price.CacheReadPricePerToken == 0 && !explicit.cacheRead && (card == nil || !card.CacheReadInputTokenCostExplicit) {
		tokens.InputTokens += tokens.CacheReadTokens
		tokens.CacheReadTokens = 0
	}
	if price.CacheCreationPricePerToken == 0 && !explicit.cacheWrite && !price.CacheCreationPriceExplicit && (card == nil || !card.CacheCreationInputTokenCostExplicit) {
		tokens.InputTokens += tokens.CacheCreationTokens
		tokens.CacheCreationTokens = 0
	}
	effort := point.ScoreReasoningEffort
	if effort == "" {
		effort = point.ReasoningEffort
	}
	bd, err := s.billing.CalculateTokenCostForRequest(TokenCostRequest{Ctx: ctx, Model: model, Group: group, Tokens: tokens, RateMultiplier: rate, PricingAt: at, ReasoningEffort: effort, Resolver: s.resolver, Resolved: resolved})
	if err != nil || bd == nil {
		return nil
	}
	cost := 100 * bd.ActualCost
	if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return nil
	}
	return &frontierGroupCost{GroupID: group.ID, GroupName: group.Name, RateMultiplier: rate, CostPerMillion: cost}
}
