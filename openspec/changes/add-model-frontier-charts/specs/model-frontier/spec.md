## Purpose

规定全站模型评测（成本/速度 vs 智能）的统计口径、Artificial Analysis 数据源、模型匹配、缓存与可见性。

## ADDED Requirements

### Requirement: 评测基于全站请求且与当前用户无关
系统 MUST 用时间窗口内全站所有用户的 `usage_logs` 计算评测；用户端与管理端 MUST 得到同一组点与坐标值。窗口 MUST 为 `1d`、`7d`、`30d` 之一，缺省 `7d`，其余值 MUST 返回 400 `INVALID_MODEL_FRONTIER_WINDOW`。

#### Scenario: 不同用户看到相同结果
- **WHEN** 用户 A 与用户 B 在同一缓存周期内请求 `GET /usage/model-frontier?window=7d`
- **THEN** 两者返回的点集合、成本与 TPS MUST 相同

### Requirement: 成本口径
每个点的 `cost_per_million_tokens` MUST 等于该点所含桶中 `actual_cost > 0` 的 token 计费文本请求的 `Σactual_cost ÷ Σ(input+output+cache_creation+cache_read) × 1e6`。计费请求数小于 5 时 MUST 为 null。按次、按图、视频计费与含图片输出的请求 MUST 被排除。

#### Scenario: 合并别名后的单价
- **WHEN** `claude-opus-4-5-20251101@high` 计费 $6 / 2M token，`claude-opus-4-5@high` 计费 $3 / 1M token，二者匹配到同一 AA 变体
- **THEN** 合并点的成本 MUST 为 $3.00 / 1M token

### Requirement: 速度口径
每个桶的速度 MUST 为窗口内按 `created_at` 倒序最近 50 条有效 TPS 样本（口径同 `usageLogOutputTPSFilterExpr`）的算术平均；合并点 MUST 按样本数加权。样本数小于 5 时 `avg_output_tps` MUST 为 null。

#### Scenario: 样本不足
- **WHEN** 某桶窗口内只有 3 条有效样本
- **THEN** 该点 MUST NOT 出现在速度图上

### Requirement: 推理强度参与匹配
统计维度 MUST 为 (请求模型, 实际转发的推理强度)。系统 MUST 在同一模型族的 AA 变体中选择与推理强度最接近的变体，并在结果中标注 `match_type`：`exact`、`approx`、`alias` 或 `manual`。

#### Scenario: 精确档位
- **WHEN** 请求 `claude-fable-5-2`、推理强度 `xhigh`，AA 存在 `Claude Fable 5.2 (xhigh)`
- **THEN** 该点 MUST 使用 `Claude Fable 5.2 (xhigh)` 的智能分，`match_type` 为 `exact`

#### Scenario: 档位缺失时就近偏低
- **WHEN** 请求 `gpt-5`、推理强度 `xhigh`，AA 只有 minimal/low/medium/high 四档
- **THEN** 系统 MUST 选择 `GPT-5 (high)`，`match_type` 为 `approx`

#### Scenario: 模型名携带模式词
- **WHEN** 请求 `grok-4-1-fast-non-reasoning` 且未声明推理强度
- **THEN** 系统 MUST 选择 `Grok 4.1 Fast (Non-reasoning)`

### Requirement: 别名规则优先
管理员别名规则 MUST 先于自动匹配生效，按行序第一条命中。目标为数字时 MUST 使用该数字作为智能分；目标为 `-` 时该桶 MUST 不参与绘图且不计入未匹配列表。保存含语法错误的规则 MUST 返回 400。

#### Scenario: 手动评分
- **WHEN** 规则 `internal-model => 33` 且 `internal-model` 有足够计费请求
- **THEN** 该点智能分 MUST 为 33，`score_source` 为 `manual`

### Requirement: Artificial Analysis 数据源
系统 MUST 使用 `x-api-key` 调用 `/api/v2/language/models/free` 并遍历全部分页，只保留带智能分的条目，落库后供所有实例使用。快照未满 24 小时 MUST NOT 重新拉取；失败后 1 小时内 MUST NOT 自动重试。任何接口 MUST NOT 返回 API Key，错误信息中的 Key MUST 被脱敏。

#### Scenario: Key 无效
- **WHEN** 管理员保存了无效 Key
- **THEN** 保存 MUST 成功，配置视图的 `source.last_error` MUST 包含 `HTTP 401` 且不含 Key 原文

### Requirement: 用户端隐藏经营数据
用户端响应 MUST NOT 包含 `requests`、`billed_tokens`、`actual_cost`、`unmatched`、`alias_errors`、`source.last_error`、`source.last_attempt_at`。管理端响应 MUST 包含这些字段。

#### Scenario: 用户视图
- **WHEN** 普通用户请求评测
- **THEN** 响应 JSON MUST NOT 含 `"requests"` 与 `"actual_cost"` 字段
