package xai

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefaultModelMappingExcludesCrossClientWildcards(t *testing.T) {
	original := RuntimeModelMappingOptions()
	t.Cleanup(func() { SetRuntimeModelMappingOptions(original) })
	SetRuntimeModelMappingOptions(ModelMappingOptions{})
	mapping := DefaultModelMapping()

	require.Equal(t, "grok-4.7", mapping["grok"])
	require.Equal(t, "grok-4.7", mapping["grok-latest"])
	require.Equal(t, "grok-build-0.1", mapping["grok-build"])
	require.Equal(t, "grok-build-0.1", mapping["grok-build-latest"])
	require.Equal(t, DefaultImagineImageQualityModel, mapping["grok-imagine-edit"])
	require.Equal(t, DefaultImagineVideo15Model, mapping["grok-imagine-video-1.5"])
	require.Equal(t, DefaultImagineVideo15Model, mapping["grok-imagine-video-1.5-preview"])
	require.Equal(t, "grok-4.7", mapping["xai/grok"])

	// Cross-vendor wildcards must stay opt-in.
	_, hasGPT := mapping["gpt-*"]
	_, hasClaude := mapping["claude-*"]
	require.False(t, hasGPT)
	require.False(t, hasClaude)
}

func TestModelMappingWithOptionsCrossClient(t *testing.T) {
	t.Parallel()
	mapping := ModelMappingWithOptions(ModelMappingOptions{
		DefaultText:          "grok-4.3",
		EnableCrossClientMap: true,
	})
	require.Equal(t, "grok-4.3", mapping["grok"])
	require.Equal(t, "grok-4.3", mapping["gpt-*"])
	require.Equal(t, "grok-4.3", mapping["claude-*"])
	require.Equal(t, "grok-4.3", mapping["codex-*"])
}

func TestCanonicalImagineVideoModel(t *testing.T) {
	t.Parallel()
	require.Equal(t, DefaultImagineVideoModel, CanonicalImagineVideoModel("grok-imagine-video"))
	require.Equal(t, DefaultImagineVideo15Model, CanonicalImagineVideoModel("grok-imagine-video-1.5"))
	require.Equal(t, DefaultImagineVideo15Model, CanonicalImagineVideoModel("grok-imagine-video-1.5-preview"))
	require.Equal(t, DefaultImagineVideo15Model, CanonicalImagineVideoModel("xai/grok-video-1.5"))
	require.Equal(t, "grok-imagine-video-2", CanonicalImagineVideoModel("grok-imagine-video-2"))
}

func TestIsGrokModelID(t *testing.T) {
	t.Parallel()
	require.True(t, IsGrokModelID("grok-4.5"))
	require.True(t, IsGrokModelID("grok-4.6"))
	require.True(t, IsGrokModelID("x-ai/grok-4.3"))
	require.False(t, IsGrokModelID("gpt-5"))
	require.False(t, IsGrokModelID("claude-sonnet-4"))
}

func TestIsGrokImagineModel(t *testing.T) {
	t.Parallel()
	require.True(t, IsGrokImagineModel("grok-imagine-image"))
	require.True(t, IsGrokImagineModel("grok-imagine-video-1.5-preview"))
	require.True(t, IsGrokImagineModel("xai/grok-imagine-image-quality"))
	require.True(t, IsGrokImagineModel("grok-video-1.5"))
	require.False(t, IsGrokImagineModel("grok-4.6"))
	require.False(t, IsGrokImagineModel("grok-build-0.1"))
}

func TestDefaultModelsIncludesGrok46And47(t *testing.T) {
	t.Parallel()
	ids := DefaultModelIDs()
	require.Contains(t, ids, "grok-4.7")
	require.Equal(t, "grok-4.7", ResolveGrokTextResponsesModelID("grok-4.7"))
	require.Equal(t, "grok-4.7", ResolveGrokTextResponsesModelID("grok-4.7-latest"))

	// Keep the existing assertions for the previous current model as well.
	require.Contains(t, ids, "grok-4.6")
	require.Equal(t, "grok-4.6", ResolveGrokTextResponsesModelID("grok-4.6"))
	require.Equal(t, "grok-4.6", ResolveGrokTextResponsesModelID("grok-4.6-latest"))
}

func TestResolveGrokTextResponsesModelID(t *testing.T) {
	t.Parallel()
	require.Equal(t, "grok-4.7", ResolveGrokTextResponsesModelID(""))
	require.Equal(t, "grok-4.6", ResolveGrokTextResponsesModelID("grok", "grok-4.6"))
	require.Equal(t, "grok-composer-2.5-fast", ResolveGrokTextResponsesModelID("composer-2.5"))
	// Retired models are no longer aliased; they pass through unchanged.
	require.Equal(t, "grok-4.20-multi-agent", ResolveGrokTextResponsesModelID("grok-4.20-multi-agent"))
	require.False(t, IsGrokTextResponsesModelID("grok-4.3"))
}

func TestRetiredGrokTextModelsLeaveCatalog(t *testing.T) {
	t.Parallel()
	ids := DefaultModelIDs()
	for _, required := range []string{"grok-4.7", "grok-4.7-build-fast", "grok-composer-2.5-fast"} {
		require.Contains(t, ids, required)
		require.True(t, IsGrokTextResponsesModelID(required), required)
		require.Equal(t, required, ResolveGrokTextResponsesModelID(required))
		require.Equal(t, required, DefaultModelMapping()[required])
	}
	for _, retired := range []string{"grok-4.3", "grok-4.20-0309-reasoning", "grok-4.20-0309-non-reasoning", "grok-4.20-multi-agent-0309"} {
		require.NotContains(t, ids, retired)
		require.True(t, IsRetiredTextModel(retired), retired)
	}
	require.True(t, IsRetiredTextModel("XAI/Grok-4.20-Reasoning"))
	require.True(t, IsRetiredTextModel("grok-4.3-latest"))
	for _, current := range []string{"grok-4.7", "grok-4.6", "grok-4.5", "grok-build-0.1", "grok-composer-2.5-fast", "grok-3-mini", ""} {
		require.False(t, IsRetiredTextModel(current), current)
	}
	for _, id := range ids {
		require.False(t, IsRetiredTextModel(id), id)
	}
}

func TestExplicitGrok45DoesNotFollowRuntimeDefault(t *testing.T) {
	require.Equal(t, "grok-4.5", ResolveGrokTextResponsesModelID("grok-4.5", "grok-4.6"))
	require.Equal(t, "grok-4.5", ResolveGrokTextResponsesModelID("grok-4.5-latest", "grok-4.6"))
	require.Equal(t, "grok-4.6", ResolveGrokTextResponsesModelID("grok", "grok-4.6"))
}

func TestBareGrokAliasFollowsGrok47Default(t *testing.T) {
	require.Equal(t, "grok-4.7", DefaultTextModel)
	require.Equal(t, "grok-4.7", ResolveGrokTextResponsesModelID("grok"))
	require.Equal(t, "grok-4.7", ResolveDefaultTextModel(""))
	require.Equal(t, "grok-build-0.1", ResolveGrokTextResponsesModelID("grok-build-latest"))
}

func TestGrokLatestIsPinnedToGrok47(t *testing.T) {
	require.Equal(t, "grok-4.7", LatestTextModel)
	require.Equal(t, "grok-4.7", ResolveGrokTextResponsesModelID("grok-latest"))
	require.Equal(t, "grok-4.7", ResolveGrokTextResponsesModelID("xai/grok-latest"))
	// The runtime default only moves bare "grok", never "grok-latest".
	require.Equal(t, "grok-4.7", ResolveGrokTextResponsesModelID("grok-latest", "grok-4.5"))
	require.Equal(t, "grok-4.5", ResolveGrokTextResponsesModelID("grok", "grok-4.5"))

	mapping := ModelMappingWithOptions(ModelMappingOptions{DefaultText: "grok-4.5"})
	require.Equal(t, "grok-4.5", mapping["grok"])
	require.Equal(t, "grok-4.7", mapping["grok-latest"])
	require.Equal(t, "grok-4.7", mapping["xai/grok-latest"])
}
