## 1. 后端

- [x] 1.1 `pkg/usagestats/model_frontier_types.go`：`ModelEffortKey`、`ModelFrontierCostStat`、`ModelFrontierTPSStat`
- [x] 1.2 `repository/usage_log_repo_model_frontier.go`：全站成本聚合、LATERAL 最近 50 次 TPS；编译期断言实现 `service.ModelFrontierStatsRepository`
- [x] 1.3 `service/model_frontier_match.go`：名称归一、AA 变体解析、逐级放宽查找、推理档位打分、别名规则
- [x] 1.4 `service/model_frontier_service.go`：配置读写、AA 拉取/快照/节流、按窗口缓存与 singleflight、点合并与阈值、用户视图裁剪
- [x] 1.5 用户端与管理端 `UsageHandler` 新增接口（setter 注入），注册路由，`usage.read` 权限加入 `GET /usage/model-frontier`
- [x] 1.6 wire 注册 `ProvideModelFrontierService` 并重新生成 `cmd/server/wire_gen.go`

## 2. 后端测试

- [x] 2.1 匹配器：token 归一化、限定词解析、自动匹配（档位精确/就近/默认/模式词/去日期/去品牌）、别名与错误
- [x] 2.2 服务：AA 分页拉取与 Key 校验、合并与阈值、手动分、排除、未匹配、用户视图裁剪、缓存命中、Key 保存/清除/错误脱敏、过期快照后台刷新与缓存失效
- [x] 2.3 仓储：sqlmock 校验 SQL 形状与扫描；在真实 PostgreSQL 临时表上验证语法与索引命中

## 3. 前端

- [x] 3.1 `api/usage.ts`、`api/admin/usage.ts`：类型与接口
- [x] 3.2 `utils/paretoFrontier.ts` 与单测
- [x] 3.3 `ModelFrontierChart.vue`、`ModelFrontierPanel.vue`、`ModelFrontierConfigDialog.vue`
- [x] 3.4 接入用户端与管理端 `UsageView.vue`；既有页面测试 stub 新面板
- [x] 3.5 中英文 i18n；组件测试
