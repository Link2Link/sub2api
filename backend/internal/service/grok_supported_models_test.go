//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/stretchr/testify/require"
)

func TestBuiltinGrokSupportedModelsMatchesCatalogWithoutAliases(t *testing.T) {
	got := BuiltinGrokSupportedModels()

	require.Equal(t, GrokSupportedModelsSourceBuiltin, got.Source)
	require.Empty(t, got.FetchedAt)
	require.ElementsMatch(t, xai.DefaultModelIDs(), got.Models)
	for _, alias := range []string{"grok-latest", "grok-4.6-latest", "grok-build-latest", "composer-2.5", "grok-4.20-reasoning", "grok-imagine"} {
		require.NotContains(t, got.Models, alias)
	}
	requireGrokTextBeforeMedia(t, got.Models)
	require.Equal(t, "grok-4.7", got.Models[0])
	for _, required := range []string{"grok-4.7", "grok-4.7-build-fast", "grok-composer-2.5-fast"} {
		require.Contains(t, got.Models, required)
	}
	for _, retired := range []string{"grok-4.3", "grok-4.20-0309-reasoning", "grok-4.20-0309-non-reasoning", "grok-4.20-multi-agent-0309"} {
		require.NotContains(t, got.Models, retired)
	}
}

func TestResolveGrokSupportedModelsUsesFreshSameScopeSnapshot(t *testing.T) {
	scope := grokDiagnosticOfficialScope(t)
	fetched := time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC)
	snapshot := &GrokObservedModelsSnapshot{
		Models:    []string{" grok-4.6 ", "grok-zeta-preview", "grok-4.7", "grok-4.7", "", "grok-alpha-preview"},
		FetchedAt: fetched.Format(time.RFC3339Nano),
		Scope:     scope,
	}

	got := ResolveGrokSupportedModels(scope, snapshot, fetched.Add(time.Hour))

	require.Equal(t, GrokSupportedModelsSourceUpstream, got.Source)
	require.Equal(t, "2026-10-25T02:00:00Z", got.FetchedAt)
	require.Equal(t, "2026-10-25T08:00:00Z", got.ExpiresAt)
	require.Equal(t, []string{
		"grok-4.7",
		"grok-4.6",
		"grok-alpha-preview",
		"grok-zeta-preview",
		xai.DefaultImagineImageQualityModel,
		xai.DefaultImagineImageFastModel,
		xai.DefaultImagineImage20Model,
		xai.DefaultImagineVideoModel,
		xai.DefaultImagineVideo15Model,
	}, got.Models)
	// Built-in text models the upstream no longer lists are not offered.
	require.NotContains(t, got.Models, "grok-4.3")
	require.NotContains(t, got.Models, "grok-4.20-0309-reasoning")
}

func TestResolveGrokSupportedModelsFallsBackWhenSnapshotIsNotFresh(t *testing.T) {
	scope := grokDiagnosticOfficialScope(t)
	fetched := time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC)
	otherScope := mustGrokDiagnosticScope(t, 25, AccountTypeOAuth, "https://us-west-2.api.x.ai/v1/models")
	builtin := BuiltinGrokSupportedModels()

	cases := map[string]struct {
		current  *GrokCatalogScope
		snapshot *GrokObservedModelsSnapshot
		now      time.Time
	}{
		"missing snapshot": {current: scope, snapshot: nil, now: fetched},
		"stale":            {current: scope, snapshot: grokDiagnosticFreshSnapshot(scope, fetched), now: fetched.Add(grokObservedModelsTTL)},
		"source changed":   {current: otherScope, snapshot: grokDiagnosticFreshSnapshot(scope, fetched), now: fetched.Add(time.Minute)},
		"unknown scope":    {current: nil, snapshot: grokDiagnosticFreshSnapshot(scope, fetched), now: fetched.Add(time.Minute)},
		"future fetch":     {current: scope, snapshot: grokDiagnosticFreshSnapshot(scope, fetched), now: fetched.Add(-time.Minute)},
		"failure only": {current: scope, snapshot: &GrokObservedModelsSnapshot{
			LastAttempt: &GrokCatalogAttempt{Status: grokCatalogStatusFailed, Scope: scope},
		}, now: fetched},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := ResolveGrokSupportedModels(tc.current, tc.snapshot, tc.now)
			require.Equal(t, builtin, got)
		})
	}
}

func TestGetGrokSupportedModelsReadsStoredSnapshotWithoutHTTP(t *testing.T) {
	upstream := &grokDiagnosticHTTPUpstream{}
	account := grokDiagnosticExplicitAccount()
	account.Credentials["access_token"] = "access-secret"
	scope := grokDiagnosticOfficialScope(t)
	rememberGrokObservedSnapshot(account, grokDiagnosticFreshSnapshot(scope, time.Now().UTC().Add(-time.Hour)))
	svc := &AccountTestService{httpUpstream: upstream}

	got := svc.GetGrokSupportedModels(context.Background(), account)

	require.Equal(t, GrokSupportedModelsSourceUpstream, got.Source)
	require.Equal(t, []string{"grok-4.7", "grok-4.7-build-fast", "grok-4.6", "grok-4.5"}, got.Models[:4])
	require.Zero(t, upstream.calls)

	require.Equal(t, BuiltinGrokSupportedModels(), svc.GetGrokSupportedModels(context.Background(), nil))
	require.Equal(t, BuiltinGrokSupportedModels(), svc.GetGrokSupportedModels(context.Background(), &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth}))
}

func TestGrok47BuildFastSharesGrok47Capabilities(t *testing.T) {
	for _, model := range []string{"grok-4.7-build-fast", "xai/grok-4.7-build-fast"} {
		require.Equal(t, grokSupportsReasoningEffort("grok-4.7"), grokSupportsReasoningEffort(model), model)
		require.Equal(t, GrokSupportsXHighReasoningEffort("grok-4.7"), GrokSupportsXHighReasoningEffort(model), model)
		require.Equal(t, grokChatResponsesBridgeModel("grok-4.7"), grokChatResponsesBridgeModel(model), model)
	}
	require.True(t, isGrokCodexImageInputModel("grok-4.7-build-fast"))
	require.False(t, grokModelRejectsReasoningEffort("grok-4.7-build-fast"))
}

func TestGrokLatestAdvertisesGrok47XHigh(t *testing.T) {
	for _, model := range []string{"grok-latest", "xai/grok-latest"} {
		require.True(t, GrokSupportsXHighReasoningEffort(model), model)
	}
	require.False(t, GrokSupportsXHighReasoningEffort("grok"))
}

func requireGrokTextBeforeMedia(t *testing.T, models []string) {
	t.Helper()
	sawMedia := false
	for _, model := range models {
		if xai.IsGrokImagineModel(model) {
			sawMedia = true
			continue
		}
		require.False(t, sawMedia, "text model %s listed after media models: %v", model, models)
	}
}
