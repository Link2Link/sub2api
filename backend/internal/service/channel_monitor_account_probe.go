package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// 渠道监控「账号探活」：antigravity 这类上游没有公开 endpoint+api_key 接口
// （cloudcode-pa v1internal 需 OAuth access_token + project_id + 协议包装），
// 无法走 providerAdapters 的通用 HTTP 探活。改为借关联账号的凭据，复用网关
// 账号测试链路（AntigravityGatewayService.TestConnectionWithPrompt：token 刷新、
// 模型映射、v1internal 包装、重试与代理全部与真实转发一致）发 challenge 请求，
// 判定口径与 endpoint 探活相同（challenge 校验 + 延迟阈值）。
//
// 与 endpoint 探活的差异：
//   - 无 endpoint，不做 origin ping（PingLatencyMs 恒为 nil）
//   - 自定义 headers / body 快照不参与（请求体由网关链路构造）

// monitorAccountProber 账号探活依赖（AntigravityGatewayService 天然满足）。
type monitorAccountProber interface {
	TestConnectionWithPrompt(ctx context.Context, account *Account, modelID string, prompt string) (*TestConnectionResult, error)
}

// runAccountProbeChecks 对 primary + extra 模型并发执行账号探活。
// 每个模型各自加载一次账号：token provider 可能就地回填 account.Credentials
// （如 project_id），共享同一个 *Account 并发写 map 会直接 panic。
func (s *ChannelMonitorService) runAccountProbeChecks(ctx context.Context, m *ChannelMonitor) []*CheckResult {
	models := append([]string{m.PrimaryModel}, m.ExtraModels...)
	results := make([]*CheckResult, len(models))

	var wg sync.WaitGroup
	for i, model := range models {
		wg.Add(1)
		go func(i int, model string) {
			defer wg.Done()
			results[i] = s.runAccountProbeForModel(ctx, m, model)
		}(i, model)
	}
	wg.Wait()
	return results
}

// runAccountProbeForModel 单模型账号探活。不返回 error：失败统一包装进 CheckResult。
func (s *ChannelMonitorService) runAccountProbeForModel(ctx context.Context, m *ChannelMonitor, model string) *CheckResult {
	account, err := s.loadProbeAccount(ctx, m)
	if err != nil {
		return accountProbeErrorResult(model, err.Error())
	}
	return runAccountProbe(ctx, s.accountProber, account, model)
}

// loadProbeAccount 加载并校验探活用的关联账号（未关联 / 加载失败 / 平台失配均报错）。
func (s *ChannelMonitorService) loadProbeAccount(ctx context.Context, m *ChannelMonitor) (*Account, error) {
	if s.accountProber == nil {
		return nil, errors.New("account prober is not configured")
	}
	if m.AccountID == nil {
		return nil, errors.New("linked account not found")
	}
	if s.quotaFetcher == nil {
		return nil, errors.New("account loader is not configured")
	}
	account, err := s.quotaFetcher.LoadAccount(ctx, *m.AccountID)
	if err != nil || account == nil {
		return nil, errors.New("linked account not found")
	}
	if err := validateMonitorAccount(account, m.Provider, m.CheckMode); err != nil {
		return nil, err
	}
	return account, nil
}

// runAccountProbe 用指定账号对单个模型发一次 challenge 探活。
// 单次请求受 monitorRequestTimeout 约束，与 endpoint 探活的 HTTP 超时一致。
func runAccountProbe(ctx context.Context, prober monitorAccountProber, account *Account, model string) *CheckResult {
	res := &CheckResult{
		Model:     model,
		Status:    MonitorStatusError,
		CheckedAt: time.Now(),
	}
	if prober == nil {
		res.Message = "account prober is not configured"
		return res
	}

	challenge := generateChallenge()
	reqCtx, cancel := context.WithTimeout(ctx, monitorRequestTimeout)
	defer cancel()

	start := time.Now()
	out, err := prober.TestConnectionWithPrompt(reqCtx, account, model, challenge.Prompt)
	latency := time.Since(start)
	latencyMs := int(latency / time.Millisecond)
	res.LatencyMs = &latencyMs

	if err != nil {
		res.Message = truncateMessage(sanitizeErrorMessage(sanitizeAntigravityErrorText(err.Error())))
		return res
	}
	text := ""
	if out != nil {
		text = strings.TrimSpace(out.Text)
	}
	if !validateChallenge(text, challenge.Expected) {
		res.Status = MonitorStatusFailed
		res.Message = truncateMessage(sanitizeErrorMessage(fmt.Sprintf("challenge mismatch (expected %s, got %q)", challenge.Expected, text)))
		return res
	}
	return finalizeOperationalOrDegraded(res, latency, latencyMs)
}

// accountProbeErrorResult 账号侧前置失败（未关联 / 未配置 / 平台失配）的结果行。
func accountProbeErrorResult(model, msg string) *CheckResult {
	return &CheckResult{
		Model:     model,
		Status:    MonitorStatusError,
		Message:   truncateMessage(msg),
		CheckedAt: time.Now(),
	}
}
