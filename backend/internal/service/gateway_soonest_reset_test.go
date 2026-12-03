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
