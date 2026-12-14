import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import ModelFrontierChart from '../ModelFrontierChart.vue'
import ModelFrontierPanel from '../ModelFrontierPanel.vue'
import type { ModelFrontierPoint, ModelFrontierResponse } from '@/api/usage'

const { userGetModelFrontier, adminGetModelFrontier } = vi.hoisted(() => ({
  userGetModelFrontier: vi.fn(),
  adminGetModelFrontier: vi.fn()
}))

vi.mock('@/api/usage', () => ({ getModelFrontier: userGetModelFrontier }))
vi.mock('@/api/admin/usage', () => ({ adminUsageAPI: { getModelFrontier: adminGetModelFrontier } }))
vi.mock('@/components/admin/usage/ModelFrontierConfigDialog.vue', () => ({
  __esModule: true,
  default: { props: ['show'], template: '<div data-testid="config-dialog" :data-show="show"></div>' }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

vi.mock('vue-chartjs', () => ({
  Scatter: {
    props: ['data', 'options'],
    template: '<div class="scatter-data">{{ JSON.stringify(data) }}</div>'
  }
}))

const point = (overrides: Partial<ModelFrontierPoint>): ModelFrontierPoint => ({
  key: overrides.key ?? overrides.model ?? 'k',
  model: 'model',
  reasoning_effort: '',
  cost_per_million_tokens: null,
  tps_sample_count: 0,
  avg_output_tps: null,
  intelligence_index: 50,
  score_source: 'artificial_analysis',
  match_type: 'exact',
  ...overrides
})

const quote = (cost: number, group = 1) => ({ group_id: group, group_name: `Group ${group}`, rate_multiplier: 0.1, cost_per_million_tokens: cost })

const points: ModelFrontierPoint[] = [
  point({ key: 'cheap', model: 'cheap-model', group_costs: [quote(0.3), quote(1.2, 2)], cost_per_million_tokens: 9, avg_output_tps: 200, tps_sample_count: 50, intelligence_index: 40 }),
  point({ key: 'smart', model: 'smart-model', score_reasoning_effort: 'persistent', group_costs: [quote(6)], cost_per_million_tokens: 3, avg_output_tps: 40, tps_sample_count: 50, intelligence_index: 70 }),
  point({ key: 'bad', model: 'bad-model', group_costs: [quote(8)], cost_per_million_tokens: 0.01, avg_output_tps: 30, tps_sample_count: 50, intelligence_index: 45 }),
  point({ key: 'speed-only', model: 'speed-only', cost_per_million_tokens: 0.001, avg_output_tps: 120, tps_sample_count: 9, intelligence_index: 60 })
]

const response = (overrides: Partial<ModelFrontierResponse> = {}): ModelFrontierResponse => ({
  window: '7d',
  start_time: '2026-11-29T00:00:00Z',
  end_time: '2026-12-06T00:00:00Z',
  generated_at: '2026-12-06T00:00:00Z',
  recent_sample_limit: 50,
  cost_mix_percent: { input: 30, output: 10, cache_read: 55, cache_write: 5 },
  min_requests: 50,
  min_tps_samples: 5,
  decay_half_life_hours: 72,
  min_decayed_requests: 25,
  max_idle_days: 7,
  source: { provider: 'artificial_analysis', configured: true, model_count: 300, attribution_url: 'https://artificialanalysis.ai/', intelligence_index_version: '5' },
  points,
  ...overrides
})

describe('ModelFrontierChart', () => {
  it('plots only points with a cost on the cost chart and lists the cost frontier', () => {
    const wrapper = mount(ModelFrontierChart, { props: { axis: 'cost', title: 'Cost', points } })
    const data = JSON.parse(wrapper.get('.scatter-data').text())
    expect(data.datasets[1].data).toHaveLength(3)
    // 前沿：cheap(0.3,40) → smart(6,70)；bad 被 smart 支配。
    expect(data.datasets[0].data).toEqual([
      { x: 0.3, y: 40 },
      { x: 6, y: 70 }
    ])
    expect(wrapper.get('[data-testid="model-frontier-list"]').text()).toContain('cheap-model → smart-model (persistent)')
  })

  it('replots the cost frontier for the selected user group', async () => {
    const wrapper = mount(ModelFrontierChart, { props: { axis: 'cost', title: 'Cost', points } })
    await wrapper.get('select').setValue('2')
    const data = JSON.parse(wrapper.get('.scatter-data').text())
    expect(data.datasets[0].data).toEqual([{ x: 1.2, y: 40 }])
    expect(data.datasets[1].data).toEqual(data.datasets[0].data)
  })

  it('uses higher-is-better speed frontier', () => {
    const wrapper = mount(ModelFrontierChart, { props: { axis: 'speed', title: 'Speed', points } })
    const data = JSON.parse(wrapper.get('.scatter-data').text())
    expect(data.datasets[1].data).toHaveLength(4)
    expect(data.datasets[0].data).toEqual([
      { x: 40, y: 70 },
      { x: 120, y: 60 },
      { x: 200, y: 40 }
    ])
  })

  it('shows the empty text when nothing is plottable', () => {
    const wrapper = mount(ModelFrontierChart, {
      props: { axis: 'cost', title: 'Cost', points: [point({ avg_output_tps: 10 })], emptyText: 'nothing here' }
    })
    expect(wrapper.find('.scatter-data').exists()).toBe(false)
    expect(wrapper.text()).toContain('nothing here')
  })
})

describe('ModelFrontierPanel', () => {
  beforeEach(() => {
    localStorage.clear()
    userGetModelFrontier.mockReset().mockResolvedValue(response())
    adminGetModelFrontier.mockReset().mockResolvedValue(
      response({ unmatched: [{ model: 'mystery', reasoning_effort: 'high', requests: 12 }] })
    )
  })

  it('loads the site-wide user view and switches windows', async () => {
    const wrapper = mount(ModelFrontierPanel, { global: { stubs: { Icon: true } } })
    await flushPromises()
    expect(userGetModelFrontier).toHaveBeenCalledWith('7d', expect.anything())
    expect(adminGetModelFrontier).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="model-frontier-config"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid^="model-frontier-chart-"]')).toHaveLength(2)
    expect(wrapper.text()).toContain('"minRequests":50')
    expect(wrapper.text()).toContain('"halfLifeDays":3')
    expect(wrapper.text()).toContain('"minDecayed":25')
    expect(wrapper.text()).toContain('"maxIdleDays":7')

    await wrapper.get('[data-testid="model-frontier-window-30d"]').trigger('click')
    await flushPromises()
    expect(userGetModelFrontier).toHaveBeenLastCalledWith('30d', expect.anything())
    expect(localStorage.getItem('usage-model-frontier-window')).toBe('30d')
  })

  it('tells users when no score source is configured', async () => {
    userGetModelFrontier.mockResolvedValue(
      response({ points: [], source: { provider: 'artificial_analysis', configured: false, model_count: 0, attribution_url: '' } })
    )
    const wrapper = mount(ModelFrontierPanel, { global: { stubs: { Icon: true } } })
    await flushPromises()
    expect(wrapper.get('[data-testid="model-frontier-notice"]').text()).toBe('usage.modelFrontier.notConfiguredUser')
  })

  it('admin view uses the admin endpoint, shows diagnostics and the config entry', async () => {
    adminGetModelFrontier.mockResolvedValue(
      response({
        unmatched: [{ model: 'mystery', reasoning_effort: 'high', requests: 12 }],
        source: { provider: 'artificial_analysis', configured: true, model_count: 300, attribution_url: '', last_error: 'HTTP 429' }
      })
    )
    const wrapper = mount(ModelFrontierPanel, { props: { admin: true }, global: { stubs: { Icon: true } } })
    await flushPromises()
    expect(adminGetModelFrontier).toHaveBeenCalledWith('7d', expect.anything())
    expect(userGetModelFrontier).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="model-frontier-unmatched"]').text()).toContain('mystery@high')
    expect(wrapper.get('[data-testid="model-frontier-notice"]').text()).toContain('HTTP 429')

    await wrapper.get('[data-testid="model-frontier-config"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="config-dialog"]').attributes('data-show')).toBe('true')
  })

  it('surfaces load errors', async () => {
    userGetModelFrontier.mockRejectedValue({ message: 'boom' })
    const wrapper = mount(ModelFrontierPanel, { global: { stubs: { Icon: true } } })
    await flushPromises()
    expect(wrapper.get('[data-testid="model-frontier-notice"]').text()).toBe('boom')
  })
})
