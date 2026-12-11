//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGPT63IdentityEffortAndSampling(t *testing.T) {
	const base = "gpt-6.3-astra"
	require.Contains(t, openai.DefaultModelIDs(), base)
	for _, effort := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "openai-compact"} {
		model := "openai/" + strings.ToUpper(base) + "-" + effort
		require.Equal(t, base, normalizeKnownOpenAICodexModel(model))
		require.Equal(t, base, normalizeCodexModel(model))
		require.Equal(t, base, NormalizeOpenAICompatRequestedModel(model))
		require.True(t, shouldAutoInjectPromptCacheKeyForCompat(model))
		require.True(t, openai.RequiresResponsesForToolCalls(model))
		require.False(t, openai.IsGPT61SolModelSpelling(model))
		require.False(t, isOpenAIGPT6AstraModel(model))
		require.Empty(t, openai.GPT62ModelID(model))
		require.True(t, isOpenAIGPT6Model(model))
		require.True(t, configuredCodexSupportsPriorityServiceTier(model))
		require.False(t, openAIModelSupportsUltrafast(model))
	}
	for _, effort := range []string{"none", "minimal"} {
		for _, body := range []string{`{"reasoning":{"effort":"` + effort + `"}}`, `{"reasoning_effort":"` + effort + `"}`, `{"output_config":{"effort":"` + effort + `"}}`, `{"model":"` + base + `-` + effort + `"}`} {
			require.ErrorContains(t, validateGPT61CompatRequest([]byte(body), base), "does not support reasoning effort")
		}
		_, err := apicompat.ChatCompletionsToResponses(&apicompat.ChatCompletionsRequest{Model: base, ReasoningEffort: effort})
		require.Error(t, err)
		_, err = apicompat.AnthropicToResponses(&apicompat.AnthropicRequest{Model: base, OutputConfig: &apicompat.AnthropicOutputConfig{Effort: effort}})
		require.Error(t, err)
	}
	sampling := 0.7
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		req := &apicompat.AnthropicRequest{Model: base + "-" + effort, Temperature: &sampling, TopP: &sampling}
		applyOpenAICompatModelNormalization(req)
		converted, err := apicompat.AnthropicToResponses(req)
		require.NoError(t, err)
		require.Equal(t, effort, converted.Reasoning.Effort)
		require.Nil(t, converted.Temperature)
		require.Nil(t, converted.TopP)
		require.NoError(t, validateGPT61CompatRequest([]byte(`{"reasoning":{"effort":"`+effort+`"}}`), base))
	}
	body, changed, err := normalizeGPT6ResponsesSampling([]byte(`{"temperature":0.7,"top_p":0.9,"logprobs":true,"top_logprobs":3,"include":["reasoning.encrypted_content","message.output_text.logprobs"]}`), base)
	require.NoError(t, err)
	require.True(t, changed)
	require.JSONEq(t, `{"include":["reasoning.encrypted_content"]}`, string(body))

	// GPT-6.3 Astra supports Fast (priority), not Ultrafast: ForceOpenAIUltrafast
	// falls back to ForceOpenAIFast when enabled, or empty otherwise.
	groupUltraOnly := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, ForceOpenAIUltrafast: true}
	require.Empty(t, openAIForcedServiceTier(context.WithValue(context.Background(), ctxkey.Group, groupUltraOnly), &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, base))
	groupUltraAndFast := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, ForceOpenAIFast: true, ForceOpenAIUltrafast: true}
	require.Equal(t, OpenAIFastTierPriority, openAIForcedServiceTier(context.WithValue(context.Background(), ctxkey.Group, groupUltraAndFast), &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, base))
	require.Equal(t, OpenAIFastTierPriority, openAIForcedServiceTier(context.WithValue(context.Background(), ctxkey.Group, groupUltraAndFast), &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "promax"}}, base))

	for _, model := range []string{"gpt-6.3", "gpt-6.3-foo", "gpt-6.3-sol", "gpt-6.3-astra-preview"} {
		require.Empty(t, normalizeKnownOpenAICodexModel(model))
		require.False(t, openAIModelSupportsUltrafast(model))
	}
}

func TestGPT63CompatHTTPRejectsDisabledReasoning(t *testing.T) {
	const model = "gpt-6.3-astra"
	for _, protocol := range []string{"chat", "responses", "messages"} {
		for _, effort := range []string{"none", "minimal"} {
			t.Run(protocol+"/"+effort, func(t *testing.T) {
				var body string
				switch protocol {
				case "chat":
					body = fmt.Sprintf(`{"model":"public","reasoning_effort":%q,"messages":[{"role":"user","content":"hi"}]}`, effort)
				case "responses":
					body = fmt.Sprintf(`{"model":"public","reasoning":{"effort":%q},"input":"hi"}`, effort)
				case "messages":
					body = fmt.Sprintf(`{"model":"public","output_config":{"effort":%q},"messages":[{"role":"user","content":"hi"}],"max_tokens":100}`, effort)
				}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+protocol, strings.NewReader(body))
				account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"public": model}}}
				svc := &OpenAIGatewayService{cfg: &config.Config{}}
				var err error
				switch protocol {
				case "chat":
					_, err = svc.forwardAsRawChatCompletions(context.Background(), c, account, []byte(body), "")
				case "responses":
					_, err = svc.forwardResponsesViaRawChatCompletions(context.Background(), c, account, []byte(body), time.Now())
				case "messages":
					_, err = svc.forwardAnthropicViaRawChatCompletions(context.Background(), c, account, []byte(body), "")
				}
				require.ErrorContains(t, err, "does not support reasoning effort")
				require.Equal(t, http.StatusBadRequest, recorder.Code)
			})
		}
	}
}

func TestGPT63PricingAndLongContext(t *testing.T) {
	const model = "gpt-6.3-astra"
	const unit = 8e-6
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	embeddedPricingSvc := newTestPricingServiceFromEmbedded(t)
	for name, svc := range map[string]*BillingService{
		"fallback":         newTestBillingService(),
		"catalog fallback": NewBillingService(nil, newStubPricingServiceFromJSON(t, `{"other":{"input_cost_per_token":1}}`)),
		"embedded catalog": NewBillingService(nil, embeddedPricingSvc),
	} {
		t.Run(name, func(t *testing.T) {
			for _, resolver := range []*ModelPricingResolver{nil, NewModelPricingResolver(nil, svc)} {
				enabled := true
				input := CostInput{
					Model:                     model,
					Tokens:                    UsageTokens{InputTokens: 100, OutputTokens: 50, CacheCreationTokens: 40, CacheReadTokens: 20},
					RateMultiplier:            1,
					PricingAt:                 now,
					Resolver:                  resolver,
					LongContextBillingEnabled: &enabled,
				}
				for _, tc := range []struct {
					tier  string
					ratio float64
				}{{"", 1}, {"priority", 2}, {"flex", 0.5}} {
					input.ServiceTier = tc.tier
					cost, err := svc.CalculateCostUnified(input)
					require.NoError(t, err)
					require.InDelta(t, 100*unit*tc.ratio, cost.InputCost, 1e-12)
					require.InDelta(t, 50*unit*5*tc.ratio, cost.OutputCost, 1e-12)
					require.InDelta(t, 40*unit*1.25*tc.ratio, cost.CacheCreationCost, 1e-12)
					require.InDelta(t, 20*unit*0.05*tc.ratio, cost.CacheReadCost, 1e-12)
				}
				input.ServiceTier = ""
				input.Tokens = UsageTokens{InputTokens: 272000, OutputTokens: 50}
				cost, err := svc.CalculateCostUnified(input)
				require.NoError(t, err)
				require.InDelta(t, 272000*unit, cost.InputCost, 1e-12)
				input.Tokens.InputTokens++
				cost, err = svc.CalculateCostUnified(input)
				require.NoError(t, err)
				require.InDelta(t, 272001*unit*2, cost.InputCost, 1e-12)
				require.InDelta(t, 50*unit*5*1.5, cost.OutputCost, 1e-12)
				for _, kind := range []string{AccountTypeOAuth, AccountTypeAPIKey} {
					input.DisableModelLongContextPricing = openAISubscriptionLongContextExempt(&Account{Platform: PlatformOpenAI, Type: kind}, &OpenAIForwardResult{Model: "public", UpstreamModel: model})
					cost, err = svc.CalculateCostUnified(input)
					require.NoError(t, err)
					factor := 2.0
					if kind == AccountTypeOAuth {
						factor = 1
					}
					require.InDelta(t, 272001*unit*factor, cost.InputCost, 1e-12)
				}
			}
		})
	}
}

func newTestPricingServiceFromEmbedded(t *testing.T) *PricingService {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "resources", "model-pricing", "model_prices_and_context_window.json"))
	require.NoError(t, err)
	return newStubPricingServiceFromJSON(t, string(raw))
}

func TestGPT63OfflineCodexCatalogPriorityAndModalities(t *testing.T) {
	descriptor := newConfiguredCodexModelDescriptor("gpt-6.3-astra")
	var raw map[string]any
	require.NoError(t, json.Unmarshal(descriptor.officialMetadata, &raw))
	require.EqualValues(t, 1, raw["priority"])
	require.EqualValues(t, 1, descriptor.Priority)
	require.Equal(t, "GPT-6.3-Astra", descriptor.DisplayName)
	require.Equal(t, "Our most capable model for complex coding and professional work.", descriptor.Description)
	require.EqualValues(t, 272000, descriptor.ContextWindow)
	require.EqualValues(t, 872000, descriptor.MaxContextWindow)
	require.NotNil(t, descriptor.DefaultReasoningLevel)
	require.Equal(t, "medium", *descriptor.DefaultReasoningLevel)
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, effortsFromManifestModel(t, raw))
	require.Equal(t, []string{"fast"}, descriptor.AdditionalSpeedTiers)
	require.Equal(t, "xhigh", raw["multi_agent_reasoning_effort"])
	require.Equal(t, "v2", raw["multi_agent_version"])
	require.Equal(t, true, raw["use_responses_lite"])
	require.Equal(t, "code_mode_only", raw["tool_mode"])
	require.NotEmpty(t, openai.CodexBaseInstructionsForModel("gpt-6.3-astra"))

	// Priority ordering: 6.3-astra (1) < 6.2-sol (2) < 6.2-astra (3) < 6.1-sol (4) < 6.1-terra (7) < fallback (50).
	require.Equal(t, 2, newConfiguredCodexModelDescriptor("gpt-6.2-sol").Priority)
	require.Equal(t, 3, newConfiguredCodexModelDescriptor("gpt-6.2-astra").Priority)
	require.Equal(t, 4, newConfiguredCodexModelDescriptor("gpt-6.1-sol").Priority)
	require.Equal(t, 7, newConfiguredCodexModelDescriptor("gpt-6.1-terra").Priority)

	// Official API key account gets Responses tools without Responses Lite or Ultrafast.
	apiCaps := accountCodexToolCapabilities(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "gpt-6.3-astra")
	require.Equal(t, "true", string(apiCaps["supports_search_tool"]))
	require.Equal(t, "false", string(apiCaps["use_responses_lite"]))
	require.NotContains(t, string(apiCaps["service_tiers"]), "ultrafast")

	// OAuth-only group advertises text + image + audio and Fast tier.
	oauthAccount := Account{
		ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra"}},
	}
	group := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	gateway := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{byGroup: map[int64][]Account{1: {oauthAccount}}}}
	body, err := gateway.BuildCodexModelsManifestForGroup(context.Background(), group, "", []string{"gpt-6.3-astra", "gpt-6.2-sol", "gpt-6.2-astra"})
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 3)
	bySlug := make(map[string]map[string]any, len(models))
	for _, m := range models {
		bySlug[m["slug"].(string)] = m
	}
	m63 := bySlug["gpt-6.3-astra"]
	require.EqualValues(t, 1, m63["priority"])
	require.EqualValues(t, 2, bySlug["gpt-6.2-sol"]["priority"])
	require.EqualValues(t, 3, bySlug["gpt-6.2-astra"]["priority"])
	require.Equal(t, "GPT-6.3-Astra", m63["display_name"])
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, effortsFromManifestModel(t, m63))
	require.Equal(t, []any{"fast"}, m63["additional_speed_tiers"])
	require.Equal(t, []any{"text", "image", "audio"}, m63["input_modalities"])
	tiers := m63["service_tiers"].([]any)
	require.Len(t, tiers, 1)
	require.Equal(t, "priority", tiers[0].(map[string]any)["id"])

	// Mixed OAuth + custom API key relay group preserves priority=1, Fast, reasoning, and text+image.
	relayAccount := Account{
		ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"base_url":      "https://relay.example.com",
			"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra"},
		},
	}
	mixedGateway := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{byGroup: map[int64][]Account{1: {relayAccount, oauthAccount}}}}
	mixedBody, err := mixedGateway.BuildCodexModelsManifestForGroup(context.Background(), group, "", []string{"gpt-6.3-astra"})
	require.NoError(t, err)
	mixedModels := decodeCodexManifestModels(t, mixedBody)
	require.Len(t, mixedModels, 1)
	require.EqualValues(t, 1, mixedModels[0]["priority"])
	require.Equal(t, "GPT-6.3-Astra", mixedModels[0]["display_name"])
	require.Equal(t, []any{"text", "image"}, mixedModels[0]["input_modalities"])
	require.Equal(t, []any{"fast"}, mixedModels[0]["additional_speed_tiers"])
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, effortsFromManifestModel(t, mixedModels[0]))
	mixedTiers := mixedModels[0]["service_tiers"].([]any)
	require.Len(t, mixedTiers, 1)
	require.Equal(t, "priority", mixedTiers[0].(map[string]any)["id"])
}

func TestGPT63ResponsesToChatDropsSamplingAfterMapping(t *testing.T) {
	account := passthroughArgsFallbackAccount()
	account.Credentials["model_mapping"] = map[string]any{"public": "gpt-6.3-astra"}
	body := []byte(`{"model":"public","input":"hi","temperature":0.3,"top_p":0.8,"reasoning":{"effort":"max"}}`)
	captured := &httpUpstreamRecorder{err: errors.New("capture outbound request")}
	svc := &OpenAIGatewayService{cfg: passthroughArgsTestConfig(), httpUpstream: captured}
	_, err := svc.forwardResponsesViaRawChatCompletions(context.Background(), adaptiveProtocolTestContext("/v1/responses", body), account, body, time.Now())
	require.Error(t, err)
	var outbound map[string]any
	require.NoError(t, json.Unmarshal(captured.lastBody, &outbound))
	require.Equal(t, "gpt-6.3-astra", outbound["model"])
	require.Equal(t, "max", outbound["reasoning_effort"])
	require.NotContains(t, outbound, "temperature")
	require.NotContains(t, outbound, "top_p")
}

func TestNormalizeReasoningLevelsPreservesPersistent(t *testing.T) {
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, normalizeReasoningLevels([]string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}))
	require.Equal(t, "Keep working on long-running tasks", configuredCodexReasoningLevelDescription("persistent"))
}
