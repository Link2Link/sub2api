## Why

使用记录页目前只能看到"用了多少、花了多少"，无法回答"本站这些模型哪个更划算、哪个更快"。模型的真实成本（用户实际付费，受分组倍率、缓存命中影响）和真实速度（经过本站链路、上游账号后的 TPS）只有本站自己的请求记录才能反映；而"模型有多聪明"需要一个公认的外部评分。把两者放到一张图上并画出帕累托前沿，用户和管理员都能一眼看出性价比最优、速度最优的模型与推理档位。

评测的对象是"本站当前提供的模型"，因此统计必须基于**全站所有用户**的请求，而不是当前用户自己的请求；同一份结果同时展示给管理端和用户端。

## What Changes

- 用户端 `/usage` 与管理端 `/admin/usage` 新增「模型评测（全站）」区域，包含两张散点图卡片，均绘制帕累托前沿：
  - **成本 vs 智能**：横轴为每百万 token 实际成本（对数刻度）＝ 全站用户实际付费 `actual_cost` ÷ 计费 token（输入+输出+缓存读+缓存写）× 1e6；纵轴为 Artificial Analysis Intelligence Index。左上为优。
  - **速度 vs 智能**：横轴为每个"模型 × 推理强度"最近 50 次有效请求的平均输出 TPS（端到端口径，与页面现有 TPS 一致）；纵轴同上。右上为优。
- 统计维度为 (请求模型, 实际转发的推理强度)；同一 AA 变体、同一推理强度的多个请求模型名（如带/不带日期后缀）合并为一个点。
- 自带时间窗口（近 24 小时 / 近 7 天 / 近 30 天，默认 7 天），不受页面日期与 API Key/分组等个人筛选影响。
- 智能分来自 Artificial Analysis 免费接口 `GET /api/v2/language/models/free`：管理员在管理端「数据源配置」中填写 API Key，服务端每 24 小时拉取一次并落库（settings 表），多实例共享、重启不重复消耗每日 100 次配额。
- 模型名与推理强度的自动匹配 + 管理员别名规则（可指定 AA 条目、按基础名自动选档、手动给分或排除）。
- 用户端隐藏请求量、计费 token、费用总额等经营数据与诊断信息；管理端额外展示这些数据、未匹配模型列表和数据源错误。
- 图表下方注明数据来源 Artificial Analysis（API 使用条款要求署名）。

## Capabilities

### New Capabilities
- `model-frontier`：全站模型成本/速度 vs 智能评测、AA 数据源配置与模型匹配。

## Impact

- **数据库**：无迁移。复用 settings 表的两个键：`artificial_analysis_config`（API Key 与别名规则）、`artificial_analysis_snapshot`（AA 目录快照）。速度查询命中已有索引 `idx_usage_logs_effective_requested_model_created`。
- **后端**：新增 `service/model_frontier_service.go`、`service/model_frontier_match.go`、`repository/usage_log_repo_model_frontier.go`、`pkg/usagestats/model_frontier_types.go`；用户端与管理端 `UsageHandler` 通过 setter 注入服务（构造函数签名不变）；wire 重新生成。
- **接口**：
  - 用户端 `GET /api/v1/usage/model-frontier?window=1d|7d|30d`
  - 管理端 `GET /api/v1/admin/usage/model-frontier`、`GET|PUT /api/v1/admin/usage/model-frontier/config`、`POST /api/v1/admin/usage/model-frontier/refresh`
  - 权限目录：`GET /usage/model-frontier` 归入 `usage.read`；配置接口仅完整管理员可用。
- **前端**：新增 `ModelFrontierChart.vue`、`ModelFrontierPanel.vue`、`ModelFrontierConfigDialog.vue`、`utils/paretoFrontier.ts`；两个 UsageView 引入面板；中英文 i18n。
