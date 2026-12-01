## Purpose

规定管理员按自然日时段，把用户余额计费的消耗返还到余额的行为，包括预览、执行、去重、金额精度、余额流水与权限。

## ADDED Requirements

### Requirement: 返还时段按站点时区自然日计算
系统 MUST 只接受 1、3、7 三种时段天数。时段的起点 MUST 为截止时刻在站点时区所在日的 00:00，再往前推 `period_days-1` 个自然日；截止时刻 MUST 为预览时的服务端时刻。执行请求 MUST 携带预览返回的截止时刻，系统 MUST 用它重新推导起点。截止时刻早于当前 30 分钟或晚于当前 1 分钟时，系统 MUST 拒绝执行，并返回 `USAGE_REFUND_PREVIEW_EXPIRED`。

#### Scenario: 近 3 天
- **WHEN** 站点时区为 Asia/Shanghai，管理员于 2026-12-01 16:19 预览近 3 天
- **THEN** 时段 MUST 为 2026-11-29 00:00 至 2026-12-01 16:19（+08:00）

#### Scenario: 预览过期
- **WHEN** 管理员在预览 40 分钟后才点击确认
- **THEN** 系统 MUST 返回 409 `USAGE_REFUND_PREVIEW_EXPIRED`，且 MUST NOT 修改余额

### Requirement: 只返还余额计费的消耗
系统 MUST 只统计和返还 `billing_type = 0` 且 `actual_cost > 0` 的用量记录。每条记录的消耗金额 MUST 为 `ROUND(actual_cost, 8)`。

#### Scenario: 订阅消耗被排除
- **WHEN** 用户在时段内既有余额计费请求，也有订阅计费请求
- **THEN** 预览与执行 MUST 只包含余额计费请求

### Requirement: 分组、模型筛选与返还比例
系统 MUST 支持按分组 ID 列表和模型列表筛选，空列表表示不筛选。两个维度之间 MUST 取交集。分组 ID 为 0 表示无分组；模型 MUST 按「请求模型」匹配，即 `requested_model`，为空时回退 `model`。返还比例 MUST 为 1 到 100 的整数，返还金额 MUST 等于 `ROUND(可返还消耗合计 × 比例 / 100, 8)`。

#### Scenario: 按分组半额返还
- **WHEN** 管理员选择分组 A、比例 50%，分组 A 的可返还消耗为 $10
- **THEN** 用户余额 MUST 增加 $5，分组 A 的这些记录 MUST 被标记为已返还
- **THEN** 其他分组的记录 MUST 仍可返还

### Requirement: 每条消耗最多返还一次
系统 MUST 以用量记录 ID 为粒度记录已返还状态。任何后续返还（无论时段、筛选条件或比例如何）MUST 跳过已返还的记录。并发执行 MUST NOT 让同一条记录被返还两次。

#### Scenario: 重叠时段
- **WHEN** 管理员先返还「今天」，再返还「近 7 天」
- **THEN** 第二次 MUST 只返还今天之前 6 天的消耗，以及第一次截止之后新增的今天消耗

#### Scenario: 并发提交
- **WHEN** 两个管理员同时对同一用户执行相同时段的返还
- **THEN** 两次返还的总金额 MUST 等于该时段的可返还消耗，MUST NOT 翻倍

### Requirement: 执行是原子的
认领返还记录、写返还单、增加余额、写余额流水 MUST 在同一个数据库事务内完成。没有可返还记录，或返还金额为 0 时，系统 MUST 返回 409 `USAGE_REFUND_NOTHING_TO_REFUND`，且 MUST NOT 写入任何数据。余额增加 MUST NOT 受「结果不能为负」的约束，透支用户同样可以返还。返还 MUST NOT 计入累计充值，MUST NOT 触发邀请返利。

#### Scenario: 透支用户
- **WHEN** 用户余额为 -$2，返还 $3
- **THEN** 返还 MUST 成功，余额 MUST 变为 $1

### Requirement: 余额流水与审计
每次成功返还 MUST 写入一条 `redeem_codes` 记录，其中 `type = usage_refund`、`status = used`、`value` 为返还金额，`notes` 为管理员备注。用户的兑换记录 MUST 展示该记录及备注。返还单 MUST 记录操作人、时段、筛选条件、比例、条数、消耗金额、返还金额与前后余额。

#### Scenario: 余额流水
- **WHEN** 返还成功
- **THEN** 管理员的余额流水弹窗与用户的兑换记录页 MUST 显示一条「用量返还 +$金额」
- **THEN** 「累计充值」MUST 保持不变

### Requirement: 权限与运行模式
预览接口与执行接口 MUST 需要权限 `users.usage.refund`（受限管理密钥需显式授予）。两个接口的响应 MUST NOT 包含用户余额。简易运行模式下两个接口 MUST 返回 `USAGE_REFUND_UNAVAILABLE_IN_SIMPLE_MODE`，前端 MUST 隐藏入口。

#### Scenario: 受限管理密钥
- **WHEN** 管理密钥只有 `users.balance.write` 权限
- **THEN** 调用用量返还接口 MUST 被拒绝
