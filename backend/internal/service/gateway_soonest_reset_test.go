//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func accWithWindowEnd(id int64, end *time.Time) accountWithLoad {
	return accountWithLoad{
		account: &Account{
			ID:               id,
			Schedulable:      true,
			Status:           StatusActive,
			SessionWindowEnd: end,
		},
		loadInfo: &AccountLoadInfo{AccountID: id},
	}
}

func TestFilterBySoonestReset_PicksSoonestFutureWindow(t *testing.T) {
	now := time.Now()
	soon := now.Add(1 * time.Hour)
	later := now.Add(24 * time.Hour)
	accounts := []accountWithLoad{
		accWithWindowEnd(1, testTimePtr(later)),
		accWithWindowEnd(2, testTimePtr(soon)),
		accWithWindowEnd(3, testTimePtr(later)),
	}
	got := filterBySoonestReset(accounts)
	require.Len(t, got, 1)
	require.Equal(t, int64(2), got[0].account.ID, "重置时间最早的账号被选中")
}

func TestFilterBySoonestReset_IgnoresNilAndExpiredWindows(t *testing.T) {
	now := time.Now()
	expired := now.Add(-1 * time.Hour)
	active := now.Add(2 * time.Hour)
	accounts := []accountWithLoad{
		accWithWindowEnd(1, nil),                  // 无活跃窗口
		accWithWindowEnd(2, testTimePtr(expired)), // 已过期，视为无活跃窗口
		accWithWindowEnd(3, testTimePtr(active)),  // 唯一活跃窗口
	}
	got := filterBySoonestReset(accounts)
	require.Len(t, got, 1)
	require.Equal(t, int64(3), got[0].account.ID, "仅保留拥有未来重置时间的账号")
}

func TestFilterBySoonestReset_NoActiveWindowReturnsAll(t *testing.T) {
	now := time.Now()
	expired := now.Add(-30 * time.Minute)
	accounts := []accountWithLoad{
		accWithWindowEnd(1, nil),
		accWithWindowEnd(2, testTimePtr(expired)),
	}
	got := filterBySoonestReset(accounts)
	require.Len(t, got, 2, "没有任何账号拥有活跃窗口时，返回原集合不做过滤")
}

func TestFilterBySoonestReset_TiedSoonestKeepsAll(t *testing.T) {
	now := time.Now()
	end := now.Add(90 * time.Minute)
	accounts := []accountWithLoad{
		accWithWindowEnd(1, testTimePtr(end)),
		accWithWindowEnd(2, testTimePtr(end)),
		accWithWindowEnd(3, testTimePtr(now.Add(5*time.Hour))),
	}
	got := filterBySoonestReset(accounts)
	require.Len(t, got, 2, "并列最早重置的账号都保留，交由后续 LRU 决定")
	ids := map[int64]bool{got[0].account.ID: true, got[1].account.ID: true}
	require.True(t, ids[1] && ids[2])
}

func TestFilterBySoonestReset_SingleOrEmptyUnchanged(t *testing.T) {
	require.Empty(t, filterBySoonestReset(nil))
	single := []accountWithLoad{accWithWindowEnd(1, nil)}
	require.Len(t, filterBySoonestReset(single), 1)
}

func TestFilterBySoonestReset_Prefers7dWindowOver5hSessionWindow(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fiveSoon := now.Add(30 * time.Minute)
	fiveLater := now.Add(4 * time.Hour)
	sevenSoon := now.Add(24 * time.Hour)
	sevenLater := now.Add(5 * 24 * time.Hour)

	accounts := []accountWithLoad{
		{
			// 5h 更早，但 7d 更晚
			account: &Account{
				ID:               1,
				Schedulable:      true,
				Status:           StatusActive,
				SessionWindowEnd: &fiveSoon,
				Extra:            map[string]any{"passive_usage_7d_reset": sevenLater.Unix()},
			},
			loadInfo: &AccountLoadInfo{AccountID: 1},
		},
		{
			// 5h 更晚，但 7d 更早 → 应选中
			account: &Account{
				ID:               2,
				Schedulable:      true,
				Status:           StatusActive,
				SessionWindowEnd: &fiveLater,
				Extra:            map[string]any{"passive_usage_7d_reset": sevenSoon.Unix()},
			},
			loadInfo: &AccountLoadInfo{AccountID: 2},
		},
	}

	got := filterBySoonestResetAt(accounts, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(2), got[0].account.ID, "存在 7d 窗口时应按 7d 重置时间最近优先")
}

func TestFilterBySoonestReset_7dWindowNotMixedWith5hOnlyAccount(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fiveSoon := now.Add(10 * time.Minute)
	sevenActive := now.Add(3 * 24 * time.Hour)

	accounts := []accountWithLoad{
		{
			// 只有 5h 窗口（虽然绝对时间比 7d 早）
			account: &Account{
				ID:               1,
				Schedulable:      true,
				Status:           StatusActive,
				SessionWindowEnd: &fiveSoon,
			},
			loadInfo: &AccountLoadInfo{AccountID: 1},
		},
		{
			// 有活跃 7d 窗口 → 存在 7d 窗口时以 7d 为依据
			account: &Account{
				ID:          2,
				Schedulable: true,
				Status:      StatusActive,
				Extra:       map[string]any{"passive_usage_7d_reset": float64(sevenActive.Unix())},
			},
			loadInfo: &AccountLoadInfo{AccountID: 2},
		},
	}

	got := filterBySoonestResetAt(accounts, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(2), got[0].account.ID, "候选存在活跃 7d 窗口时不能拿 5h 时间戳盖过 7d")
}

func TestFilterBySoonestReset_Expired7dFallsBackTo5h(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	expired7d := now.Add(-1 * time.Hour)
	fiveSoon := now.Add(1 * time.Hour)
	fiveLater := now.Add(3 * time.Hour)

	accounts := []accountWithLoad{
		{
			account: &Account{
				ID:               1,
				Schedulable:      true,
				Status:           StatusActive,
				SessionWindowEnd: &fiveLater,
				Extra:            map[string]any{"passive_usage_7d_reset": expired7d.Unix()},
			},
			loadInfo: &AccountLoadInfo{AccountID: 1},
		},
		{
			account: &Account{
				ID:               2,
				Schedulable:      true,
				Status:           StatusActive,
				SessionWindowEnd: &fiveSoon,
			},
			loadInfo: &AccountLoadInfo{AccountID: 2},
		},
	}

	got := filterBySoonestResetAt(accounts, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(2), got[0].account.ID, "7d 已过期时应回退到 5h 窗口比较")
}

func TestFilterBySoonestReset_SupportsCodex7dWindow(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	soon7d := now.Add(12 * time.Hour)
	later7d := now.Add(72 * time.Hour)

	accounts := []accountWithLoad{
		{
			account: &Account{
				ID:          1,
				Schedulable: true,
				Status:      StatusActive,
				Extra:       map[string]any{"codex_7d_reset_at": later7d.Format(time.RFC3339)},
			},
			loadInfo: &AccountLoadInfo{AccountID: 1},
		},
		{
			account: &Account{
				ID:          2,
				Schedulable: true,
				Status:      StatusActive,
				Extra:       map[string]any{"codex_7d_reset_at": soon7d.Format(time.RFC3339)},
			},
			loadInfo: &AccountLoadInfo{AccountID: 2},
		},
	}

	got := filterBySoonestResetAt(accounts, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(2), got[0].account.ID)
}

func TestFilterBySoonestReset_SupportsUpstreamSub2APIPool7dWindow(t *testing.T) {
	now := time.Date(2026, 12, 10, 6, 30, 0, 0, time.UTC)
	upstream7d := now.Add(16*time.Hour + 30*time.Minute)
	localLater7d := now.Add(6*24*time.Hour + 14*time.Hour)
	localSooner7d := now.Add(10 * time.Hour)

	upstreamAccount := accountWithLoad{
		account: &Account{
			ID:          26,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Schedulable: true,
			Status:      StatusActive,
			Extra: map[string]any{
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": UpstreamBillingProbeStatusOK,
					"usage": map[string]any{
						"pool_accounts": []any{
							map[string]any{
								"account_id":  1,
								"name":        "Claude Pro",
								"status":      "active",
								"schedulable": true,
								"five_hour": map[string]any{
									"utilization": 20.0,
									"resets_at":   now.Add(100 * time.Minute).Format(time.RFC3339),
								},
								"seven_day": map[string]any{
									"utilization": 48.0,
									"resets_at":   upstream7d.Format(time.RFC3339),
								},
							},
						},
					},
				},
			},
		},
		loadInfo: &AccountLoadInfo{AccountID: 26},
	}

	localLaterAccount := accountWithLoad{
		account: &Account{
			ID:               35,
			Platform:         PlatformAnthropic,
			Type:             AccountTypeOAuth,
			Schedulable:      true,
			Status:           StatusActive,
			SessionWindowEnd: testTimePtr(now.Add(2*time.Hour + 40*time.Minute)),
			Extra: map[string]any{
				"passive_usage_7d_reset": float64(localLater7d.Unix()),
			},
		},
		loadInfo: &AccountLoadInfo{AccountID: 35},
	}

	got := filterBySoonestResetAt([]accountWithLoad{localLaterAccount, upstreamAccount}, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(26), got[0].account.ID, "上游 7d 重置更近时应优先选中上游接入账号")

	localSoonerAccount := accountWithLoad{
		account: &Account{
			ID:          28,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeOAuth,
			Schedulable: true,
			Status:      StatusActive,
			Extra: map[string]any{
				"passive_usage_7d_reset": float64(localSooner7d.Unix()),
			},
		},
		loadInfo: &AccountLoadInfo{AccountID: 28},
	}

	got = filterBySoonestResetAt([]accountWithLoad{localLaterAccount, upstreamAccount, localSoonerAccount}, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(28), got[0].account.ID, "本地账号 7d 重置更近时仍应优先选中本地账号")
}

func TestFilterBySoonestReset_UpstreamSub2APIPool5hFallback(t *testing.T) {
	now := time.Date(2026, 12, 10, 6, 30, 0, 0, time.UTC)
	upstream5h := now.Add(90 * time.Minute)
	local5h := now.Add(3 * time.Hour)

	accounts := []accountWithLoad{
		{
			account: &Account{
				ID:               1,
				Platform:         PlatformAnthropic,
				Type:             AccountTypeOAuth,
				Schedulable:      true,
				Status:           StatusActive,
				SessionWindowEnd: &local5h,
			},
			loadInfo: &AccountLoadInfo{AccountID: 1},
		},
		{
			account: &Account{
				ID:          2,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeAPIKey,
				Schedulable: true,
				Status:      StatusActive,
				Extra: map[string]any{
					UpstreamBillingProbeExtraKey: map[string]any{
						"status": UpstreamBillingProbeStatusOK,
						"usage": map[string]any{
							"pool_accounts": []any{
								map[string]any{
									"account_id":  1,
									"status":      "active",
									"schedulable": true,
									"five_hour": map[string]any{
										"utilization": 20.0,
										"resets_at":   upstream5h.Format(time.RFC3339),
									},
									// 7d 已过期，应回退到 5h 参与比较
									"seven_day": map[string]any{
										"utilization": 80.0,
										"resets_at":   now.Add(-5 * time.Minute).Format(time.RFC3339),
									},
								},
							},
						},
					},
				},
			},
			loadInfo: &AccountLoadInfo{AccountID: 2},
		},
	}

	got := filterBySoonestResetAt(accounts, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(2), got[0].account.ID, "无活跃 7d 时应回退比较上游 5h 窗口与本地 SessionWindowEnd")
}

func TestFilterBySoonestReset_UpstreamSub2APIPoolSkipsUnavailableAndExhausted(t *testing.T) {
	now := time.Date(2026, 12, 10, 6, 30, 0, 0, time.UTC)
	verySoon := now.Add(2 * time.Hour)
	mid := now.Add(2 * 24 * time.Hour)
	later := now.Add(5 * 24 * time.Hour)

	makeUpstream := func(id int64, pools []any) accountWithLoad {
		return accountWithLoad{
			account: &Account{
				ID:          id,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeAPIKey,
				Schedulable: true,
				Status:      StatusActive,
				Extra: map[string]any{
					UpstreamBillingProbeExtraKey: map[string]any{
						"status": UpstreamBillingProbeStatusOK,
						"usage": map[string]any{
							"pool_accounts": pools,
						},
					},
				},
			},
			loadInfo: &AccountLoadInfo{AccountID: id},
		}
	}

	localMid := accountWithLoad{
		account: &Account{
			ID:          10,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeOAuth,
			Schedulable: true,
			Status:      StatusActive,
			Extra:       map[string]any{"passive_usage_7d_reset": float64(mid.Unix())},
		},
		loadInfo: &AccountLoadInfo{AccountID: 10},
	}

	// 上游池中较早的账号分别处于 error / unschedulable / unavailable_until / 7d=100% / 5h=100%，
	// 唯一健康的是 later，因此应选 localMid（mid < later）。
	upstreamMulti := makeUpstream(20, []any{
		map[string]any{
			"status": "error", "schedulable": true,
			"seven_day": map[string]any{"utilization": 10.0, "resets_at": verySoon.Format(time.RFC3339)},
		},
		map[string]any{
			"status": "active", "schedulable": false,
			"seven_day": map[string]any{"utilization": 10.0, "resets_at": verySoon.Format(time.RFC3339)},
		},
		map[string]any{
			"status": "active", "schedulable": true,
			"unavailable_until": now.Add(time.Hour).Format(time.RFC3339),
			"seven_day":         map[string]any{"utilization": 98.0, "resets_at": verySoon.Format(time.RFC3339)},
		},
		map[string]any{
			"status": "active", "schedulable": true,
			"seven_day": map[string]any{"utilization": 100.0, "resets_at": verySoon.Format(time.RFC3339)},
		},
		map[string]any{
			"status": "active", "schedulable": true,
			"five_hour": map[string]any{"utilization": 100.0, "resets_at": now.Add(30 * time.Minute).Format(time.RFC3339)},
			"seven_day": map[string]any{"utilization": 40.0, "resets_at": verySoon.Format(time.RFC3339)},
		},
		map[string]any{
			"status": "active", "schedulable": true,
			"seven_day": map[string]any{"utilization": 30.0, "resets_at": later.Format(time.RFC3339)},
		},
	})

	got := filterBySoonestResetAt([]accountWithLoad{upstreamMulti, localMid}, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(10), got[0].account.ID)

	// 5h=100% 但 5h 重置时间已过（窗口已刷新），且 unavailable_until 也已过期，应重新参与 7d 竞争并胜出。
	upstreamRecovered := makeUpstream(21, []any{
		map[string]any{
			"status":            "active",
			"schedulable":       true,
			"unavailable_until": now.Add(-time.Minute).Format(time.RFC3339),
			"five_hour":         map[string]any{"utilization": 100.0, "resets_at": now.Add(-10 * time.Minute).Format(time.RFC3339)},
			"seven_day":         map[string]any{"utilization": 40.0, "resets_at": verySoon.Format(time.RFC3339)},
		},
	})
	got = filterBySoonestResetAt([]accountWithLoad{upstreamRecovered, localMid}, now)
	require.Len(t, got, 1)
	require.Equal(t, int64(21), got[0].account.ID)

	// 非 apikey 账号即使残留 upstream_billing_probe 也不应被读取。
	staleOAuth := &Account{
		ID:          22,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Schedulable: true,
		Status:      StatusActive,
		Extra:       upstreamRecovered.account.Extra,
	}
	_, ok := accountSevenDayResetWindowEnd(staleOAuth, now)
	require.False(t, ok)
}

func TestUpstreamBillingProbeResetWindowEnd_KeyLevelAndTypedSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 10, 6, 30, 0, 0, time.UTC)
	rl7d := now.Add(18 * time.Hour)
	rl5h := now.Add(45 * time.Minute)
	weeklyStart := now.Add(-6 * 24 * time.Hour) // resets in 24h
	weeklyLimit := 100.0

	// 1) Key-level rate_limits (map representation)
	accRateLimit := &Account{
		ID:   1,
		Type: AccountTypeAPIKey,
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: map[string]any{
				"status": UpstreamBillingProbeStatusOK,
				"usage": map[string]any{
					"rate_limits": []any{
						map[string]any{"window": "5h", "limit": 20.0, "used": 5.0, "reset_at": rl5h.Format(time.RFC3339)},
						map[string]any{"window": "7d", "limit": 100.0, "used": 30.0, "reset_at": rl7d.Format(time.RFC3339)},
					},
				},
			},
		},
	}
	end7d, ok := accountSevenDayResetWindowEnd(accRateLimit, now)
	require.True(t, ok)
	require.True(t, end7d.Equal(rl7d))
	end5h, ok := upstreamBillingProbeResetWindowEnd(accRateLimit, "5h", now)
	require.True(t, ok)
	require.True(t, end5h.Equal(rl5h))

	// Exhausted 5h rate_limit suppresses key-level scheduling reset priority until reset.
	accExhaustedRL := &Account{
		ID:   2,
		Type: AccountTypeAPIKey,
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: map[string]any{
				"status": UpstreamBillingProbeStatusOK,
				"usage": map[string]any{
					"rate_limits": []any{
						map[string]any{"window": "5h", "limit": 20.0, "used": 20.0, "reset_at": rl5h.Format(time.RFC3339)},
						map[string]any{"window": "7d", "limit": 100.0, "used": 30.0, "reset_at": rl7d.Format(time.RFC3339)},
					},
				},
			},
		},
	}
	_, ok = accountSevenDayResetWindowEnd(accExhaustedRL, now)
	require.False(t, ok)

	// 2) Typed *UpstreamBillingProbeSnapshot with weekly subscription
	accSub := &Account{
		ID:   3,
		Type: AccountTypeAPIKey,
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status: UpstreamBillingProbeStatusOK,
				Usage: &UpstreamSub2APIUsageData{
					Subscription: &UpstreamSub2APISubscription{
						WeeklyLimitUSD:    &weeklyLimit,
						WeeklyUsageUSD:    40,
						WeeklyWindowStart: &weeklyStart,
					},
				},
			},
		},
	}
	endSub, ok := accountSevenDayResetWindowEnd(accSub, now)
	require.True(t, ok)
	require.True(t, endSub.Equal(weeklyStart.Add(7*24*time.Hour)))
}
