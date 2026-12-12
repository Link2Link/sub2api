package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func frontierTestCatalog() []ArtificialAnalysisModel {
	return []ArtificialAnalysisModel{
		{ID: "f-max", Slug: "claude-fable-5-2", Name: "Claude Fable 5.2 (max)", Intelligence: 80, ReleaseDate: "2026-10-01"},
		{ID: "f-xhigh", Slug: "claude-fable-5-2-xhigh", Name: "Claude Fable 5.2 (xhigh)", Intelligence: 79, ReleaseDate: "2026-10-01"},
		{ID: "f-high", Slug: "claude-fable-5-2-high", Name: "Claude Fable 5.2 (high)", Intelligence: 76, ReleaseDate: "2026-10-01"},
		{ID: "o45-r", Slug: "claude-opus-4-5-thinking", Name: "Claude Opus 4.5 (Reasoning)", Intelligence: 60},
		{ID: "o45-n", Slug: "claude-opus-4-5", Name: "Claude Opus 4.5 (Non-reasoning)", Intelligence: 50},
		{ID: "o46-r", Slug: "claude-opus-4-6-adaptive", Name: "Claude Opus 4.6 (Adaptive Reasoning)", Intelligence: 63},
		{ID: "o46-n", Slug: "claude-opus-4-6", Name: "Claude Opus 4.6 (Non-reasoning)", Intelligence: 52},
		{ID: "s45-r", Slug: "claude-4-5-sonnet-thinking", Name: "Claude 4.5 Sonnet (Reasoning)", Intelligence: 55},
		{ID: "s45-n", Slug: "claude-4-5-sonnet", Name: "Claude 4.5 Sonnet (Non-reasoning)", Intelligence: 45},
		{ID: "g5-h", Slug: "gpt-5", Name: "GPT-5 (high)", Intelligence: 68},
		{ID: "g5-m", Slug: "gpt-5-medium", Name: "GPT-5 (medium)", Intelligence: 66},
		{ID: "g5-l", Slug: "gpt-5-low", Name: "GPT-5 (low)", Intelligence: 62},
		{ID: "g5-min", Slug: "gpt-5-minimal", Name: "GPT-5 (minimal)", Intelligence: 45},
		{ID: "astra-low", Slug: "gpt-6-3-astra-low", Name: "GPT-6.3 Astra (Low)", Intelligence: 43},
		{ID: "astra-medium", Slug: "gpt-6-3-astra-medium", Name: "GPT-6.3 Astra (Medium)", Intelligence: 57},
		{ID: "astra-high", Slug: "gpt-6-3-astra-high", Name: "GPT-6.3 Astra (High)", Intelligence: 61},
		{ID: "astra-xhigh", Slug: "gpt-6-3-astra-xhigh", Name: "GPT-6.3 Astra (Xhigh)", Intelligence: 62},
		{ID: "astra-max", Slug: "gpt-6-3-astra-max", Name: "GPT-6.3 Astra (Max)", Intelligence: 64},
		{ID: "astra-persistent", Slug: "gpt-6-3-astra-persistent", Name: "GPT-6.3 Astra (Persistent)", Intelligence: 63},
		{ID: "g51c", Slug: "gpt-5-1-codex", Name: "GPT-5.1 Codex (high)", Intelligence: 67},
		{ID: "sol", Slug: "gpt-6-sol", Name: "GPT-6 Sol (max)", Intelligence: 85},
		{ID: "sol-db", Slug: "gpt-6-sol-daybreak-blue", Name: "GPT-6 Sol (Daybreak Blue, max)", Intelligence: 86},
		{ID: "gem-h", Slug: "gemini-3-1-pro", Name: "Gemini 3.1 Pro Preview (high)", Intelligence: 70},
		{ID: "gem-l", Slug: "gemini-3-1-pro-low", Name: "Gemini 3.1 Pro Preview (low)", Intelligence: 60},
		{ID: "k2t", Slug: "kimi-k2-thinking", Name: "Kimi K2 Thinking", Intelligence: 55},
		{ID: "k2-0905", Slug: "kimi-k2-0905", Name: "Kimi K2 0905", Intelligence: 40, ReleaseDate: "2025-09-05"},
		{ID: "k2-0711", Slug: "kimi-k2", Name: "Kimi K2 0711", Intelligence: 38, ReleaseDate: "2025-07-11"},
		{ID: "k31", Slug: "kimi-k3-1-pro", Name: "Kimi K3.1 Pro (max)", Intelligence: 66},
		{ID: "grok-r", Slug: "grok-4-1-fast-reasoning", Name: "Grok 4.1 Fast (Reasoning)", Intelligence: 50},
		{ID: "grok-n", Slug: "grok-4-1-fast", Name: "Grok 4.1 Fast (Non-reasoning)", Intelligence: 30},
		{ID: "ds-n", Slug: "deepseek-v4-flash", Name: "DeepSeek V4 Flash (non-reasoning)", Intelligence: 40},
		{ID: "ds-h", Slug: "deepseek-v4-flash-high", Name: "DeepSeek V4 Flash (high)", Intelligence: 52},
		{ID: "ds-max", Slug: "deepseek-v4-flash-max", Name: "DeepSeek V4 Flash (max)", Intelligence: 55},
		{ID: "4o", Slug: "gpt-4o", Name: "GPT-4o (Nov '24)", Intelligence: 20},
		{ID: "glm", Slug: "glm-5-3", Name: "GLM-5.3 (Max)", Intelligence: 32},
	}
}

func TestFrontierModelTokens(t *testing.T) {
	cases := map[string][]string{
		"claude-opus-4-5-20251101": {"claude", "opus", "4.5"},
		"Claude Opus 4.5":          {"claude", "opus", "4.5"},
		"gpt-5-2025-08-07":         {"gpt", "5"},
		"gpt-5.1-codex":            {"gpt", "5.1", "codex"},
		"deepseek-v3-2":            {"deepseek", "3.2"},
		"DeepSeek V3.2":            {"deepseek", "3.2"},
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0": {"claude", "sonnet", "4.5"},
		"models/gemini-2.0-flash-001":                  {"gemini", "2", "flash"},
		"gemini-2.5-flash-lite-preview-06-17":          {"gemini", "2.5", "flash", "lite"},
		"grok-4-1-fast-non-reasoning":                  {"grok", "4.1", "fast", "nonreasoning"},
		"kimi-k2-0905":                                 {"kimi", "k2", "0905"},
		"Qwen3 235B A22B 2507":                         {"qwen3", "235b", "a22b", "2507"},
		"k3.1-pro":                                     {"k3.1", "pro"},
		"gemma-3-27b-it":                               {"gemma", "3", "27b"},
		"anthropic/claude-3-7-sonnet-20250219":         {"claude", "3.7", "sonnet"},
		"MiniMax-M2.1":                                 {"minimax", "m2.1"},
		"minimax-m2-1":                                 {"minimax", "m2.1"},
		"gpt-5.1-codex-max":                            {"gpt", "5.1", "codex", "max"},
		"claude-sonnet-4-5-20250929":                   {"claude", "sonnet", "4.5"},
		"Gemini 3.5 Flash-Lite":                        {"gemini", "3.5", "flash", "lite"},
		"o4-mini":                                      {"o4", "mini"},
		"gpt-4o-2024-08-06":                            {"gpt", "4o"},
		"claude-opus-4-6-thinking":                     {"claude", "opus", "4.6", "thinking"},
		"vertex_ai/claude-opus-4-5@20251101":           {"claude", "opus", "4.5"},
		"glm-4.6":                                      {"glm", "4.6"},
		"deepseek-r1-0528":                             {"deepseek", "r1", "0528"},
		"llama-3-1-405b-instruct":                      {"llama", "3.1", "405b", "instruct"},
		"qwen3-coder-480b-a35b-instruct":               {"qwen3", "coder", "480b", "a35b", "instruct"},
		"gemini-3.1-pro-high":                          {"gemini", "3.1", "pro", "high"},
		"claude-haiku-4-5":                             {"claude", "haiku", "4.5"},
	}
	for input, want := range cases {
		require.Equal(t, want, frontierModelTokens(input), input)
	}
}

func TestSplitAndClassifyAAName(t *testing.T) {
	base, qs := splitAAName("GPT-6 Sol (Daybreak Blue, max)")
	require.Equal(t, "GPT-6 Sol", base)
	require.Equal(t, []string{"Daybreak Blue", "max"}, qs)
	kind, level, extra := classifyAAQualifiers(qs)
	require.Equal(t, aaVariantEffort, kind)
	require.Equal(t, frontierEffortLevels["max"], level)
	require.Equal(t, 1, extra)

	kind, level, _ = classifyAAQualifiers([]string{"Non-reasoning"})
	require.Equal(t, aaVariantNonReasoning, kind)
	require.Equal(t, 0, level)

	kind, _, _ = classifyAAQualifiers([]string{"Adaptive Reasoning"})
	require.Equal(t, aaVariantReasoning, kind)

	kind, _, extra = classifyAAQualifiers([]string{"Nov '24"})
	require.Equal(t, aaVariantPlain, kind)
	require.Equal(t, 1, extra)

	kind, level, _ = classifyAAQualifiers([]string{"Max"})
	require.Equal(t, aaVariantEffort, kind)
	require.Equal(t, frontierEffortLevels["max"], level)
}

func TestMatchFrontierScoreAuto(t *testing.T) {
	idx := newAAMatchIndex(frontierTestCatalog())
	cases := []struct {
		model, effort string
		wantSlug      string
		wantType      string
	}{
		{"claude-fable-5-2", "max", "claude-fable-5-2", FrontierMatchExact},
		{"claude-fable-5-2", "xhigh", "claude-fable-5-2-xhigh", FrontierMatchExact},
		{"claude-fable-5-2", "medium", "claude-fable-5-2-high", FrontierMatchApprox},
		{"claude-fable-5-2", "", "claude-fable-5-2-high", FrontierMatchApprox},
		{"claude-opus-4-5-20251101", "none", "claude-opus-4-5", FrontierMatchExact},
		{"claude-opus-4-5-20251101", "high", "claude-opus-4-5-thinking", FrontierMatchApprox},
		{"claude-opus-4-6-thinking", "", "claude-opus-4-6-adaptive", FrontierMatchExact},
		{"claude-opus-4-6-thinking", "max", "claude-opus-4-6-adaptive", FrontierMatchApprox},
		{"claude-sonnet-4-5-20250929", "", "claude-4-5-sonnet-thinking", FrontierMatchApprox},
		{"us.anthropic.claude-sonnet-4-5-20250929-v1:0", "none", "claude-4-5-sonnet", FrontierMatchExact},
		{"gpt-5-2025-08-07", "medium", "gpt-5-medium", FrontierMatchExact},
		{"gpt-5", "minimal", "gpt-5-minimal", FrontierMatchExact},
		{"gpt-5", "", "gpt-5-medium", FrontierMatchApprox},
		{"gpt-5", "xhigh", "gpt-5", FrontierMatchApprox},
		{"gpt-5.1-codex", "high", "gpt-5-1-codex", FrontierMatchExact},
		{"gpt-6-sol", "max", "gpt-6-sol", FrontierMatchExact},
		{"gemini-3.1-pro-high", "", "gemini-3-1-pro", FrontierMatchExact},
		{"gemini-3.1-pro-preview", "low", "gemini-3-1-pro-low", FrontierMatchExact},
		{"kimi-k2-thinking", "high", "kimi-k2-thinking", FrontierMatchExact},
		{"kimi-k2", "", "kimi-k2-0905", FrontierMatchExact},
		{"kimi-k2-0711", "", "kimi-k2", FrontierMatchExact},
		{"k3.1-pro", "max", "kimi-k3-1-pro", FrontierMatchExact},
		{"grok-4-1-fast-non-reasoning", "", "grok-4-1-fast", FrontierMatchExact},
		{"grok-4.1-fast-reasoning", "", "grok-4-1-fast-reasoning", FrontierMatchExact},
		{"deepseek-v4-flash", "max", "deepseek-v4-flash-max", FrontierMatchExact},
		{"deepseek-v4-flash", "none", "deepseek-v4-flash", FrontierMatchExact},
		{"gpt-4o-2024-11-20", "", "gpt-4o", FrontierMatchApprox},
		{"glm-5.3", "max", "glm-5-3", FrontierMatchExact},
	}
	for _, tc := range cases {
		m := matchFrontierScore(idx, nil, tc.model, tc.effort)
		require.True(t, m.matched(), "%s@%s should match", tc.model, tc.effort)
		require.Equal(t, tc.wantSlug, m.variant.model.Slug, "%s@%s", tc.model, tc.effort)
		require.Equal(t, tc.wantType, m.matchType, "%s@%s", tc.model, tc.effort)
	}

	for _, model := range []string{"gpt-5-codex-mini-foo", "text-embedding-3-large", "claude-opus-9", ""} {
		m := matchFrontierScore(idx, nil, model, "")
		require.False(t, m.matched(), model)
		require.NotEmpty(t, m.note)
	}
}

func TestMatchFrontierHighestScore(t *testing.T) {
	idx := newAAMatchIndex(frontierTestCatalog())
	for _, effort := range []string{"", "low", "medium", "high", "xhigh", "max", "persistent"} {
		m := matchFrontierHighestScore(idx, nil, "gpt-6.3-astra", effort)
		require.True(t, m.matched(), "gpt-6.3-astra@%s should match", effort)
		require.Equal(t, "gpt-6-3-astra-max", m.variant.model.Slug, effort)
		require.Equal(t, FrontierMatchHighest, m.matchType, effort)
		require.InDelta(t, 64.0, m.variant.model.Intelligence, 1e-9, effort)
	}
	require.Equal(t, "max", aaVariantEffortLabel(matchFrontierHighestScore(idx, nil, "gpt-6.3-astra", "").variant))

	// 无 max 时，persistent 应高于 xhigh。
	persistentOnly := newAAMatchIndex([]ArtificialAnalysisModel{
		{ID: "xhigh", Slug: "model-xhigh", Name: "Model X (Xhigh)", Intelligence: 62},
		{ID: "persistent", Slug: "model-persistent", Name: "Model X (Persistent)", Intelligence: 63},
	})
	m := matchFrontierHighestScore(persistentOnly, nil, "model-x", "low")
	require.True(t, m.matched())
	require.Equal(t, "model-persistent", m.variant.model.Slug)
	require.Equal(t, "persistent", aaVariantEffortLabel(m.variant))

	// 同档位有额外限定词时优先标准变体。
	sol := matchFrontierHighestScore(idx, nil, "gpt-6-sol", "low")
	require.True(t, sol.matched())
	require.Equal(t, "gpt-6-sol", sol.variant.model.Slug)

	// 无 effort 限定的别名规则同样取目标模型族的最高推理档位。
	rules, errs := parseFrontierAliasRules("deepseek-reasoner => DeepSeek V4 Flash")
	require.Empty(t, errs)
	aliased := matchFrontierHighestScore(idx, rules, "deepseek-reasoner", "low")
	require.True(t, aliased.matched())
	require.Equal(t, FrontierMatchAlias, aliased.matchType)
	require.Equal(t, "deepseek-v4-flash-max", aliased.variant.model.Slug)
}

func TestMatchFrontierScoreAliases(t *testing.T) {
	idx := newAAMatchIndex(frontierTestCatalog())
	rules, errs := parseFrontierAliasRules(`
# comment
deepseek-reasoner => DeepSeek V4 Flash
my-model@high => 42.5
gpt-4o* => -
claude-x => claude-fable-5-2-xhigh
gpt-5@default => GPT-5 (low)
legacy@none => Claude Opus 4.5 (Non-reasoning)
`)
	require.Empty(t, errs)

	m := matchFrontierScore(idx, rules, "deepseek-reasoner", "max")
	require.Equal(t, FrontierMatchAlias, m.matchType)
	require.Equal(t, "deepseek-v4-flash-max", m.variant.model.Slug)

	m = matchFrontierScore(idx, rules, "My-Model", "high")
	require.Equal(t, FrontierMatchManual, m.matchType)
	require.InDelta(t, 42.5, *m.manualScore, 1e-9)

	m = matchFrontierScore(idx, rules, "my-model", "low")
	require.False(t, m.matched(), "effort-scoped rule must not apply to other efforts")

	m = matchFrontierScore(idx, rules, "gpt-4o-mini", "")
	require.True(t, m.excluded)

	m = matchFrontierScore(idx, rules, "claude-x", "low")
	require.Equal(t, "claude-fable-5-2-xhigh", m.variant.model.Slug)

	m = matchFrontierScore(idx, rules, "gpt-5", "")
	require.Equal(t, FrontierMatchAlias, m.matchType)
	require.Equal(t, "gpt-5-low", m.variant.model.Slug)

	m = matchFrontierScore(idx, rules, "gpt-5", "high")
	require.Equal(t, FrontierMatchExact, m.matchType, "@default only applies to requests without effort")

	m = matchFrontierScore(idx, rules, "legacy", "none")
	require.Equal(t, "claude-opus-4-5", m.variant.model.Slug)

	rules, _ = parseFrontierAliasRules("ghost => no such model at all")
	m = matchFrontierScore(idx, rules, "ghost", "")
	require.False(t, m.matched())
	require.Contains(t, m.note, "alias line 1")

	// 无 AA 目录时手动分仍可用。
	rules, _ = parseFrontierAliasRules("solo => 12")
	m = matchFrontierScore(nil, rules, "solo", "")
	require.True(t, m.matched())
}

func TestParseFrontierAliasRulesErrors(t *testing.T) {
	_, errs := parseFrontierAliasRules("no arrow here\nm@not-an-effort => x\n@high => y\nok => 1")
	require.Len(t, errs, 3)
	require.Contains(t, errs[0], "line 1")
	require.Contains(t, errs[1], "line 2")
	require.Contains(t, errs[2], "line 3")
}

func TestNonReasoningQualifierWinsOverEffort(t *testing.T) {
	kind, level, _ := classifyAAQualifiers([]string{"Non-reasoning", "High"})
	require.Equal(t, aaVariantNonReasoning, kind)
	require.Equal(t, 0, level)

	idx := newAAMatchIndex([]ArtificialAnalysisModel{
		{ID: "s55-max", Slug: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5 (Max)", Intelligence: 45},
		{ID: "s55-high", Slug: "claude-sonnet-5-5-high", Name: "Claude Sonnet 5.5 (High)", Intelligence: 38},
		{ID: "s55-low", Slug: "claude-sonnet-5-5-low", Name: "Claude Sonnet 5.5 (Low)", Intelligence: 30},
		{ID: "s55-nr", Slug: "claude-sonnet-5-5-non-reasoning", Name: "Claude Sonnet 5.5 (Non-reasoning, High)", Intelligence: 26},
	})
	m := matchFrontierScore(idx, nil, "claude-sonnet-5-5", "high")
	require.Equal(t, "claude-sonnet-5-5-high", m.variant.model.Slug)
	require.Equal(t, FrontierMatchExact, m.matchType)

	m = matchFrontierScore(idx, nil, "claude-sonnet-5-5", "none")
	require.Equal(t, "claude-sonnet-5-5-non-reasoning", m.variant.model.Slug)
	require.Equal(t, FrontierMatchExact, m.matchType)
}

// 线上给管理员的规则样例：已弃用模型（AA v5.0.2 指数为 N/A）手动给分，Build Fast 复用 Grok 4.7 的档位。
func TestFrontierAliasRulesForDeprecatedModels(t *testing.T) {
	idx := newAAMatchIndex([]ArtificialAnalysisModel{
		{ID: "g47-low", Slug: "grok-4-7-low", Name: "Grok 4.7 (Low)", Intelligence: 31},
		{ID: "g47-high", Slug: "grok-4-7-high", Name: "Grok 4.7 (High)", Intelligence: 35.2},
		{ID: "g47-xhigh", Slug: "grok-4-7", Name: "Grok 4.7 (Xhigh)", Intelligence: 35},
	})
	rules, errs := parseFrontierAliasRules(`
codex-auto-review => -
grok-4.7-build-fast => Grok 4.7
gpt-5.6-sol@max => 47
gpt-5.6-sol@xhigh => 44
gpt-5.6-sol@default => 39.2
claude-sonnet-5@none => 23.2
claude-sonnet-5@default => 31.7
`)
	require.Empty(t, errs)

	require.True(t, matchFrontierScore(idx, rules, "codex-auto-review", "").excluded)

	m := matchFrontierScore(idx, rules, "grok-4.7-build-fast", "xhigh")
	require.Equal(t, FrontierMatchAlias, m.matchType)
	require.Equal(t, "grok-4-7", m.variant.model.Slug)
	m = matchFrontierScore(idx, rules, "grok-4.7-build-fast", "low")
	require.Equal(t, "grok-4-7-low", m.variant.model.Slug)

	m = matchFrontierScore(idx, rules, "gpt-5.6-sol", "xhigh")
	require.InDelta(t, 44, *m.manualScore, 1e-9)
	m = matchFrontierScore(idx, rules, "gpt-5.6-sol", "")
	require.InDelta(t, 39.2, *m.manualScore, 1e-9)
	require.False(t, matchFrontierScore(idx, rules, "gpt-5.6-sol", "minimal").matched(), "unscored efforts stay unmatched")

	m = matchFrontierScore(idx, rules, "claude-sonnet-5", "none")
	require.InDelta(t, 23.2, *m.manualScore, 1e-9)
	require.False(t, matchFrontierScore(idx, rules, "claude-sonnet-5-5", "high").matched(), "exact pattern must not catch sonnet 5.5")
}
