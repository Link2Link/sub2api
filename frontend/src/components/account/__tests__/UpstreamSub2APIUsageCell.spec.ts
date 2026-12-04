import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import UpstreamSub2APIUsageCell from '../UpstreamSub2APIUsageCell.vue'
import type { Account, UpstreamBillingProbeSnapshot } from '@/types'

const { probeUpstreamUsage } = vi.hoisted(() => ({
  probeUpstreamUsage: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      probeUpstreamUsage
    }
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

function makeAccount(id: number, snapshot?: UpstreamBillingProbeSnapshot): Account {
  return {
    id,
    name: 'vps2-relay',
    platform: 'openai',
    type: 'apikey',
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    status: 'active',
    error_message: null,
    last_used_at: null,
    expires_at: null,
    auto_pause_on_expired: true,
    created_at: '2026-07-01T00:00:00Z',
    updated_at: '2026-07-01T00:00:00Z',
    schedulable: true,
    rate_limited_at: null,
    rate_limit_reset_at: null,
    overload_until: null,
    temp_unschedulable_until: null,
    temp_unschedulable_reason: null,
    session_window_start: null,
    session_window_end: null,
    session_window_status: null,
    extra: snapshot ? { upstream_billing_probe: snapshot } : {}
  }
}

describe('UpstreamSub2APIUsageCell', () => {
  beforeEach(() => {
    probeUpstreamUsage.mockReset()
  })

  it('renders upstream Sub2API subscription bars, plan name, remaining and expiry', async () => {
    const account = makeAccount(101, {
      status: 'ok',
      last_attempt_at: '2026-07-13T10:00:00Z',
      next_probe_at: '2026-07-13T10:30:00Z',
      data: {
        object: 'sub2api.key_billing',
        schema_version: 1,
        billing_scope: 'token',
        group_rate_multiplier: 1,
        resolved_rate_multiplier: 1,
        peak_rate_enabled: false,
        effective_rate_multiplier: 1,
        observed_at: '2026-07-13T10:00:00Z'
      },
      usage: {
        mode: 'unrestricted',
        plan_name: 'VPS2 Claude Pro',
        unit: 'USD',
        remaining: 37.5,
        fetched_at: '2026-07-13T10:00:00Z',
        subscription: {
          daily_usage_usd: 12.5,
          weekly_usage_usd: 40,
          monthly_usage_usd: 90,
          daily_limit_usd: 50,
          weekly_limit_usd: 100,
          monthly_limit_usd: 300,
          weekly_window_start: '2026-07-10T00:00:00Z',
          expires_at: '2026-08-15T00:00:00Z'
        }
      }
    })

    const wrapper = mount(UpstreamSub2APIUsageCell, {
      props: { account },
      global: { stubs: { UsageProgressBar: true } }
    })
    await flushPromises()

    expect(probeUpstreamUsage).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="upstream-sub2api-plan-name"]').text()).toBe('VPS2 Claude Pro')
    expect(wrapper.get('[data-testid="upstream-sub2api-balance"]').text()).toContain('$37.50')
    expect(wrapper.get('[data-testid="upstream-sub2api-expires"]').text()).toContain('08-15')
    const bars = wrapper.findAll('usage-progress-bar-stub')
    expect(bars.map((b) => b.attributes('label'))).toEqual(['1d', '7d', '30d'])
    expect(bars.map((b) => b.attributes('utilization'))).toEqual(['25', '40', '30'])
  })

  it('auto-fetches usage once when Sub2API billing is detected without cached usage and supports manual refresh', async () => {
    const updatedSnapshot: UpstreamBillingProbeSnapshot = {
      status: 'ok',
      last_attempt_at: '2026-07-13T10:00:00Z',
      next_probe_at: '2026-07-13T10:30:00Z',
      data: {
        object: 'sub2api.key_billing',
        schema_version: 1,
        billing_scope: 'token',
        group_rate_multiplier: 1,
        resolved_rate_multiplier: 1,
        peak_rate_enabled: false,
        effective_rate_multiplier: 1,
        observed_at: '2026-07-13T10:00:00Z'
      },
      usage: {
        mode: 'unrestricted',
        plan_name: '钱包余额',
        balance: 88.25,
        remaining: 88.25,
        fetched_at: '2026-07-13T10:01:00Z'
      }
    }
    probeUpstreamUsage.mockResolvedValue({ account_id: 102, snapshot: updatedSnapshot })

    const account = makeAccount(102, {
      status: 'ok',
      last_attempt_at: '2026-07-13T10:00:00Z',
      next_probe_at: '2026-07-13T10:30:00Z',
      data: updatedSnapshot.data
    })

    const wrapper = mount(UpstreamSub2APIUsageCell, {
      props: { account },
      global: { stubs: { UsageProgressBar: true } }
    })
    await flushPromises()

    expect(probeUpstreamUsage).toHaveBeenCalledTimes(1)
    expect(probeUpstreamUsage).toHaveBeenCalledWith(102)
    expect(wrapper.emitted('updated')?.[0]).toEqual([updatedSnapshot])
    expect(wrapper.get('[data-testid="upstream-sub2api-balance"]').text()).toContain('$88.25')

    await wrapper.get('[data-testid="upstream-sub2api-usage-refresh"]').trigger('click')
    await flushPromises()
    expect(probeUpstreamUsage).toHaveBeenCalledTimes(2)
  })

  it('renders upstream pool account 5h/7d subscription windows and hides wallet balance noise', async () => {
    const account = makeAccount(103, {
      status: 'ok',
      last_attempt_at: '2026-07-13T10:00:00Z',
      next_probe_at: '2026-07-13T10:30:00Z',
      data: {
        object: 'sub2api.key_billing',
        schema_version: 1,
        billing_scope: 'token',
        group_id: 12,
        group_rate_multiplier: 1,
        resolved_rate_multiplier: 1,
        peak_rate_enabled: false,
        effective_rate_multiplier: 1,
        observed_at: '2026-07-13T10:00:00Z'
      },
      usage: {
        mode: 'unrestricted',
        plan_name: '钱包余额',
        balance: 999999999,
        remaining: 999999999,
        fetched_at: '2026-07-13T10:00:00Z',
        pool_group_id: 12,
        pool_accounts: [
          {
            account_id: 501,
            name: 'wangxc120@gmail.com',
            platform: 'anthropic',
            type: 'oauth',
            status: 'active',
            schedulable: true,
            five_hour: { utilization: 32.5, resets_at: '2026-07-13T15:00:00Z' },
            seven_day: { utilization: 64, resets_at: '2026-07-18T00:00:00Z' },
            seven_day_sonnet: { utilization: 18, resets_at: '2026-07-18T00:00:00Z' }
          }
        ]
      }
    })
    account.name = 'wangxc120@gmail.com'

    const wrapper = mount(UpstreamSub2APIUsageCell, {
      props: { account },
      global: { stubs: { UsageProgressBar: true } }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="upstream-sub2api-pool-accounts"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="upstream-sub2api-balance"]').exists()).toBe(false)
    const bars = wrapper.findAll('usage-progress-bar-stub')
    expect(bars.map((b) => b.attributes('label'))).toEqual(['5h', '7d', '7d S'])
    expect(bars.map((b) => b.attributes('utilization'))).toEqual(['32.5', '64', '18'])
  })
})
