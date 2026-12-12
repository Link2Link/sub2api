package service

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// 本文件实现"sub2api 请求模型名 + 推理强度"到 Artificial Analysis (AA) 模型条目的匹配。
//
// 两边命名差异很大：
//   - sub2api 侧是 API 模型 ID：claude-opus-4-5-20251101、gpt-5.1-codex、gemini-3.1-pro-high、kimi-k2-thinking
//   - AA 侧是展示名 + 括号变体：Claude Opus 4.5 (Reasoning)、GPT-5.1 Codex (high)、Kimi K2 Thinking、
//     GPT-6 Sol (Daybreak Blue, max)
//
// 匹配分两步：
//  1. 模型族：把两边都归一成"无序 token 集合"（版本号 4-5 → 4.5、去日期/去 preview 等噪声、
//     去厂商前缀），按 精确 → 去日期 → 去品牌词 → 去模式词(thinking/high…) 的顺序逐级放宽查找。
//  2. 推理强度：评测图按同一模型族中 AA 可见的最高推理档位取分；
//     管理员显式指定的别名规则仍可锁定某个具体变体。
//
// 自动匹配不可能覆盖所有命名，管理员可用别名规则覆盖（见 parseFrontierAliasRules）。

// 推理强度阶梯；none 等价于 AA 的 "Non-reasoning"。
var frontierEffortLevels = map[string]int{
	"none":       0,
	"minimal":    1,
	"low":        2,
	"medium":     3,
	"high":       4,
	"xhigh":      5,
	"persistent": 6,
	"max":        7,
	"ultra":      8,
}

// AA "(Reasoning)" 变体视作 high 档。
const frontierReasoningLevel = 4

// normalizeFrontierEffort 归一化推理强度字符串：小写、去分隔符，并合并同义写法。
func normalizeFrontierEffort(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	v = strings.NewReplacer("-", "", "_", "", " ", "").Replace(v)
	switch v {
	case "extrahigh":
		return "xhigh"
	case "nonreasoning", "nothinking", "nonthinking", "disabled", "off":
		return "none"
	}
	return v
}

type aaVariantKind int

const (
	aaVariantPlain        aaVariantKind = iota // 无推理档位括号，如 "GPT-4o"
	aaVariantEffort                            // 明确档位，如 "(high)"
	aaVariantReasoning                         // "(Reasoning)" / "(Thinking)"
	aaVariantNonReasoning                      // "(Non-reasoning)"
)

// aaVariant 是一条 AA 模型条目解析后的匹配视图。
type aaVariant struct {
	model *ArtificialAnalysisModel
	kind  aaVariantKind
	level int // effort/reasoning/non-reasoning 的阶梯值；plain 为 -1
	extra int // 无法识别的括号限定词数量（如 "Daybreak Blue"、"Sep '25"），匹配时降权
}

var aaParenRe = regexp.MustCompile(`\(([^()]*)\)`)

// splitAAName 拆出 AA 展示名的基础名与括号限定词。
func splitAAName(name string) (string, []string) {
	var qualifiers []string
	for _, m := range aaParenRe.FindAllStringSubmatch(name, -1) {
		for _, part := range strings.Split(m[1], ",") {
			if q := strings.TrimSpace(part); q != "" {
				qualifiers = append(qualifiers, q)
			}
		}
	}
	base := strings.TrimSpace(aaParenRe.ReplaceAllString(name, " "))
	return base, qualifiers
}

func classifyAAQualifiers(qualifiers []string) (aaVariantKind, int, int) {
	kind := aaVariantPlain
	level := -1
	extra := 0
	nonReasoning := false
	for _, q := range qualifiers {
		n := normalizeFrontierEffort(q)
		if lvl, ok := frontierEffortLevels[n]; ok {
			if n == "none" {
				nonReasoning = true
			} else {
				kind, level = aaVariantEffort, lvl
			}
			continue
		}
		switch n {
		case "reasoning", "thinking", "adaptivereasoning", "adaptivethinking", "extendedthinking", "reasoningmode":
			if kind == aaVariantPlain {
				kind, level = aaVariantReasoning, frontierReasoningLevel
			}
			continue
		}
		extra++
	}
	// "(Non-reasoning, High)" 这类变体里的档位是关闭推理时的输出强度，整体仍按不推理处理，
	// 不能与同名的 "(High)" 推理变体抢同一个档位。
	if nonReasoning {
		kind, level = aaVariantNonReasoning, 0
	}
	return kind, level, extra
}

var (
	aaDateDashRe      = regexp.MustCompile(`(19|20)\d{2}-\d{2}-\d{2}`)
	aaDate8Re         = regexp.MustCompile(`(^|[^0-9])(19|20)\d{6}([^0-9]|$)`)
	aaBedrockVerRe    = regexp.MustCompile(`-v\d+:\d+$`)
	aaBedrockPrefixRe = regexp.MustCompile(`^(?:(?:us|eu|apac|global|jp|au)\.)?(?:anthropic|amazon|meta|mistral|cohere|ai21|deepseek|qwen|openai|google|moonshot|minimax|zai)\.`)
	aaShortNumberRe   = regexp.MustCompile(`^\d{1,2}$`)
	aaVPrefixRe       = regexp.MustCompile(`^v(\d+(?:\.\d+)*)$`)
	aaTrailingZeroRe  = regexp.MustCompile(`^(\d+)\.0$`)
	aaZeroPaddedRe    = regexp.MustCompile(`^0\d{2}$`)
	aaDateTokenRe     = regexp.MustCompile(`^(\d{4}|\d{6})$`)
	// 结尾的 -MM-DD 日期后缀，如 gemini-2.5-flash-lite-preview-06-17。
	aaMonthDaySuffixRe = regexp.MustCompile(`[-_ ](0[1-9]|1[0-2])[-_](0[1-9]|[12]\d|3[01])$`)
	// non-reasoning / no-thinking 等否定写法先合并成单词，避免拆分后被误读为"开启推理"。
	aaNegatedModeRe = regexp.MustCompile(`\bnon?[-_ ]?(reasoning|thinking)\b`)
)

// 两侧都丢弃的噪声词。
var aaNoiseTokens = map[string]bool{
	"preview": true, "latest": true, "exp": true, "experimental": true, "beta": true, "it": true,
}

// 品牌/厂商词：AA 展示名常带（"Kimi K3.1 Pro"），而 API 模型 ID 常省略（"k3.1-pro"），放宽匹配时两侧都去掉。
var aaBrandTokens = map[string]bool{
	"kimi": true, "moonshot": true, "moonshotai": true, "openai": true, "anthropic": true, "google": true,
	"meta": true, "xai": true, "alibaba": true, "zhipu": true, "zai": true, "amazon": true, "microsoft": true,
	"nvidia": true, "ibm": true, "tencent": true, "baidu": true, "bytedance": true,
}

// 模型 ID 里表达推理模式/档位的词：仅在严格匹配失败后剥离，并作为推理强度提示。
var aaModeTokens = map[string]string{
	"thinking":     "reasoning",
	"reasoning":    "reasoning",
	"nothinking":   "none",
	"nonthinking":  "none",
	"nonreasoning": "none",
	"minimal":      "minimal",
	"low":          "low",
	"medium":       "medium",
	"high":         "high",
	"xhigh":        "xhigh",
	"max":          "max",
	"ultra":        "ultra",
	"persistent":   "persistent",
	"instant":      "none",
}

// frontierModelTokens 把模型 ID 或 AA 基础名归一成 token 列表（未排序、未去重）。
func frontierModelTokens(raw string) []string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	s = aaBedrockVerRe.ReplaceAllString(s, "")
	s = aaBedrockPrefixRe.ReplaceAllString(s, "")
	s = aaNegatedModeRe.ReplaceAllString(s, "non$1")
	s = aaDateDashRe.ReplaceAllString(s, " ")
	s = aaDate8Re.ReplaceAllString(s, "$1 $3")
	s = aaMonthDaySuffixRe.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, s)

	parts := strings.Fields(s)
	tokens := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.Trim(p, ".")
		if p == "" {
			continue
		}
		// "4-5" / "v3-2" 形式的版本号合并为 "4.5" / "v3.2"；4 位以上数字视为日期，不参与合并。
		if n := len(tokens); n > 0 && aaShortNumberRe.MatchString(p) {
			prev := tokens[n-1]
			if last := prev[len(prev)-1]; last >= '0' && last <= '9' && !aaDateTokenRe.MatchString(prev) {
				tokens[n-1] = prev + "." + p
				continue
			}
		}
		tokens = append(tokens, p)
	}

	out := tokens[:0]
	for _, t := range tokens {
		if m := aaVPrefixRe.FindStringSubmatch(t); m != nil {
			t = m[1]
		}
		if m := aaTrailingZeroRe.FindStringSubmatch(t); m != nil {
			t = m[1]
		}
		if aaNoiseTokens[t] || aaZeroPaddedRe.MatchString(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// stripFrontierModeTokens 去掉模型 ID 里的模式/档位词，返回剩余 token 与推理强度提示。
func stripFrontierModeTokens(tokens []string) ([]string, string) {
	out := make([]string, 0, len(tokens))
	hint := ""
	for _, t := range tokens {
		if h, ok := aaModeTokens[t]; ok {
			if hint == "" || h != "reasoning" {
				hint = h
			}
			continue
		}
		out = append(out, t)
	}
	return out, hint
}

const (
	aaKeyFull = iota
	aaKeyNoDate
	aaKeyNoBrand
	aaKeyNoBrandNoDate
	aaKeyKinds
)

func frontierTokenKey(tokens []string, dropDates, dropBrands bool) string {
	set := make(map[string]struct{}, len(tokens))
	for _, t := range tokens {
		if dropDates && aaDateTokenRe.MatchString(t) {
			continue
		}
		if dropBrands && aaBrandTokens[t] {
			continue
		}
		set[t] = struct{}{}
	}
	if len(set) == 0 {
		return ""
	}
	keys := make([]string, 0, len(set))
	for t := range set {
		keys = append(keys, t)
	}
	sort.Strings(keys)
	return strings.Join(keys, " ")
}

func frontierTokenKeys(tokens []string) [aaKeyKinds]string {
	return [aaKeyKinds]string{
		aaKeyFull:          frontierTokenKey(tokens, false, false),
		aaKeyNoDate:        frontierTokenKey(tokens, true, false),
		aaKeyNoBrand:       frontierTokenKey(tokens, false, true),
		aaKeyNoBrandNoDate: frontierTokenKey(tokens, true, true),
	}
}

// aaMatchIndex 是 AA 目录的匹配索引。
type aaMatchIndex struct {
	byKey  [aaKeyKinds]map[string][]*aaVariant
	bySlug map[string]*aaVariant
	byID   map[string]*aaVariant
	byName map[string]*aaVariant
}

func newAAMatchIndex(models []ArtificialAnalysisModel) *aaMatchIndex {
	idx := &aaMatchIndex{
		bySlug: make(map[string]*aaVariant, len(models)),
		byID:   make(map[string]*aaVariant, len(models)),
		byName: make(map[string]*aaVariant, len(models)),
	}
	for k := range idx.byKey {
		idx.byKey[k] = make(map[string][]*aaVariant)
	}
	for i := range models {
		m := &models[i]
		base, qualifiers := splitAAName(m.Name)
		kind, level, extra := classifyAAQualifiers(qualifiers)
		v := &aaVariant{model: m, kind: kind, level: level, extra: extra}
		if slug := strings.ToLower(strings.TrimSpace(m.Slug)); slug != "" {
			idx.bySlug[slug] = v
		}
		if id := strings.ToLower(strings.TrimSpace(m.ID)); id != "" {
			idx.byID[id] = v
		}
		if name := strings.ToLower(strings.TrimSpace(m.Name)); name != "" {
			idx.byName[name] = v
		}
		keys := frontierTokenKeys(frontierModelTokens(base))
		for k, key := range keys {
			if key == "" {
				continue
			}
			idx.byKey[k][key] = append(idx.byKey[k][key], v)
		}
	}
	return idx
}

// lookupFamily 按逐级放宽的顺序查找模型族候选，返回候选变体与模型名中的推理强度提示。
func (idx *aaMatchIndex) lookupFamily(model string) ([]*aaVariant, string) {
	if idx == nil {
		return nil, ""
	}
	full := frontierModelTokens(model)
	if len(full) == 0 {
		return nil, ""
	}
	sets := []struct {
		tokens []string
		hint   string
	}{{tokens: full}}
	if stripped, hint := stripFrontierModeTokens(full); len(stripped) > 0 && len(stripped) != len(full) {
		sets = append(sets, struct {
			tokens []string
			hint   string
		}{tokens: stripped, hint: hint})
	}
	for _, set := range sets {
		keys := frontierTokenKeys(set.tokens)
		for k := 0; k < aaKeyKinds; k++ {
			if keys[k] == "" {
				continue
			}
			if candidates := idx.byKey[k][keys[k]]; len(candidates) > 0 {
				return candidates, set.hint
			}
		}
	}
	return nil, ""
}

// lookupTarget 解析别名规则右侧：AA slug / id / 完整展示名；都不是时按基础名查模型族。
func (idx *aaMatchIndex) lookupTarget(target string) (*aaVariant, []*aaVariant) {
	if idx == nil {
		return nil, nil
	}
	t := strings.ToLower(strings.TrimSpace(target))
	if v := idx.bySlug[t]; v != nil {
		return v, nil
	}
	if v := idx.byID[t]; v != nil {
		return v, nil
	}
	if v := idx.byName[t]; v != nil {
		return v, nil
	}
	family, _ := idx.lookupFamily(target)
	return nil, family
}

type frontierEffortTarget struct {
	mode  int // 0=未知(默认) 1=明确档位 2=仅知开启推理
	level int
}

func resolveFrontierEffortTarget(effort, hint string) frontierEffortTarget {
	if lvl, ok := frontierEffortLevels[normalizeFrontierEffort(effort)]; ok {
		return frontierEffortTarget{mode: 1, level: lvl}
	}
	if hint == "reasoning" {
		return frontierEffortTarget{mode: 2, level: frontierReasoningLevel}
	}
	if lvl, ok := frontierEffortLevels[hint]; ok {
		return frontierEffortTarget{mode: 1, level: lvl}
	}
	return frontierEffortTarget{}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// scoreAAVariant 越小越匹配。
func scoreAAVariant(v *aaVariant, target frontierEffortTarget) float64 {
	var score float64
	switch target.mode {
	case 1: // 明确档位
		switch v.kind {
		case aaVariantEffort:
			score = 2 * float64(absInt(v.level-target.level))
			if v.level > target.level {
				score += 0.25 // 等距时偏向较低档，避免高估
			}
		case aaVariantReasoning:
			if target.level == 0 {
				score = 8
			} else {
				score = 2*float64(absInt(frontierReasoningLevel-target.level)) + 0.5
			}
		case aaVariantNonReasoning:
			score = 2*float64(target.level) + 0.5
			if target.level == 0 {
				score = 0
			}
		default:
			score = 3
		}
	case 2: // 只知道开启了推理
		switch v.kind {
		case aaVariantReasoning:
			score = 0
		case aaVariantEffort:
			score = 1 + float64(absInt(v.level-frontierReasoningLevel))
		case aaVariantNonReasoning:
			score = 8
		default:
			score = 3
		}
	default: // 请求未声明推理强度
		switch v.kind {
		case aaVariantPlain:
			score = 0
		case aaVariantNonReasoning:
			score = 4
		default:
			score = 1 + float64(absInt(v.level-frontierEffortLevels["medium"]))
		}
	}
	return score + 1.5*float64(v.extra)
}

// pickAAVariant 在候选里按推理强度选最佳变体；exact 表示档位精确对应（或候选唯一且无档位）。
func pickAAVariant(candidates []*aaVariant, effort, hint string) (*aaVariant, bool) {
	if len(candidates) == 0 {
		return nil, false
	}
	target := resolveFrontierEffortTarget(effort, hint)
	var best *aaVariant
	bestScore := 0.0
	for _, v := range candidates {
		score := scoreAAVariant(v, target)
		if best == nil || score < bestScore || (score == bestScore && aaVariantNewer(v, best)) {
			best, bestScore = v, score
		}
	}
	exact := bestScore < 0.5 || (len(candidates) == 1 && best.kind == aaVariantPlain && best.extra == 0)
	return best, exact
}

// pickHighestAAVariant selects the strongest reasoning variant available in AA.
// The chart deliberately uses this variant for every request bucket of a model,
// so different observed efforts do not create vertically aligned duplicate points.
func pickHighestAAVariant(candidates []*aaVariant) *aaVariant {
	var best *aaVariant
	bestLevel := -1
	for _, v := range candidates {
		level := v.level
		if v.kind == aaVariantPlain {
			level = -1
		}
		if best == nil || level > bestLevel ||
			(level == bestLevel && v.extra < best.extra) ||
			(level == bestLevel && v.extra == best.extra && aaVariantNewer(v, best)) {
			best = v
			bestLevel = level
		}
	}
	return best
}

// aaVariantEffortLabel returns the AA effort label used for the score. It is kept
// separate from the observed request effort because one chart point aggregates
// all observed efforts for the same model.
func aaVariantEffortLabel(v *aaVariant) string {
	if v == nil || v.model == nil {
		return ""
	}
	if v.kind == aaVariantNonReasoning {
		return "none"
	}
	_, qualifiers := splitAAName(v.model.Name)
	for _, qualifier := range qualifiers {
		effort := normalizeFrontierEffort(qualifier)
		if _, ok := frontierEffortLevels[effort]; ok {
			return effort
		}
	}
	if v.kind == aaVariantReasoning {
		return "reasoning"
	}
	return ""
}

func aaVariantNewer(a, b *aaVariant) bool {
	if a.model.ReleaseDate != b.model.ReleaseDate {
		return a.model.ReleaseDate > b.model.ReleaseDate
	}
	return a.model.Slug < b.model.Slug
}

// ---------------------------------------------------------------------------
// 别名规则
// ---------------------------------------------------------------------------

// frontierAliasRule 一行一条：`<模型>[@<推理强度>] => <目标>`，# 开头为注释。
//   - 模型支持 * 通配，大小写不敏感
//   - 推理强度省略或为 * 表示任意；default 表示请求未声明推理强度
//   - 目标：AA slug / id / 完整展示名（直接锁定该条目）；AA 基础名（再按推理强度选档）；
//     数字（手动智能分）；- （不参与绘图）
type frontierAliasRule struct {
	line    int
	pattern *regexp.Regexp
	effort  string // "" 任意；"default" 未声明；其余为归一后的档位
	target  string
}

func parseFrontierAliasRules(text string) ([]frontierAliasRule, []string) {
	var rules []frontierAliasRule
	var errs []string
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		left, right, ok := strings.Cut(line, "=>")
		left, right = strings.TrimSpace(left), strings.TrimSpace(right)
		if !ok || left == "" || right == "" {
			errs = append(errs, "line "+strconv.Itoa(i+1)+": expected `model[@effort] => target`")
			continue
		}
		modelPattern, effort := left, ""
		if at := strings.LastIndex(left, "@"); at >= 0 {
			modelPattern, effort = strings.TrimSpace(left[:at]), strings.TrimSpace(left[at+1:])
		}
		if modelPattern == "" {
			errs = append(errs, "line "+strconv.Itoa(i+1)+": empty model pattern")
			continue
		}
		switch strings.ToLower(effort) {
		case "", "*":
			effort = ""
		case "default":
			effort = "default"
		default:
			effort = normalizeFrontierEffort(effort)
			if _, known := frontierEffortLevels[effort]; !known {
				errs = append(errs, "line "+strconv.Itoa(i+1)+": unknown reasoning effort "+strconv.Quote(effort))
				continue
			}
		}
		quoted := regexp.QuoteMeta(strings.ToLower(modelPattern))
		pattern := regexp.MustCompile("^" + strings.ReplaceAll(quoted, `\*`, ".*") + "$")
		rules = append(rules, frontierAliasRule{line: i + 1, pattern: pattern, effort: effort, target: right})
	}
	return rules, errs
}

func matchFrontierAliasRule(rules []frontierAliasRule, model, effort string) *frontierAliasRule {
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	normalizedEffort := normalizeFrontierEffort(effort)
	for i := range rules {
		r := &rules[i]
		if !r.pattern.MatchString(lowerModel) {
			continue
		}
		switch r.effort {
		case "":
		case "default":
			if normalizedEffort != "" {
				continue
			}
		default:
			if r.effort != normalizedEffort {
				continue
			}
		}
		return r
	}
	return nil
}

// ---------------------------------------------------------------------------
// 对外匹配入口
// ---------------------------------------------------------------------------

const (
	FrontierMatchExact   = "exact"   // 模型族与推理档位都精确对应
	FrontierMatchApprox  = "approx"  // 模型族对应，推理档位取最接近的变体
	FrontierMatchHighest = "highest" // 模型族对应，固定取 AA 可见的最高推理档位
	FrontierMatchAlias   = "alias"   // 管理员别名规则指定
	FrontierMatchManual  = "manual"  // 管理员手动给分
)

type frontierScoreMatch struct {
	variant     *aaVariant
	manualScore *float64
	matchType   string
	excluded    bool
	note        string // 未匹配原因（仅管理端诊断）
}

func (m frontierScoreMatch) matched() bool {
	return !m.excluded && (m.variant != nil || m.manualScore != nil)
}

func matchFrontierScore(idx *aaMatchIndex, rules []frontierAliasRule, model, effort string) frontierScoreMatch {
	if rule := matchFrontierAliasRule(rules, model, effort); rule != nil {
		target := strings.TrimSpace(rule.target)
		if target == "-" {
			return frontierScoreMatch{excluded: true}
		}
		if score, err := strconv.ParseFloat(target, 64); err == nil {
			if score < 0 || score > 1000 {
				return frontierScoreMatch{note: "alias line " + strconv.Itoa(rule.line) + ": score out of range"}
			}
			return frontierScoreMatch{manualScore: &score, matchType: FrontierMatchManual}
		}
		exactVariant, family := idx.lookupTarget(target)
		if exactVariant != nil {
			return frontierScoreMatch{variant: exactVariant, matchType: FrontierMatchAlias}
		}
		if v, _ := pickAAVariant(family, effort, ""); v != nil {
			return frontierScoreMatch{variant: v, matchType: FrontierMatchAlias}
		}
		return frontierScoreMatch{note: "alias line " + strconv.Itoa(rule.line) + ": target not found in Artificial Analysis catalog"}
	}

	candidates, hint := idx.lookupFamily(model)
	if len(candidates) == 0 {
		return frontierScoreMatch{note: "no Artificial Analysis model matched"}
	}
	v, exact := pickAAVariant(candidates, effort, hint)
	matchType := FrontierMatchApprox
	if exact {
		matchType = FrontierMatchExact
	}
	return frontierScoreMatch{variant: v, matchType: matchType}
}

// matchFrontierHighestScore matches a model without using the observed request
// effort for automatic scoring. Explicit effort-scoped aliases remain honored.
func matchFrontierHighestScore(idx *aaMatchIndex, rules []frontierAliasRule, model, effort string) frontierScoreMatch {
	if rule := matchFrontierAliasRule(rules, model, effort); rule != nil {
		target := strings.TrimSpace(rule.target)
		if target == "-" {
			return frontierScoreMatch{excluded: true}
		}
		if score, err := strconv.ParseFloat(target, 64); err == nil {
			if score < 0 || score > 1000 {
				return frontierScoreMatch{note: "alias line " + strconv.Itoa(rule.line) + ": score out of range"}
			}
			return frontierScoreMatch{manualScore: &score, matchType: FrontierMatchManual}
		}
		exactVariant, family := idx.lookupTarget(target)
		if exactVariant != nil {
			return frontierScoreMatch{variant: exactVariant, matchType: FrontierMatchAlias}
		}
		if rule.effort != "" && rule.effort != "default" {
			if v, _ := pickAAVariant(family, effort, ""); v != nil {
				return frontierScoreMatch{variant: v, matchType: FrontierMatchAlias}
			}
		} else if v := pickHighestAAVariant(family); v != nil {
			return frontierScoreMatch{variant: v, matchType: FrontierMatchAlias}
		}
		return frontierScoreMatch{note: "alias line " + strconv.Itoa(rule.line) + ": target not found in Artificial Analysis catalog"}
	}

	candidates, _ := idx.lookupFamily(model)
	if len(candidates) == 0 {
		return frontierScoreMatch{note: "no Artificial Analysis model matched"}
	}
	if v := pickHighestAAVariant(candidates); v != nil {
		return frontierScoreMatch{variant: v, matchType: FrontierMatchHighest}
	}
	return frontierScoreMatch{note: "no Artificial Analysis model matched"}
}
