## Why

上游故障、错误计费或模型异常时，管理员需要把用户某段时间内被扣掉的费用退回去。目前只能在「充值」里手工算一个金额加回余额：金额要去用量页自己汇总，无法限定分组或模型，也无法防止同一段消耗被重复返还。余额流水里也看不出这笔钱是充值还是补偿。

## What Changes

- 用户管理「更多」菜单新增「用量返还」，打开返还对话框。
- 返还时段按站点时区的**自然日**计算：今天、近 3 天（含今天）、近 7 天（含今天），截止时刻为预览时刻。
- 只返还**余额计费**的消耗（`usage_logs.billing_type = 0` 且 `actual_cost > 0`），退回用户余额。订阅计费的消耗没有扣余额，不在返还范围内。
- 可按**分组**和**模型**（多选，默认全部）筛选，可设置**返还比例**（1%–100%，默认 100%）。
- **每条消耗记录最多返还一次**：已返还的记录自动跳过，与时段、筛选条件和比例无关。即使按 50% 返还过，同一条消耗也不能再返还。
- 先预览再执行：预览按「分组 × 模型」列出可返还消耗和已返还消耗；执行时使用预览时刻作为截止时间，执行结果和预览一致。
- 每次返还都会在余额流水（`redeem_codes`）中写入一条 `usage_refund` 记录，管理员和用户都能看到。这条记录不计入「累计充值」，也不触发邀请返利。
- 新增管理端权限 `users.usage.refund`，供受限管理密钥授权使用。
- 简易模式（simple run mode）下不扣余额，该功能直接拒绝，前端隐藏入口。

## Capabilities

### New Capabilities
- `admin-usage-refund`：按自然日时段、分组与模型筛选和比例，把用户余额计费的消耗退回余额。包含预览、执行、去重、余额流水与权限。

### Modified Capabilities
<!-- openspec/specs 目前为空。 -->

## Impact

- **数据库**：新增迁移 `254_usage_refunds.sql`，包含 `usage_refunds`（返还单）和 `usage_refund_items`（以 `usage_log_id` 为主键的已返还明细，用于去重）两张表。不修改 `usage_logs`，它是只追加表，且可能已分区。
- **后端**：新增 `service/usage_refund.go`（类型、错误、窗口计算与校验）、`repository/usage_refund_repo.go`（预览聚合与单事务执行）。在 `admin.UserHandler` 中新增两个接口，并完成路由、权限目录和 wire 注入。DTO 映射对 `usage_refund` 类型下发备注。
- **管理端 API**：`GET /admin/users/:id/usage-refund/preview`，`POST /admin/users/:id/usage-refund`。
- **前端**：新增 `UserUsageRefundModal.vue`，修改 `UsersView.vue` 菜单；修改余额流水弹窗、用户兑换记录页和兑换码类型的展示；更新中英文 i18n 与权限标签。
- **不变的部分**：不回退 API Key 已用额度、Key 限速窗口、用户平台限额用量和账号配额（上游确实产生了成本），不改动任何用量统计和报表。
