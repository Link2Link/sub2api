package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/tidwall/gjson"
)

// Antigravity 上游按模型名选思考档位：目录里只有 gemini-4-hydrogen-xhigh / -high / -medium / -low、
// gemini-3.8-flash-low / -medium / -high / -tiered、claude-opus-5-5-high 这类带后缀的变体，
// 裸名直接转发会被上游以 404 "Requested entity was not found." 拒绝。
//
// 客户端请求裸名（gemini-3.8-flash、gemini-4-hydrogen、claude-opus-5-5 等）时，这里按请求的
// 思考强度挑一个变体：
//   - 档位：minimal（none / 关闭思考）→ -extra-low，low → -low，medium → -medium，
//     high → -high，xhigh / max → -xhigh；未携带思考参数 → high
//   - thinkingBudget / budget_tokens：-1（动态）→ high；0 → minimal；1..1024 → low；
//     1025..8192 → medium；>8192 → high
//   - 选中的档位不存在时按就近顺序降级（见 antigravityTierLadders），最后才用 -tiered
//
// 候选变体来自账号 model_mapping；统一档位模型族（antigravityUnifiedTierFamilies）还会使用
// 内置档位清单（antigravityBuiltinTierModels），前提是账号用默认映射，或显式映射把裸名透传
// （裸名映射到自身）。管理员在显式映射里把裸名固定到某个具体模型时始终优先，不按强度改写。

// geminiThinkingTierSuffixes 是 Antigravity/Gemini 模型 ID 上表示思考档位的全部后缀（统一小写）。
// -extra-low 必须排在 -low 之前，避免把 -extra-low 误截断为 -extra。
// Antigravity 目录除 -low/-medium/-high/-tiered 外还会登记 -xhigh 等档位（如 gemini-4-neon-xhigh），
// 判断“是否已带档位后缀”、出站是否叠加 thinkingLevel、以及用量审计识别档位变体都以此为准。
// 注意：裸名自动解析时的候选档位顺序是另一份列表（见 antigravityTierLadders），
// 不会因为这里多列了后缀而主动升档。
var geminiThinkingTierSuffixes = []string{"-extra-low", "-minimal", "-low", "-medium", "-high", "-xhigh", "-max", "-tiered"}

// geminiThinkingVariantSuffixes 指向同一后缀列表，供计费推理强度提取使用。
var geminiThinkingVariantSuffixes = geminiThinkingTierSuffixes

const (
	geminiThinkingBudgetLowMax    = 1024
	geminiThinkingBudgetMediumMax = 8192
)

// antigravityTierLadders 是各思考档位按就近优先排列的后缀候选顺序：先在相邻档位里降级，
// 最后才退到 -tiered 与反方向的档位，保证只要有变体存在就不会把裸名发给上游。
var antigravityTierLadders = map[string][]string{
	"minimal": {"extra-low", "low", "medium", "tiered", "high", "xhigh"},
	"low":     {"low", "extra-low", "medium", "tiered", "high", "xhigh"},
	"medium":  {"medium", "low", "high", "tiered", "extra-low", "xhigh"},
	"high":    {"high", "medium", "low", "tiered", "xhigh", "extra-low"},
	"xhigh":   {"xhigh", "high", "medium", "low", "tiered", "extra-low"},
}

// antigravityUnifiedTierFamilies 对外只暴露一个裸名、由思考强度选上游档位的模型族。
var antigravityUnifiedTierFamilies = map[string]bool{
	"gemini-3.6-flash":  true,
	"gemini-3.7-flash":  true,
	"gemini-3.8-flash":  true,
	"gemini-4-argon":    true,
	"gemini-4-carbon":   true,
	"gemini-4-hydrogen": true,
	"gemini-4-neon":     true,
	"claude-opus-5-5":   true,
	"claude-sonnet-5-5": true,
}

// antigravityBuiltinTierModels 是 Antigravity 上游提供的档位变体（与 nyro 的 ANTIGRAVITY_STATIC_MODELS
// 对齐）。账号映射里没有逐个列出变体时，统一档位模型族用它挑选上游模型。
var antigravityBuiltinTierModels = map[string]bool{
	"gemini-3.6-flash-high": true, "gemini-3.6-flash-medium": true, "gemini-3.6-flash-low": true, "gemini-3.6-flash-tiered": true,
	"gemini-3.7-flash-high": true, "gemini-3.7-flash-medium": true, "gemini-3.7-flash-low": true, "gemini-3.7-flash-tiered": true,
	"gemini-3.8-flash-high": true, "gemini-3.8-flash-medium": true, "gemini-3.8-flash-low": true, "gemini-3.8-flash-tiered": true,
	"gemini-4-hydrogen-xhigh": true, "gemini-4-hydrogen-high": true, "gemini-4-hydrogen-medium": true, "gemini-4-hydrogen-low": true,
	"gemini-4-neon-xhigh": true, "gemini-4-neon-high": true, "gemini-4-neon-medium": true, "gemini-4-neon-low": true,
	"gemini-4-argon-high": true, "gemini-4-argon-medium": true, "gemini-4-argon-low": true,
	"gemini-4-carbon-high": true, "gemini-4-carbon-medium": true, "gemini-4-carbon-low": true,
	"claude-opus-5-5-high": true, "claude-opus-5-5-medium": true, "claude-opus-5-5-low": true,
	"claude-sonnet-5-5-high": true, "claude-sonnet-5-5-medium": true, "claude-sonnet-5-5-low": true,
}

// neonUpstreamModel resolves an already-authorized mapping target or a configured
// fallback. These values can be bare even after the client model was resolved.
func neonUpstreamModel(target, level string) string {
	if !antigravity.IsGeminiNeonModel(target) {
		return target
	}
	id := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(target)), "models/")
	if id != antigravity.GeminiNeonModel {
		if antigravityBuiltinTierModels[id] {
			return id
		}
		return "" // no such Neon inference tier
	}
	ladder, ok := antigravityTierLadders[level]
	if !ok {
		ladder = antigravityTierLadders["high"]
	}
	for _, tier := range ladder {
		candidate := id + "-" + tier
		if antigravityBuiltinTierModels[candidate] {
			return candidate
		}
	}
	return ""
}

// hasGeminiThinkingVariantSuffix 判断模型名是否已经带了思考深度后缀。
// 已带后缀（包括 -xhigh）的模型名不再参与裸名变体解析，直接走常规映射。
func hasGeminiThinkingVariantSuffix(model string) bool {
	_, ok := trimGeminiThinkingTierSuffix(model)
	return ok
}

// trimGeminiThinkingTierSuffix 去掉 Gemini 模型 ID 末尾的思考档位后缀，返回 (基础模型名, 是否带后缀)。
// 比较不区分大小写，返回的基础模型名保留原始大小写；去掉后缀后为空的名字不视为档位变体。
func trimGeminiThinkingTierSuffix(model string) (string, bool) {
	lower := strings.ToLower(model)
	for _, suffix := range geminiThinkingTierSuffixes {
		if strings.HasSuffix(lower, suffix) && len(model) > len(suffix) {
			return model[:len(model)-len(suffix)], true
		}
	}
	return model, false
}

// thinkingLevelFromEffort 把 none/minimal/low/medium/high/xhigh/max 归一为档位；无法识别时返回空串。
func thinkingLevelFromEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none", "minimal", "disable", "disabled", "off":
		return "minimal"
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "max":
		return "xhigh"
	}
	return ""
}

// thinkingLevelFromBudget 按思考预算推导档位：负数为动态思考（high），0 为关闭思考（minimal）。
func thinkingLevelFromBudget(budget float64) string {
	switch {
	case budget < 0:
		return "high"
	case budget == 0:
		return "minimal"
	case budget <= geminiThinkingBudgetLowMax:
		return "low"
	case budget <= geminiThinkingBudgetMediumMax:
		return "medium"
	default:
		return "high"
	}
}

// geminiThinkingLevelFromBody 从 Gemini 原生请求体推导期望的思考档位。
// 解析失败或未携带 thinkingConfig 时返回 "high"。
func geminiThinkingLevelFromBody(body []byte) string {
	root := gjson.ParseBytes(body)
	tc := agField(agField(root, "generationConfig", "generation_config"), "thinkingConfig", "thinking_config")
	if level := thinkingLevelFromEffort(agField(tc, "thinkingLevel", "thinking_level").String()); level != "" {
		return level
	}
	budget := agField(tc, "thinkingBudget", "thinking_budget")
	if budget.Type == gjson.Number {
		return thinkingLevelFromBudget(budget.Float())
	}
	return "high"
}

// geminiThinkingLevelFromClaudeBody 结合 output_config.effort 与 thinking 配置推导档位。
// OpenAI Responses / Chat Completions 的 reasoning effort 经兼容层转换后写在 output_config.effort，
// Claude 客户端也会直接发送它；thinking.type=disabled 优先，其次是显式 effort，最后看预算。
func geminiThinkingLevelFromClaudeBody(claudeBody []byte, thinking *antigravity.ThinkingConfig) string {
	if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(claudeBody, "thinking.type").String()), "disabled") {
		return "minimal"
	}
	if level := thinkingLevelFromEffort(gjson.GetBytes(claudeBody, "output_config.effort").String()); level != "" {
		return level
	}
	return geminiThinkingLevelFromClaudeThinking(thinking)
}

// geminiThinkingLevelFromClaudeThinking 用 Claude Messages 协议的 thinking 配置推导档位，
// 阈值与 geminiThinkingLevelFromBody 保持一致，使同一请求无论走 Gemini 原生还是
// Chat Completions / Messages 兼容层都落到同一个上游变体。
func geminiThinkingLevelFromClaudeThinking(thinking *antigravity.ThinkingConfig) string {
	if thinking == nil {
		return "high"
	}
	if strings.EqualFold(strings.TrimSpace(thinking.Type), "disabled") {
		return "minimal"
	}
	if thinking.BudgetTokens <= 0 {
		return "high" // 动态思考 / 未指定预算
	}
	return thinkingLevelFromBudget(float64(thinking.BudgetTokens))
}

// resolveGeminiThinkingVariant 为裸模型名挑选思考深度变体（Gemini 原生请求体）。
// 返回 (映射后的上游模型名, 是否命中)。未命中时调用方应回退到常规 getMappedModel 流程。
func resolveGeminiThinkingVariant(account *Account, requestedModel string, body []byte) (string, bool) {
	return resolveGeminiThinkingVariantForLevel(account, requestedModel, geminiThinkingLevelFromBody(body))
}

// accountHasExplicitModelMapping 判断账号 credentials 里是否有管理员配置的 model_mapping
// （否则 GetModelMapping 返回的是平台默认映射）。
func accountHasExplicitModelMapping(account *Account) bool {
	if account == nil {
		return false
	}
	raw, _ := account.Credentials["model_mapping"].(map[string]any)
	for _, value := range raw {
		if _, ok := value.(string); ok {
			return true
		}
	}
	return false
}

// resolveGeminiThinkingVariantForLevel 是协议无关内核：调用方按自身协议推导 preferred 档位
// （Gemini 原生读 generationConfig.thinkingConfig，Claude/OpenAI 兼容层读 effort 与
// budget_tokens），此处只做候选查找与降级。适用于 gemini-* 裸名与统一档位模型族。
func resolveGeminiThinkingVariantForLevel(account *Account, requestedModel string, preferred string) (string, bool) {
	if account == nil {
		return "", false
	}
	model := strings.TrimSpace(strings.TrimPrefix(requestedModel, "models/"))
	// Retired 3.1 names are served only through an administrator's own mapping.
	if strings.HasPrefix(model, "gemini-3.1-") {
		return "", false
	}
	unified := antigravityUnifiedTierFamilies[model]
	if (!strings.HasPrefix(model, "gemini-") && !unified) || hasGeminiThinkingVariantSuffix(model) {
		return "", false
	}
	mapping := account.GetModelMapping()
	if len(mapping) == 0 {
		return "", false
	}
	explicit := accountHasExplicitModelMapping(account)
	// 裸名已映射到其他具体模型（如 gemini-3.8-flash → gemini-3.8-flash-tiered、
	// gemini-3.1-pro → gemini-pro-agent）时尊重该别名；只有平台默认映射里统一档位模型族的
	// 固定档位（如 claude-opus-5-5 → claude-opus-5-5-high）让位于按思考强度选档。
	// 裸名映射到自身（前端持久化的默认目录、ensureAntigravityDefaultPassthroughs 注入的条目）
	// 时继续解析变体，避免把上游不存在的裸名直接发出导致 404；对已在映射表中的真实裸模型
	// （如 gemini-2.5-flash），仅查找精确变体键以避免被通配符误匹配。
	mapped, modelMatched := resolveRequestedModelInMapping(mapping, model)
	pinned := modelMatched && strings.TrimSpace(mapped) != model
	if pinned && (explicit || !unified) {
		return "", false
	}
	builtinAllowed := unified && (!explicit || modelMatched)

	ladder, ok := antigravityTierLadders[preferred]
	if !ok {
		ladder = antigravityTierLadders["high"]
	}
	for _, level := range ladder {
		candidate := model + "-" + level
		var (
			variantMapped  string
			variantMatched bool
		)
		if modelMatched {
			variantMapped, variantMatched = mapping[candidate]
		} else {
			variantMapped, variantMatched = resolveRequestedModelInMapping(mapping, candidate)
		}
		if variantMatched && strings.TrimSpace(variantMapped) != "" {
			return variantMapped, true
		}
		if builtinAllowed && antigravityBuiltinTierModels[candidate] {
			return candidate, true
		}
	}
	return "", false
}
