import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import UsageProgressBar from '../UsageProgressBar.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string>) =>
        params ? `${key}|${params.pace}|${params.used}|${params.state}` : key
    })
  }
})

const NOW = '2026-12-06T12:00:00Z'
const HOUR = 3_600_000

const resetIn = (ms: number) => new Date(Date.parse(NOW) + ms).toISOString()
const marker = (wrapper: ReturnType<typeof mount>) => wrapper.find('[data-testid="usage-pace-marker"]')

describe('UsageProgressBar layout', () => {
  it('stretches the track between a readable minimum and a cap', () => {
    const wrapper = mount(UsageProgressBar, { props: { label: '5h', utilization: 10, color: 'indigo' } })
    const track = wrapper.get('.h-1\\.5')
    expect(track.classes()).toEqual(expect.arrayContaining(['flex-1', 'min-w-20', 'max-w-[200px]']))
    expect(track.classes()).not.toContain('w-8')
    wrapper.unmount()
  })

  it('reserves room for two-decimal percentages', () => {
    const precise = mount(UsageProgressBar, { props: { label: '7d', utilization: 14.2, color: 'emerald', precisePercent: true } })
    expect(precise.get('.h-1\\.5 + span').classes()).toContain('w-[38px]')
    expect(precise.text()).toContain('14.20%')
    precise.unmount()
  })

  it('keeps the reset slot when there is no countdown so bar ends align', () => {
    const wrapper = mount(UsageProgressBar, { props: { label: 'total', utilization: 4, color: 'purple' } })
    const slot = wrapper.get('.h-1\\.5 + span + span')
    expect(slot.classes()).toContain('min-w-[40px]')
    expect(slot.text()).toBe('')
    wrapper.unmount()
  })
})

describe('UsageProgressBar steady-pace marker', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(NOW))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('places the marker at the even-consumption point of the window', () => {
    // 2h left of a 5h window: 60% of the window has elapsed.
    const wrapper = mount(UsageProgressBar, {
      props: { label: '5h', utilization: 12, resetsAt: resetIn(2 * HOUR), paceWindow: '5h', color: 'indigo' }
    })
    expect(marker(wrapper).attributes('style')).toContain('left: 60%')
    // The fill stays the track's first child, ahead of the marker.
    expect(wrapper.get('.h-1\\.5 > div').attributes('style')).toContain('width: 12%')
    wrapper.unmount()
  })

  it.each([
    [12, 'usage.paceBehind'],
    [60.5, 'usage.paceOnTrack'],
    [85, 'usage.paceAhead'],
  ])('labels usage of %s%% against a 60%% pace as %s', (utilization, state) => {
    const wrapper = mount(UsageProgressBar, {
      props: { label: '5h', utilization, resetsAt: resetIn(2 * HOUR), paceWindow: '5h', color: 'indigo' }
    })
    expect(wrapper.get('.h-1\\.5').attributes('title')).toBe(`usage.paceTitle|60%|${Math.round(utilization)}%|${state}`)
    wrapper.unmount()
  })

  it('advances with the clock', async () => {
    const wrapper = mount(UsageProgressBar, {
      props: { label: '7d', utilization: 10, resetsAt: resetIn(7 * 24 * HOUR), paceWindow: '7d', color: 'emerald' }
    })
    expect(marker(wrapper).attributes('style')).toContain('left: 0%')
    vi.setSystemTime(new Date(Date.parse(NOW) + 3.5 * 24 * HOUR))
    document.dispatchEvent(new Event('visibilitychange'))
    await wrapper.vm.$nextTick()
    expect(marker(wrapper).attributes('style')).toContain('left: 50%')
    wrapper.unmount()
  })

  it.each([
    ['no window length', { resetsAt: resetIn(HOUR) }],
    ['no reset time', { paceWindow: '5h' }],
    ['an expired reset', { resetsAt: resetIn(-HOUR), paceWindow: '5h' }],
    ['unknown utilization', { resetsAt: resetIn(HOUR), paceWindow: '5h', utilizationUnknown: true }],
    ['remaining-capacity bars', { resetsAt: resetIn(HOUR), paceWindow: '5h', remainingCapacity: true }],
  ])('omits the marker with %s', (_, extra) => {
    const wrapper = mount(UsageProgressBar, {
      props: { label: '5h', utilization: 20, color: 'indigo', ...extra }
    })
    expect(marker(wrapper).exists()).toBe(false)
    expect(wrapper.get('.h-1\\.5').attributes('title')).toBeUndefined()
    wrapper.unmount()
  })
})
