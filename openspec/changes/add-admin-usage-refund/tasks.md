## 1. 数据模型

- [x] 1.1 新增迁移 `backend/migrations/254_usage_refunds.sql`：`usage_refunds` 和 `usage_refund_items` 两张表、索引与 CHECK 约束（main 上 253 已被共享兑换码占用）

## 2. 后端服务与仓储

- [x] 2.1 新增 `service/usage_refund.go`：类型、错误码、`UsageRefundRepository` 接口；流水类型常量 `AdjustmentTypeUsageRefund = "usage_refund"`
- [x] 2.2 实现 `UsageRefundService`：时段计算（自然日，基于站点时区）、截止时刻有效期校验（-30 分钟到 +1 分钟）、比例与筛选条件的归一化和校验、简易模式拒绝、生成流水码、提交后失效认证缓存和余额缓存
- [x] 2.3 新增 `repository/usage_refund_repo.go`：预览阶段的二维聚合与最近返还单查询；执行阶段在单事务内完成认领（`ON CONFLICT DO NOTHING`，按 id 顺序）、汇总、回写、加余额（不要求非负）、写流水
- [x] 2.4 在 wire 中注册 repository 与 service，并重新生成 `cmd/server/wire_gen.go`

## 3. 接口、路由与权限

- [x] 3.1 `admin.UserHandler` 新增 `PreviewUsageRefund` 和 `ApplyUsageRefund`，执行接口经过 `executeAdminIdempotentJSON`；通过 `SetUsageRefundService` 注入 service（构造函数签名不变）
- [x] 3.2 在 `routes/admin.go` 注册 `GET /users/:id/usage-refund/preview` 与 `POST /users/:id/usage-refund`
- [x] 3.3 在 `adminaccess/catalog.go` 新增权限 `users.usage.refund`
- [x] 3.4 `dto/mappers.go`：`usage_refund` 类型下发备注

## 4. 后端测试

- [x] 4.1 service 单测：时段边界（近 1/3/7 天、UTC 截止、夏令时）、截止时刻过期或超前、非法比例与时段、筛选条件去重与归一化、简易模式、缓存失效、备注截断
- [x] 4.2 handler 单测：预览后执行时原样回传 `range_end`、操作人、响应不含余额、错误码映射
- [x] 4.3 权限测试：`users.usage.refund` 放行两个路由，余额与用量权限不放行
- [x] 4.4 仓储集成测试（真实 PostgreSQL）：预览聚合、8 位舍入、分组筛选与比例、重叠去重、无可返还时不写入、请求模型筛选、透支用户、已删除用户回滚、并发只退一次、流水镜像进 `redeem_code_usages`

## 5. 前端

- [x] 5.1 `api/admin/users.ts`：新增 `previewUsageRefund`、`applyUsageRefund` 及对应类型
- [x] 5.2 新增 `components/admin/user/UserUsageRefundModal.vue`
- [x] 5.3 在 `UsersView.vue` 的「更多」菜单加入口，简易模式下隐藏
- [x] 5.4 余额流水弹窗（含类型筛选）、用户兑换记录页、兑换码类型标签支持 `usage_refund`
- [x] 5.5 i18n：zh/en 的用户管理、兑换记录、兑换码类型、权限标签
- [x] 5.6 组件单测：金额计算（筛选与比例）、提交参数（`range_end`、幂等键、默认备注）、切换时段、过期后自动重新预览、禁用条件；`UsersView` 菜单入口与简易模式隐藏
