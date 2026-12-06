import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import type { MonitorQuotaSnapshot } from '@/api/admin/channelMonitor'
import MonitorQuotaView from '../MonitorQuotaView.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    // te() 恒真：已知 token 直接返回 i18n key，便于断言 window/label 映射。
    useI18n: () => ({ t: (key: string) => key, te: () => true }),
  }
})

function makeSnapshot(overrides: Partial<MonitorQuotaSnapshot> = {}): MonitorQuotaSnapshot {
  return {
    source: 'usage',
    success: true,
    fetched_at: '2026-08-18T00:00:00Z',
    ...overrides,
  }
}

describe('MonitorQuotaView', () => {
  it('renders nothing without a snapshot', () => {
    const wrapper = mount(MonitorQuotaView, { props: { snapshot: null } })
    expect(wrapper.find('[data-testid="monitor-quota-view"]').exists()).toBe(false)
    expect(wrapper.text()).toBe('')
  })

  it('maps tier window/label tokens through i18n and colors utilization', () => {
    const wrapper = mount(MonitorQuotaView, {
      props: {
        snapshot: makeSnapshot({
          tiers: [
            { window: '5h', used_percent: 42.4 },
            { window: '7d', label: 'pro', used_percent: 80 },
            { window: 'weekly', label: 'unknown-token', used_percent: 95 },
          ],
        }),
      },
    })

    const rows = wrapper.findAll('[data-testid="monitor-quota-tier"]')
    // tier 行只在 success 且有数据时渲染
    expect(rows).toHaveLength(3)
    const text = wrapper.text()
    // 已知 window token 走 i18n
    expect(text).toContain('monitorCommon.quota.windows.5h')
    expect(text).toContain('monitorCommon.quota.windows.7d')
    // 已知 label token 拼成 label/window
    expect(text).toContain('monitorCommon.quota.labels.pro/monitorCommon.quota.windows.7d')
    // 未知 label 原样透出（前向兼容）
    expect(text).toContain('unknown-token/monitorCommon.quota.windows.weekly')
    // 百分比取整
    expect(text).toContain('42%')
    expect(text).toContain('80%')
    expect(text).toContain('95%')

    const html = wrapper.html()
    // 阈值配色（三处共用的 UsageProgressBar 统一）：≥90 红 / ≥75 黄 / 其余绿
    // 42.4 → 绿、80 → 黄、95 → 红
    expect(html).toContain('bg-green-500')
    expect(html).toContain('bg-amber-500')
    expect(html).toContain('bg-red-500')
  })

  it('marks the steady pace only on fixed 5h, weekly and monthly windows', () => {
    const resetIn = (hours: number) => new Date(Date.now() + hours * 3_600_000).toISOString()
    const wrapper = mount(MonitorQuotaView, {
      props: {
        snapshot: makeSnapshot({
          tiers: [
            { window: '5h', used_percent: 10, reset_at: resetIn(1) },
            { window: 'weekly', used_percent: 10, reset_at: resetIn(24) },
            { window: '30d', used_percent: 10, reset_at: resetIn(24) },
            { window: 'daily', label: 'pro', used_percent: 10, reset_at: resetIn(1) },
            { window: 'total', used_percent: 10 },
          ],
        }),
      },
    })
    expect(wrapper.findAll('[data-testid="monitor-quota-tier"]')).toHaveLength(5)
    expect(wrapper.findAll('[data-testid="usage-pace-marker"]')).toHaveLength(3)
  })

  it('prefers the real Antigravity windows, including the separate Argon pool', () => {
    const reset = '2026-11-30T19:00:00Z'
    const wrapper = mount(MonitorQuotaView, {
      props: {
        provider: 'antigravity',
        snapshot: makeSnapshot({
          tiers: [{ window: '5h', used_percent: 51 }, { window: 'total', label: 'gemini-4-neon-high', used_percent: 51 }],
          antigravity_quota_groups: [
            { key: 'gemini', name: 'Gemini Models', windows: [
              { window: '5h', utilization: 51, resets_at: reset },
              { window: 'weekly', utilization: 85, resets_at: reset },
            ] },
            { key: '3p', name: 'Claude and GPT', windows: [
              { window: '5h', utilization: 0, resets_at: null },
              { window: 'weekly', utilization: 24, resets_at: reset },
            ] },
            { key: 'gemini-argon-wtu', name: 'Gemini Argon', windows: [
              { window: 'weekly', utilization: 85, resets_at: reset },
            ] },
          ],
        }),
      },
    })
    const bars = wrapper.findAllComponents({ name: 'UsageProgressBar' })
    expect(bars.map(bar => [bar.props('label'), bar.props('utilization'), bar.props('resetsAt')])).toEqual([
      ['admin.accounts.usageWindow.antigravityGemini5h', 51, reset],
      ['admin.accounts.usageWindow.antigravityGeminiWeekly', 85, reset],
      ['admin.accounts.usageWindow.antigravityOther5h', 0, null],
      ['admin.accounts.usageWindow.antigravityOtherWeekly', 24, reset],
      ['admin.accounts.usageWindow.antigravityArgonWeekly', 85, reset],
    ])
  })

  it('compacts legacy Antigravity model observations only when family, usage and reset match', async () => {
    const reset = '2026-11-30T19:00:00Z'
    const snapshot = makeSnapshot({ tiers: [
      { window: '5h', used_percent: 51 },
      { window: 'total', label: 'gemini-4-neon-high', used_percent: 51, reset_at: reset },
      { window: 'total', label: 'gemini-4-neon-low', used_percent: 51, reset_at: reset },
      { window: 'total', label: 'gemini-4-neon-medium', used_percent: 51, reset_at: '2026-11-30T19:05:00Z' },
      { window: 'total', label: 'gemini-4-hydrogen', used_percent: 68, reset_at: reset },
      { window: 'total', label: 'gemini-4-argon', used_percent: 51, reset_at: reset },
      { window: 'total', label: 'claude-sonnet', used_percent: 51, reset_at: reset },
    ] })
    const wrapper = mount(MonitorQuotaView, { props: { provider: 'antigravity', snapshot } })
    const rows = wrapper.findAll('[data-testid="monitor-quota-tier"]')
    expect(rows).toHaveLength(5)
    expect(rows[0].text()).toContain('Gemini')
    expect(rows[0].attributes('title')).toContain('gemini-4-neon-low')
    await wrapper.setProps({ provider: 'gemini' })
    expect(wrapper.findAll('[data-testid="monitor-quota-tier"]')).toHaveLength(7)
  })

  it('clamps the tier bar width into 0-100', () => {
    const wrapper = mount(MonitorQuotaView, {
      props: {
        snapshot: makeSnapshot({ tiers: [{ window: '5h', used_percent: 240 }] }),
      },
    })
    expect(wrapper.html()).toContain('width: 100%')
  })

  it('shows the plan level badge and multi-currency balances', () => {
    const wrapper = mount(MonitorQuotaView, {
      props: {
        snapshot: makeSnapshot({
          plan_level: 'Max20',
          balances: [
            { currency: 'CNY', balance: 12.5 },
            { currency: 'USD', balance: 0 },
          ],
        }),
      },
    })

    expect(wrapper.text()).toContain('Max20')
    expect(wrapper.text()).toContain('12.50 CNY')
    expect(wrapper.text()).toContain('0.00 USD')
    // 余额为 0 用红色警示
    expect(wrapper.html()).toContain('text-red-600')
  })

  it('falls back to the single balance + currency pair', () => {
    const wrapper = mount(MonitorQuotaView, {
      props: { snapshot: makeSnapshot({ balance: 3.2, currency: 'CNY' }) },
    })
    expect(wrapper.text()).toContain('3.20 CNY')
  })

  it('renders a truncated error state when the fetch failed', () => {
    const longError = 'x'.repeat(60)
    const wrapper = mount(MonitorQuotaView, {
      props: {
        snapshot: makeSnapshot({ success: false, error: longError }),
      },
    })

    const error = wrapper.get('[data-testid="monitor-quota-error"]')
    expect(error.text()).toBe(`${'x'.repeat(48)}…`)
    expect(error.attributes('title')).toBe(longError)
  })

  it('keeps failed snapshots from rendering tier rows', () => {
    const wrapper = mount(MonitorQuotaView, {
      props: {
        snapshot: makeSnapshot({
          success: false,
          tiers: [{ window: '5h', used_percent: 10 }],
        }),
      },
    })
    expect(wrapper.text()).not.toContain('10%')
  })
})
