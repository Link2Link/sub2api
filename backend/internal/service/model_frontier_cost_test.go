package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type frontierGroupAccessStub struct {
	groups []Group
	rates  map[int64]float64
}

func (a frontierGroupAccessStub) GetAvailableGroups(context.Context, int64) ([]Group, error) {
	return a.groups, nil
}
func (a frontierGroupAccessStub) GetUserGroupRates(context.Context, int64) (map[int64]float64, error) {
	return a.rates, nil
}

func TestModelFrontierPrivateGroupQuotes(t *testing.T) {
	at := time.Now()
	billing := NewBillingService(nil, nil)
	svc := &ModelFrontierService{now: func() time.Time { return at }, billing: billing, resolver: NewModelPricingResolver(nil, billing), statsRepo: &frontierStatsRepoStub{}}
	mix := standardFrontierMix()
	require.Equal(t, 100, mix.Input+mix.Output+mix.CacheRead+mix.CacheWrite)
	snap := &ModelFrontierResponse{CostMix: mix, Points: []ModelFrontierPoint{
		{Model: "gpt-6.2-sol", Requests: 20, ActualCost: 39, costEligible: true, seenGroups: map[int64]bool{1: true, 2: true}},
		{Model: "gpt-6.2-astra", Requests: 100, ActualCost: 3, costEligible: true, seenGroups: map[int64]bool{1: true}},
	}}
	svc.cache.Store("7d", &cachedModelFrontier{resp: snap, expiresAt: at.Add(time.Hour)})
	g := Group{ID: 1, Name: "OpenAI", Platform: PlatformOpenAI, RateMultiplier: .1}
	a := frontierGroupAccessStub{groups: []Group{g}}
	resp, err := svc.GetUserFrontier(context.Background(), "7d", false, 1, a)
	require.NoError(t, err)
	for i, want := range []float64{.178, .712} {
		require.Len(t, resp.Points[i].GroupCosts, 1)
		require.InDelta(t, want, resp.Points[i].GroupCosts[0].CostPerMillion, 1e-10)
		require.Zero(t, resp.Points[i].ActualCost)
	}
	a.rates = map[int64]float64{1: .02}
	custom, err := svc.GetUserFrontier(context.Background(), "7d", false, 2, a)
	require.NoError(t, err)
	require.InDelta(t, .0356, custom.Points[0].GroupCosts[0].CostPerMillion, 1e-10)
	require.InDelta(t, .178, resp.Points[0].GroupCosts[0].CostPerMillion, 1e-10)
	require.Empty(t, snap.Points[0].GroupCosts)
	noGroups, err := svc.GetUserFrontier(context.Background(), "7d", false, 3, frontierGroupAccessStub{})
	require.NoError(t, err)
	require.Empty(t, noGroups.Points[0].GroupCosts)
}

func TestModelFrontierGroupPriceOverrides(t *testing.T) {
	billing := NewBillingService(nil, nil)
	svc := &ModelFrontierService{billing: billing, resolver: NewModelPricingResolver(nil, billing)}
	in, out, free := 4e-6, 12e-6, 0.0
	group := &Group{ID: 10, ModelPricing: []ChannelModelPricing{{Models: []string{"gpt-6.2-sol"}, InputPrice: &in, OutputPrice: &out, CacheReadPrice: &free, CacheWritePrice: &free, ReasoningEffortMultipliers: map[string]float64{"max": 2}}}}
	p := &ModelFrontierPoint{Model: "gpt-6.2-sol", ScoreReasoningEffort: "max"}
	q := svc.quoteGroupCost(context.Background(), group, p, .1, standardFrontierMix(), time.Now())
	require.NotNil(t, q)
	require.InDelta(t, (.30*4+.10*12)*2*.1, q.CostPerMillion, 1e-10)
	// 向后兼容：仅填 ReasoningEffort 时仍生效。
	qFallback := svc.quoteGroupCost(context.Background(), group, &ModelFrontierPoint{Model: "gpt-6.2-sol", ReasoningEffort: "max"}, .1, standardFrontierMix(), time.Now())
	require.NotNil(t, qFallback)
	require.InDelta(t, q.CostPerMillion, qFallback.CostPerMillion, 1e-10)
	group.ModelPricing[0].BillingMode = BillingModePerRequest
	require.Nil(t, svc.quoteGroupCost(context.Background(), group, p, .1, standardFrontierMix(), time.Now()))
}
