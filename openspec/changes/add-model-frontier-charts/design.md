## Context

- `usage_logs` 记录每次请求的 `requested_model`/`model`、转发给上游的 `reasoning_effort`、各类 token、`actual_cost`（用户实际扣费）、`duration_ms` 等；扣费失败的占位行 `actual_cost = 0`。
- 已有端到端输出 TPS 口径 `usageLogOutputTPSFilterExpr`（输出 token > 0、耗时 > 0、排除图片/视频/Live）。
- 已有表达式索引 `(COALESCE(NULLIF(BTRIM(requested_model), ''), model), created_at DESC, id DESC)`。
- Artificial Analysis（AA）V2 API：旧端点 `/api/v2/data/llms/models` 已于 2026-11-04 下线；免费层使用 `/api/v2/language/models/free`，需 `x-api-key`，分页（每页 200），每 24 小时 100 次配额，必须署名。条目名形如 `Claude Fable 5.2 (max)`、`GPT-6 Sol (Daybreak Blue, max)`、`Claude 4.5 Sonnet (Non-reasoning)`、`Kimi K2 Thinking`，评分字段 `evaluations.artificial_analysis_intelligence_index`，厂商色 `model_creator.color`。

## Goals / Non-Goals

**Goals**
- 用全站请求衡量本站模型的真实成本与速度，与公认智能分对照，画出帕累托前沿。
- 模型名与推理强度尽量自动、合理地对应到 AA 变体；自动匹配不了时管理员可以低成本修正。
- 对用户只暴露评测所需的派生指标，不泄露全站经营数据。
- 查询开销可控：重复访问不重复扫库，不重复消耗 AA 配额。

**Non-Goals**
- 不做按用户、API Key、分组的评测（评测对象是模型，不是人）。
- 不引入其他评分源（LMArena 等），不在本站跑基准测试。
- 不新增表或迁移。

## Decisions

### D1 统计口径
- **范围**：全站，时间窗口 1d / 7d / 30d，终点为当前时刻。
- **分桶**：`(COALESCE(NULLIF(TRIM(requested_model),''), model), COALESCE(LOWER(NULLIF(TRIM(reasoning_effort),'')),''))`。推理强度用实际转发值（分组策略改写后的强度才决定模型行为）。
- **成本**：只统计 token 计费的文本请求（排除按次/按图/视频与图片输出）。`cost_per_million = Σactual_cost ÷ Σ(input+output+cache_creation+cache_read) × 1e6`，分子分母都只取 `actual_cost > 0` 的行，避免扣费失败占位与免费流量把单价拉向 0；计费请求数 < 5 时不出成本点。
- **速度**：每个桶取窗口内最近 50 条有效 TPS 样本的平均值（每条 `output_tokens*1000/duration_ms` 的算术平均）；样本 < 5 时不出速度点。实现为 `unnest(models, efforts) + LEFT JOIN LATERAL (… ORDER BY created_at DESC LIMIT 50)`，模型表达式与索引表达式一致，热门模型只读几十行。速度查询只对已匹配到智能分的桶执行。
- **合并**：同一 AA 变体 + 同一推理强度的多个请求模型名合并为一个点：成本按金额/ token 求和后再除；TPS 按样本数加权平均；展示名取请求量最大的模型名。

### D2 AA 数据源
- 配置（API Key、别名规则）与快照分别存在 settings 两个键里；配置视图永远不回显 Key，错误信息中出现 Key 时替换为 `***`。
- 刷新策略：快照超过 24 小时才刷新；无快照时首个请求同步拉取，有旧快照时先返回旧数据、后台刷新；失败后 1 小时内不重试（内存节流），失败信息写入快照的 `last_error` 供管理端查看。刷新前先重新读库，若其他实例已刷新则直接复用。
- 管理端保存新 Key 时立即同步拉取一次；另提供「立即拉取」。
- AA 请求复用 `update.proxy_url` 代理配置，与定价远程拉取一致。
- 快照只保留有智能分的条目及必要字段（id、slug、name、厂商、厂商色、发布日期、分数）。

### D3 模型匹配
两边命名差异大（`claude-opus-4-5-20251101` vs `Claude Opus 4.5 (Reasoning)`），采用"模型族 + 推理档位"两步：

1. **模型族**：两边都归一为无序 token 集合——小写、取 `/` 后段、去 Bedrock 前后缀、去日期（`YYYYMMDD`、`YYYY-MM-DD`、结尾 `-MM-DD`）、`4-5`→`4.5`、`v3.2`→`3.2`、`2.0`→`2`、去 `preview/latest/exp/it` 与 `001` 类噪声、`non-reasoning` 合并为单词。AA 侧只取括号外的基础名。按以下顺序逐级放宽查找：精确 → 去 4/6 位日期 token → 去品牌词（kimi、openai…） → 去日期+品牌；若仍未命中，再剥离模型名里的模式词（thinking、high、max…）重复上述过程，被剥离的词作为推理强度提示。
2. **推理档位**：AA 括号限定词解析为 档位（minimal…max）/ Reasoning / Non-reasoning / 无档位 / 未知限定词（如 `Daybreak Blue`、`Nov '24`）。在同族候选中打分选最小：
   - 请求带推理强度：同档位得 0；不同档位按阶梯距离计分，等距偏向较低档（避免高估）；`none` 对应 Non-reasoning；Reasoning 视作 high 档。
   - 请求未带推理强度：优先无档位变体，其次按 medium 就近；模型名带 `-thinking` 时优先 Reasoning 变体。
   - 未知限定词每个 +1.5 分；同分取发布日期较新的。
   - 结果标记为 `exact`（档位精确对应或候选唯一）或 `approx`。
3. **别名规则**（管理员，优先于自动匹配）：每行 `模型[@强度] => 目标`，模型支持 `*`，强度省略/`*` 为任意、`default` 为未声明。目标依次尝试 AA slug / id / 完整名称（锁定条目，`alias`）→ AA 基础名（再按强度选档，`alias`）→ 数字（手动分，`manual`）→ `-`（排除）。保存时校验语法。

### D4 缓存与权限
- 快照按窗口缓存 10 分钟（singleflight 合并并发构建），配置保存或 AA 刷新时通过代次号失效；代次在目录就绪后读取，构建期间发生的失效不会被旧结果覆盖。
- 管理端与用户端共享同一份缓存；用户视图在返回前拷贝并清除 `requests`/`billed_tokens`/`actual_cost`、未匹配列表、别名错误、数据源错误。
- 用户端接口挂在 `/usage` 组下，沿用重查询限流。

### D5 前端
- `utils/paretoFrontier.ts`：二维前沿，y 越高越好，x 方向可选（成本越低越好 / 速度越高越好），结果按 x 升序便于连线。
- `ModelFrontierChart.vue`：chart.js 散点图；成本轴对数刻度（仅 1/2/5 刻度标签）；前沿虚线 + 前沿点描边；厂商色取 AA `model_creator.color`，对当前主题对比度过低时换色；前沿点必标注，点数 ≤ 12 时全部标注，标签做矩形碰撞规避；tooltip 展示 AA 变体名、成本、TPS 与样本数、合并模型名、匹配方式（管理端另含请求数与收入）。
- `ModelFrontierPanel.vue`：窗口切换（记忆到 localStorage）、刷新、提示条（未配置 / 拉取失败 / 别名错误）、署名、管理端未匹配列表与配置入口。
- `ModelFrontierConfigDialog.vue`：数据源状态、API Key（留空保留、可清除）、别名规则编辑（点击未匹配模型快速追加规则）、立即拉取。

## Risks / Trade-offs

- **自动匹配误差**：AA 命名会变，推理档位也不总能一一对应。以 `match_type` 透明标注，并提供别名规则兜底。
- **成本含缓存 token**：缓存命中率高的模型（如 Claude Code 场景）单价会显著偏低，这是"实际每 token 花费"的真实反映；图表副标题与坐标轴已注明口径。
- **端到端 TPS 含首字等待与推理 token**：与页面已有 TPS 口径一致，但与 AA 的"输出速度"不完全相同。
- **30 天窗口扫描成本**：成本聚合需扫描窗口内全站行，与现有管理端模型统计同量级；通过 10 分钟缓存 + singleflight 控制频率。
- **快照体积**：约数百条 × ~200 字节，存于 settings 表，`GetAllSettings` 会一并读取，影响可忽略。
