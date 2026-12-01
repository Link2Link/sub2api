## Context

计费链路（`gateway_usage_billing.go`）对每个请求：
- 余额模式下 `usage_billing_repo.Apply` 扣 `users.balance`，金额是 `QuantizeUsageBillingAmount(ActualCost)`，即 8 位小数、half-away-from-zero；
- 同时写一行 `usage_logs`，其中 `billing_type=0` 表示余额，`actual_cost` 为 `decimal(20,10)`；
- 扣费失败时这一行的 `actual_cost` 被置为 0，简易模式下只写日志、不扣费。

管理员手工调余额走 `adminService.UpdateUserBalance`。它调用 `AdjustBalance`，该方法要求结果不为负，并写一条 `redeem_codes(type=admin_balance)` 作为余额流水。余额流水弹窗与用户「兑换记录」页都读 `redeem_codes`；「累计充值」只统计 `balance` 与 `admin_balance` 两种类型。

`usage_logs` 在 schema 中被声明为只追加表，生产环境可能按月分区。

## Goals / Non-Goals

**Goals**
- 管理员两步完成返还：选择时段，可选地设置筛选条件和比例，确认后余额立即到账。
- 金额与当初实际扣除的金额精确一致，到 8 位小数。
- 任何并发、重试或重叠时段都不会把同一条消耗返还两次。
- 余额流水中留下可识别的记录，并附带返还单审计信息：操作人、时段、筛选条件、比例、条数、金额、前后余额。

**Non-Goals**
- 不返还订阅计费消耗，也不回退订阅窗口用量。
- 不回退 API Key 额度、Key 限速窗口、用户平台限额用量和账号配额。
- 不修改用量日志和任何统计报表。返还是余额补偿，消耗事实保持不变。
- 不提供撤销返还的功能。如需撤销，管理员可以用「退款」扣回余额。
- 不支持任意日期区间，首版只提供 1、3、7 天。

## Decisions

### D1 时段口径：站点时区自然日，截止时刻取预览时刻
`range_start = StartOfDay(range_end) - (period_days-1) 天`，用 `AddDate` 计算以避开夏令时问题；`range_end` 为服务端在预览时取的当前时刻，截断到微秒，与 PostgreSQL `timestamptz` 的精度一致。

预览响应会带回 `range_end`。执行请求必须原样回传 `range_end`，服务端据此重新推导 `range_start`，因此执行范围和预览范围完全相同。`range_end` 的有效区间是 `[now-30min, now+1min]`，超出时返回 `USAGE_REFUND_PREVIEW_EXPIRED`，前端据此自动重新预览。

*备选方案：执行时取当下时刻。* 预览后新产生的消耗也会被一并返还，导致「所见非所退」，因此不采用。

### D2 去重粒度：逐条消耗记录（`usage_refund_items.usage_log_id` 主键）
执行时使用 `INSERT INTO usage_refund_items SELECT … FROM usage_logs … ON CONFLICT (usage_log_id) DO NOTHING RETURNING actual_cost` 一步完成两件事：认领待返还的记录，并汇总它们的金额。

- 并发执行时，后到的事务会等待先到事务提交，然后跳过已被认领的行，不会双退。
- 先返还「今天」再返还「近 7 天」时，第二次只会返还还没返还过的记录。
- 不同分组或模型的筛选结果互不影响，无需比较筛选条件的交集。
- 预览开始后才写入、但时间落在时段内的日志（异步写日志存在秒级延迟），在后续返还中仍然可以返还，不会丢失。

*备选方案：按时间区间去重*，即只存返还单的时间区间，用 `NOT EXISTS` 判断覆盖。这个方案在有分组或模型筛选时需要比较筛选条件的交集，而且区间边界上迟到写入的日志会被永久跳过，因此不采用。
*备选方案：给 `usage_logs` 加 `refund_id` 列。* 这违背只追加约定，大批量 UPDATE 还会制造死元组，分区表上的风险也更高，因此不采用。

明细表体量很小：每次返还每条日志一行，约 50 B。返还属于低频人工操作，表增长可以忽略。

### D3 金额口径
- 每条记录的消耗按 `ROUND(actual_cost, 8)` 计算，与扣费时 `QuantizeUsageBillingAmount` 的精度和舍入规则一致。
- 返还金额为 `ROUND(SUM(消耗) * ratio_percent / 100, 8)`，全程使用 `numeric` 计算，不经过 float。
- 如果返还金额为 0（例如极小消耗乘以 1%），按「无可返还」处理，不认领任何记录。

### D4 单事务执行（repository 层纯 SQL，与 `usage_billing_repo` 同模式）
1. 插入 `usage_refunds`，金额先写 0。
2. 认领明细并汇总条数和消耗。条数为 0 时回滚，返回 `USAGE_REFUND_NOTHING_TO_REFUND`。
3. 回写 `request_count`、`consumed_amount` 和 `refund_amount`。
4. 加余额：`UPDATE users SET balance = balance + $amt WHERE id = $id AND deleted_at IS NULL RETURNING old/new`。
   - 不使用 `AdjustBalance`：它要求结果 ≥ 0，余额已透支为负的用户会被误拒。
   - 不累加 `total_recharged`，返还不算充值。
   - 用户在这一步才被锁行，持锁时间极短，不会阻塞该用户正在进行的计费。
5. 写 `redeem_codes(type='usage_refund', status='used', value=amount, notes)`，并把它的 id、前后余额回写到返还单。
6. 提交事务。提交后在 service 层失效 API Key 认证快照缓存和余额缓存，处理方式与 `UpdateUserBalance` 一致。

### D5 筛选维度
- 分组按 `COALESCE(group_id, 0)` 匹配，0 表示「无分组」的历史 Key。
- 模型使用与用量页「请求模型」相同的表达式：`COALESCE(NULLIF(TRIM(requested_model), ''), model)`。
- 两个维度之间是 AND 关系，维度内部是 OR 关系。空数组表示不筛选。

预览返回的是「分组 × 模型」二维明细，最多 500 行。前端在本地根据勾选的条件和比例实时算出返还金额，不必反复请求；执行时由服务端按同样条件重新计算并认领。

### D6 余额流水与可见性
- 新增流水类型 `usage_refund`。
- 写入的是单次使用的 `redeem_codes` 行（`max_uses` 默认 1，`used_by`/`used_at` 已填）。迁移 253 的触发器 `redeem_single_use_count` 与 `redeem_single_use_history` 会在同一事务内把它镜像进 `redeem_code_usages`，余额流水与用户兑换记录都读这张表，所以无需额外写入，处理方式与 `admin_balance` 相同。
- 它不在 `SumPositiveBalanceByUser` 统计的类型中，因此不计入累计充值。
- 不调用 `tryAccrueAffiliateRebateForAdminRecharge`，不触发邀请返利。
- DTO 的备注下发规则加入 `usage_refund`，用户可以在「兑换记录」看到管理员填写的说明。
- 备注留空时，前端会自动生成「用量返还：起止日期 · 比例」作为默认说明，在当前管理员语言下生成，后端不涉及 i18n。

### D7 权限与审计
- 新增全站权限 `users.usage.refund`（财务类），覆盖预览和执行两个接口。预览会暴露用户的用量构成，所以不单独拆出读权限。
- 预览不返回余额，执行响应只返回返还单，不包含前后余额。前后余额落库供审计，但不下发，避免绕开 `users.balance.read` 拿到余额。
- `operator_user_id` 记录操作的管理员。管理端写操作同时会经过现有的审计日志中间件。
- 执行接口包在 `executeAdminIdempotentJSON` 中。前端为每份预览生成一个 `Idempotency-Key`，网络重试时会重放首次结果。

### D8 简易模式
`cfg.RunMode == simple` 时两个接口都返回 `USAGE_REFUND_UNAVAILABLE_IN_SIMPLE_MODE`。前端在 `authStore.isSimpleMode` 为真时不显示菜单项。

## Data Model

```sql
usage_refunds(
  id BIGSERIAL PK, user_id BIGINT, period_days SMALLINT,
  range_start/range_end TIMESTAMPTZ, group_ids BIGINT[], models TEXT[],
  ratio_percent SMALLINT CHECK 1..100, request_count INT,
  consumed_amount/refund_amount DECIMAL(20,8),
  balance_before/balance_after DECIMAL(20,8) NULL,
  redeem_code_id BIGINT NULL, operator_user_id BIGINT NULL,
  notes TEXT, created_at TIMESTAMPTZ)
  INDEX (user_id, created_at DESC)

usage_refund_items(
  usage_log_id BIGINT PK, refund_id BIGINT FK→usage_refunds ON DELETE CASCADE,
  user_id BIGINT, actual_cost DECIMAL(20,8), created_at TIMESTAMPTZ)
  INDEX (refund_id)
```

## API

`GET /api/v1/admin/users/:id/usage-refund/preview?period_days=1|3|7`

```json
{
  "user_id": 7, "period_days": 3, "timezone": "Asia/Shanghai",
  "range_start": "2026-11-29T00:00:00+08:00", "range_end": "2026-12-01T16:19:30.123456+08:00",
  "items": [{"group_id": 3, "group_name": "Claude", "model": "claude-sonnet-4-5",
             "refundable_count": 120, "refundable_amount": 3.21,
             "refunded_count": 10, "refunded_amount": 0.4}],
  "truncated": false,
  "recent_refunds": [{"id": 11, "period_days": 1, "range_start": "…", "range_end": "…",
                      "group_ids": [], "models": [], "ratio_percent": 100,
                      "request_count": 10, "consumed_amount": 0.4, "refund_amount": 0.4,
                      "operator_user_id": 1, "notes": "…", "created_at": "…"}]
}
```

`POST /api/v1/admin/users/:id/usage-refund`，带 `Idempotency-Key` 请求头

```json
{"period_days": 3, "range_end": "2026-12-01T16:19:30.123456+08:00",
 "group_ids": [3], "models": [], "ratio_percent": 50, "notes": "上游故障补偿"}
```

返回值为该笔返还单，结构与 `recent_refunds` 的元素相同。

错误码：
- `USAGE_REFUND_INVALID_PERIOD`、`USAGE_REFUND_INVALID_RATIO`、`USAGE_REFUND_INVALID_FILTER`：400，参数不合法。
- `USAGE_REFUND_PREVIEW_EXPIRED`：409，预览已过期。
- `USAGE_REFUND_NOTHING_TO_REFUND`：409，没有可返还的消耗。
- `USAGE_REFUND_UNAVAILABLE_IN_SIMPLE_MODE`：409，简易模式下不可用。
- `USER_NOT_FOUND`：404。

## UI

在「更多」菜单的「退款」下方新增「用量返还」，图标为 `arrowPath` 或回退箭头。对话框从上到下依次是：

1. 用户信息与当前余额。
2. 时段分段按钮：今天、近 3 天、近 7 天，下方显示具体起止时间和时区。
3. 分组多选与模型多选，选项来自预览，只列出时段内有余额消耗的项，默认全部。
4. 返还比例：输入框加 100%、50% 快捷按钮。
5. 汇总卡片，包括：
   - 时段内余额消耗；
   - 已返还过、将自动跳过的部分；
   - 本次可返还的消耗与条数；
   - 返还金额，即可返还消耗 × 比例；
   - 返还后余额（估算值）。
6. 最近返还记录，可折叠。
7. 备注。
8. 确认按钮直接显示金额，例如「确认返还 $12.34」。金额为 0 或预览加载中时禁用。

## Risks / Trade-offs

- **大用户 7 天数据量**：认领语句一次插入的行数等于返还条数，十万级行数也只需秒级完成。用户行锁只在最后一步余额 UPDATE 时持有，不影响计费。
- **管理员误操作**：比例有上限，而且同一条消耗只能返还一次，所以最坏情况就是全额返还一次。如需撤销，可以用「退款」扣回。
- **日志保留期清理**：`usage_logs` 被清理后，对应的返还明细仍会保留，审计不受影响。明细不再需要参与去重，但保留下来的成本可以忽略。
