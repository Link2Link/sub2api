//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// --- stubs ---

// stubAccountProber 模拟 AntigravityGatewayService.TestConnectionWithPrompt：
// 默认解出 challenge 并作答；可按模型注入错误或固定回复。
type stubAccountProber struct {
	mu       sync.Mutex
	calls    []string
	accounts []*Account
	errs     map[string]error
	replies  map[string]string
}

func (p *stubAccountProber) TestConnectionWithPrompt(_ context.Context, account *Account, modelID string, prompt string) (*TestConnectionResult, error) {
	p.mu.Lock()
	p.calls = append(p.calls, modelID)
	p.accounts = append(p.accounts, account)
	p.mu.Unlock()

	if err := p.errs[modelID]; err != nil {
		return nil, err
	}
	if reply, ok := p.replies[modelID]; ok {
		return &TestConnectionResult{Text: reply, MappedModel: modelID}, nil
	}
	return &TestConnectionResult{Text: answerFromChallengePrompt(prompt), MappedModel: modelID}, nil
}

// concurrentAccountSource 并发安全的账号源，每次返回独立副本（模拟 GetByID 每次新建对象）。
type concurrentAccountSource struct {
	mu       sync.Mutex
	accounts map[int64]*Account
	calls    int
}

func (s *concurrentAccountSource) GetByID(_ context.Context, id int64) (*Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	acc, ok := s.accounts[id]
	if !ok {
		return nil, errors.New("not found")
	}
	clone := *acc
	return &clone, nil
}

func newAccountProbeService(t *testing.T, monitor *ChannelMonitor, accounts map[int64]*Account) (*ChannelMonitorService, *quotaModeRepoStub, *stubAccountProber, *concurrentAccountSource) {
	t.Helper()
	repo := &quotaModeRepoStub{monitor: monitor}
	svc := newQuotaModeService(repo)
	source := &concurrentAccountSource{accounts: accounts}
	svc.SetQuotaFetcher(&ChannelMonitorQuotaFetcher{
		usage:    &stubMonitorUsageSource{usage: &UsageInfo{FiveHour: &UsageProgress{Utilization: 10}}},
		accounts: source,
		cache:    make(map[int64]monitorQuotaCacheEntry),
	})
	prober := &stubAccountProber{}
	svc.SetAccountProber(prober)
	return svc, repo, prober, source
}

func antigravityProbeMonitor(id int64, checkMode string, accountID *int64) *ChannelMonitor {
	return &ChannelMonitor{
		ID:              id,
		Name:            "ag-probe",
		Provider:        MonitorProviderAntigravity,
		APIMode:         MonitorAPIModeChatCompletions,
		APIKey:          "NEW:", // 账号探活型监控存的加密空串
		PrimaryModel:    "claude-sonnet-4-6",
		ExtraModels:     []string{"gemini-3-flash"},
		Enabled:         true,
		IntervalSeconds: 60,
		CheckMode:       checkMode,
		AccountID:       accountID,
	}
}

// --- RunCheck：antigravity 探活走关联账号 ---

func TestRunCheck_AntigravityProbeUsesLinkedAccount(t *testing.T) {
	svc, repo, prober, source := newAccountProbeService(t,
		antigravityProbeMonitor(1, MonitorCheckModeProbe, int64Ptr(7)),
		map[int64]*Account{7: {ID: 7, Platform: domain.PlatformAntigravity, Type: AccountTypeOAuth}},
	)

	results, err := svc.RunCheck(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, results, 2)
	for _, r := range results {
		require.Equal(t, MonitorStatusOperational, r.Status, r.Message)
		require.NotNil(t, r.LatencyMs)
		require.Nil(t, r.PingLatencyMs, "account probe has no endpoint to ping")
		require.Nil(t, r.Quota, "pure probe mode carries no quota snapshot")
	}
	require.Equal(t, "claude-sonnet-4-6", results[0].Model)
	require.Equal(t, "gemini-3-flash", results[1].Model)
	require.ElementsMatch(t, []string{"claude-sonnet-4-6", "gemini-3-flash"}, prober.calls)

	// 每个模型各自加载账号副本，避免并发共享同一 *Account。
	require.Equal(t, 2, source.calls)
	require.Len(t, prober.accounts, 2)
	require.NotSame(t, prober.accounts[0], prober.accounts[1])
	for _, acc := range prober.accounts {
		require.Equal(t, int64(7), acc.ID)
	}

	require.Len(t, repo.history, 2)
	require.Equal(t, []int64{1}, repo.markedIDs)
}

func TestRunCheck_AntigravityProbeErrorsAndChallengeMismatch(t *testing.T) {
	svc, _, prober, _ := newAccountProbeService(t,
		antigravityProbeMonitor(2, MonitorCheckModeProbe, int64Ptr(7)),
		map[int64]*Account{7: {ID: 7, Platform: domain.PlatformAntigravity, Type: AccountTypeOAuth}},
	)
	prober.errs = map[string]error{"claude-sonnet-4-6": errors.New("API 返回 429: quota exhausted")}
	prober.replies = map[string]string{"gemini-3-flash": "I cannot answer that"}

	results, err := svc.RunCheck(context.Background(), 2)
	require.NoError(t, err)
	require.Len(t, results, 2)

	require.Equal(t, MonitorStatusError, results[0].Status)
	require.Contains(t, results[0].Message, "429")
	require.NotNil(t, results[0].LatencyMs)

	require.Equal(t, MonitorStatusFailed, results[1].Status)
	require.Contains(t, results[1].Message, "challenge mismatch")
}

func TestRunCheck_AntigravityQuotaProbeAttachesSnapshot(t *testing.T) {
	svc, repo, _, _ := newAccountProbeService(t,
		antigravityProbeMonitor(3, MonitorCheckModeQuotaProbe, int64Ptr(7)),
		map[int64]*Account{7: {ID: 7, Platform: domain.PlatformAntigravity, Type: AccountTypeOAuth}},
	)

	results, err := svc.RunCheck(context.Background(), 3)
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, MonitorStatusOperational, results[0].Status)
	require.NotNil(t, results[0].Quota)
	require.True(t, results[0].Quota.Success)
	require.Nil(t, results[1].Quota)
	require.NotNil(t, repo.history[0].Quota)
}

func TestRunCheck_AntigravityProbeFailsClosed(t *testing.T) {
	t.Run("unlinked account", func(t *testing.T) {
		svc, _, prober, _ := newAccountProbeService(t,
			antigravityProbeMonitor(4, MonitorCheckModeProbe, nil), nil)
		results, err := svc.RunCheck(context.Background(), 4)
		require.NoError(t, err)
		require.Len(t, results, 2)
		for _, r := range results {
			require.Equal(t, MonitorStatusError, r.Status)
			require.Contains(t, r.Message, "linked account not found")
		}
		require.Empty(t, prober.calls)
	})

	t.Run("deleted account", func(t *testing.T) {
		svc, _, prober, _ := newAccountProbeService(t,
			antigravityProbeMonitor(5, MonitorCheckModeProbe, int64Ptr(404)), nil)
		results, err := svc.RunCheck(context.Background(), 5)
		require.NoError(t, err)
		require.Equal(t, MonitorStatusError, results[0].Status)
		require.Contains(t, results[0].Message, "linked account not found")
		require.Empty(t, prober.calls)
	})

	t.Run("platform mismatch", func(t *testing.T) {
		svc, _, prober, _ := newAccountProbeService(t,
			antigravityProbeMonitor(6, MonitorCheckModeProbe, int64Ptr(8)),
			map[int64]*Account{8: {ID: 8, Platform: domain.PlatformGemini}},
		)
		results, err := svc.RunCheck(context.Background(), 6)
		require.NoError(t, err)
		require.Equal(t, MonitorStatusError, results[0].Status)
		require.Contains(t, results[0].Message, "must match")
		require.Empty(t, prober.calls)
	})

	t.Run("prober not configured", func(t *testing.T) {
		svc, _, _, _ := newAccountProbeService(t,
			antigravityProbeMonitor(7, MonitorCheckModeProbe, int64Ptr(7)),
			map[int64]*Account{7: {ID: 7, Platform: domain.PlatformAntigravity, Type: AccountTypeOAuth}},
		)
		var nilGateway *AntigravityGatewayService
		svc.SetAccountProber(nilGateway) // typed-nil 视为未注入
		results, err := svc.RunCheck(context.Background(), 7)
		require.NoError(t, err)
		require.Equal(t, MonitorStatusError, results[0].Status)
		require.Contains(t, results[0].Message, "not configured")
	})
}

// 账号探活型监控即使 api key 解密失败（存量脏数据）也照常探活：探活不用 key。
func TestRunCheck_AntigravityProbeIgnoresAPIKeyDecryptFailure(t *testing.T) {
	monitor := antigravityProbeMonitor(8, MonitorCheckModeProbe, int64Ptr(7))
	monitor.APIKey = "garbage"
	svc, _, _, _ := newAccountProbeService(t, monitor,
		map[int64]*Account{7: {ID: 7, Platform: domain.PlatformAntigravity, Type: AccountTypeOAuth}})

	results, err := svc.RunCheck(context.Background(), 8)
	require.NoError(t, err)
	require.Equal(t, MonitorStatusOperational, results[0].Status)
}

// --- 校验：账号探活型 provider ---

func TestValidateProbeAPIKey_AntigravityProbeNeedsNoKey(t *testing.T) {
	svc := NewChannelMonitorService(nil, &duplicateChannelMonitorEncryptor{})
	for _, mode := range []string{MonitorCheckModeProbe, MonitorCheckModeQuotaProbe, MonitorCheckModeQuota} {
		m := &ChannelMonitor{Provider: MonitorProviderAntigravity, CheckMode: mode, APIKey: "NEW:"}
		require.NoError(t, svc.validateProbeAPIKey(m, ""), mode)
	}
}

func TestRevalidateLinkedAccount_AntigravityProbeRequiresAccount(t *testing.T) {
	svc := NewChannelMonitorService(nil, nil)
	svc.SetQuotaFetcher(newQuotaModeFetcher(map[int64]*Account{
		1: {ID: 1, Platform: domain.PlatformAntigravity, Type: AccountTypeOAuth},
		2: {ID: 2, Platform: domain.PlatformGemini},
	}, nil))

	ok := &ChannelMonitor{Provider: MonitorProviderAntigravity, CheckMode: MonitorCheckModeProbe, AccountID: int64Ptr(1)}
	require.NoError(t, svc.revalidateLinkedAccount(context.Background(), ok))
	require.NotNil(t, ok.AccountID, "antigravity probe keeps its account")

	missing := &ChannelMonitor{Provider: MonitorProviderAntigravity, CheckMode: MonitorCheckModeProbe}
	require.ErrorIs(t, svc.revalidateLinkedAccount(context.Background(), missing), ErrChannelMonitorAccountRequired)

	deleted := &ChannelMonitor{Provider: MonitorProviderAntigravity, CheckMode: MonitorCheckModeProbe, AccountID: int64Ptr(404)}
	require.ErrorIs(t, svc.revalidateLinkedAccount(context.Background(), deleted), ErrChannelMonitorAccountRequired)
	require.NotNil(t, deleted.AccountID, "must not silently unbind the probe credential source")

	mismatch := &ChannelMonitor{Provider: MonitorProviderAntigravity, CheckMode: MonitorCheckModeProbe, AccountID: int64Ptr(2)}
	require.ErrorIs(t, svc.revalidateLinkedAccount(context.Background(), mismatch), ErrChannelMonitorProviderIncompatible)
}

func TestValidateMonitorModeFields_AntigravityProbe(t *testing.T) {
	require.ErrorIs(t, validateMonitorModeFields(&ChannelMonitor{
		Provider: MonitorProviderAntigravity, CheckMode: MonitorCheckModeProbe,
	}), ErrChannelMonitorAccountRequired)
	require.NoError(t, validateMonitorModeFields(&ChannelMonitor{
		Provider: MonitorProviderAntigravity, CheckMode: MonitorCheckModeProbe, AccountID: int64Ptr(1),
	}), "endpoint is not required")
	// 非账号探活型 provider 语义不变。
	require.ErrorIs(t, validateMonitorModeFields(&ChannelMonitor{
		Provider: MonitorProviderKimi, CheckMode: MonitorCheckModeProbe,
	}), ErrChannelMonitorInvalidEndpoint)
}

func TestDuplicateChannelMonitorAntigravityProbeReencryptsEmptyKey(t *testing.T) {
	source := antigravityProbeMonitor(42, MonitorCheckModeProbe, int64Ptr(9))
	source.APIKey = "OLD:"
	repo := &duplicateChannelMonitorRepoStub{source: source}
	svc := NewChannelMonitorService(repo, &duplicateChannelMonitorEncryptor{})

	dup, err := svc.Duplicate(context.Background(), 42, 7, "admin:7", "op-ag")
	require.NoError(t, err)
	require.Equal(t, MonitorCheckModeProbe, dup.CheckMode)
	require.Empty(t, dup.APIKey)
	require.Len(t, repo.created, 1)
	require.Equal(t, "NEW:", repo.created[0].APIKey)
}

func TestRunCheck_AntigravityOAuthGateway(t *testing.T) {
	const model = "gemini-2.5-flash"
	monitor := antigravityProbeMonitor(11, MonitorCheckModeProbe, int64Ptr(7))
	monitor.PrimaryModel, monitor.ExtraModels = model, nil
	svc, repo, _, _ := newAccountProbeService(t, monitor, map[int64]*Account{7: {
		ID: 7, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Credentials: map[string]any{
			"access_token": "test-token", "project_id": "test-project", "model_mapping": map[string]any{model: model},
		},
	}})
	upstream := &queuedHTTPUpstreamStub{onCall: func(req *http.Request, stub *queuedHTTPUpstreamStub) {
		body := gjson.ParseBytes(stub.requestBodies[0])
		assert.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
		assert.Equal(t, "/v1internal:streamGenerateContent", req.URL.Path)
		assert.Equal(t, "test-project", body.Get("project").String())
		assert.Equal(t, model, body.Get("model").String())
		prompt := body.Get("request.contents.0.parts.0.text").String()
		assert.Regexp(t, challengeQuestionRegex, prompt)
		event := fmt.Sprintf(`data: {"response":{"candidates":[{"content":{"parts":[{"text":%q}]}}]}}`, answerFromChallengePrompt(prompt))
		stub.responses = []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(event))}}
	}}
	svc.SetAccountProber(&AntigravityGatewayService{tokenProvider: &AntigravityTokenProvider{}, httpUpstream: upstream})
	results, err := svc.RunCheck(context.Background(), monitor.ID)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, MonitorStatusOperational, results[0].Status, results[0].Message)
	require.Equal(t, MonitorStatusOperational, repo.history[0].Status)
	require.Equal(t, 1, upstream.callCount)
}

func TestAntigravityMonitorChangeMode(t *testing.T) {
	monitor := antigravityProbeMonitor(12, MonitorCheckModeQuota, int64Ptr(7))
	monitor.PrimaryModel = MonitorDefaultQuotaModel
	svc, repo, _, source := newAccountProbeService(t, monitor, map[int64]*Account{7: {ID: 7, Platform: PlatformAntigravity, Type: AccountTypeAPIKey}})
	params := ChannelMonitorUpdateParams{CheckMode: strPtr(MonitorCheckModeQuotaProbe)}
	_, err := svc.Update(context.Background(), monitor.ID, params)
	require.ErrorIs(t, err, ErrChannelMonitorProbeRequiresOAuth)
	require.Empty(t, repo.updated)
	source.accounts[7].Type = AccountTypeOAuth
	updated, err := svc.Update(context.Background(), monitor.ID, params)
	require.NoError(t, err)
	require.Equal(t, MonitorDefaultAntigravityModel, updated.PrimaryModel)
	require.Equal(t, int64(7), *updated.AccountID)
}

// --- truncateMessage：中文错误不得被切出非法 UTF-8 ---

func TestTruncateMessage_KeepsValidUTF8(t *testing.T) {
	msg := ""
	for len(msg) < monitorMessageMaxBytes*2 {
		msg += "限流中"
	}
	out := truncateMessage("x" + msg) // 错开字节对齐，迫使截断点落在多字节字符中间
	require.LessOrEqual(t, len(out), monitorMessageMaxBytes)
	require.True(t, utf8.ValidString(out))
}
