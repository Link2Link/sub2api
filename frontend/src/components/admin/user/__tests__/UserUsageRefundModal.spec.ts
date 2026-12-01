import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import type { UsageRefundPreview } from '@/api/admin/users'
import type { AdminUser } from '@/types'
import UserUsageRefundModal from '../UserUsageRefundModal.vue'

const { previewUsageRefund, applyUsageRefund, showSuccess, showError } = vi.hoisted(() => ({
  previewUsageRefund: vi.fn(),
  applyUsageRefund: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    users: {
      previewUsageRefund,
      applyUsageRefund
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess,
    showError
  })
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

const user = { id: 7, email: 'refund@example.com', balance: 10 } as AdminUser

const makePreview = (overrides: Partial<UsageRefundPreview> = {}): UsageRefundPreview => ({
  user_id: 7,
  period_days: 1,
  period_options: [1, 3, 7],
  timezone: 'Asia/Shanghai',
  range_start: '2026-12-01T00:00:00+08:00',
  range_end: '2026-12-01T16:19:30.123456+08:00',
  items: [
    { group_id: 3, group_name: 'Claude', model: 'claude-sonnet', refundable_count: 4, refundable_amount: 2, refunded_count: 1, refunded_amount: 0.5 },
    { group_id: 3, group_name: 'Claude', model: 'claude-opus', refundable_count: 1, refundable_amount: 1.5, refunded_count: 0, refunded_amount: 0 },
    { group_id: 5, group_name: 'OpenAI', model: 'gpt-5', refundable_count: 2, refundable_amount: 0.25, refunded_count: 0, refunded_amount: 0 }
  ],
  truncated: false,
  recent_refunds: [],
  ...overrides
})

const mountModal = () => mount(UserUsageRefundModal, {
  props: { show: true, user },
  global: {
    stubs: {
      BaseDialog: {
        props: ['show', 'title'],
        emits: ['close'],
        template: '<div v-if="show"><slot /><slot name="footer" /></div>'
      },
      Icon: true
    }
  }
})

describe('UserUsageRefundModal', () => {
  beforeEach(() => {
    previewUsageRefund.mockReset()
    applyUsageRefund.mockReset()
    showSuccess.mockReset()
    showError.mockReset()
    previewUsageRefund.mockResolvedValue(makePreview())
    applyUsageRefund.mockResolvedValue({ id: 11, refund_amount: 1.75, request_count: 5 })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('previews today on open and summarizes refundable and already refunded usage', async () => {
    const wrapper = mountModal()
    await flushPromises()

    expect(previewUsageRefund).toHaveBeenCalledWith(7, 1)
    const summary = wrapper.get('[data-test="usage-refund-summary"]').text()
    // 2 + 0.5 + 1.5 + 0.25 = 4.25 in the window, 0.5 of it already refunded
    expect(summary).toContain('$4.25')
    expect(wrapper.get('[data-test="usage-refund-already"]').text()).toContain('-$0.50')
    expect(wrapper.get('[data-test="usage-refund-selected"]').text()).toContain('$3.75')
    expect(wrapper.get('[data-test="usage-refund-amount"]').text()).toBe('+$3.75')
    expect(wrapper.get('[data-test="usage-refund-range"]').text()).toContain('Asia/Shanghai')
  })

  it('applies group/model filters and ratio, and submits the previewed range_end', async () => {
    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-test="usage-refund-group-3"]').trigger('click')
    // models narrow to the selected group
    expect(wrapper.find('[data-test="usage-refund-model-gpt-5"]').exists()).toBe(false)
    await wrapper.get('[data-test="usage-refund-model-claude-sonnet"]').trigger('click')
    await wrapper.get('[data-test="usage-refund-ratio"]').setValue(50)

    expect(wrapper.get('[data-test="usage-refund-selected"]').text()).toContain('$2.00')
    expect(wrapper.get('[data-test="usage-refund-amount"]').text()).toBe('+$1.00')

    await wrapper.get('[data-test="usage-refund-submit"]').trigger('click')
    await flushPromises()

    expect(applyUsageRefund).toHaveBeenCalledTimes(1)
    const [userId, request, idempotencyKey] = applyUsageRefund.mock.calls[0]
    expect(userId).toBe(7)
    expect(request).toMatchObject({
      period_days: 1,
      range_end: '2026-12-01T16:19:30.123456+08:00',
      group_ids: [3],
      models: ['claude-sonnet'],
      ratio_percent: 50
    })
    // empty notes fall back to the generated description
    expect(request.notes).toContain('admin.users.usageRefund.defaultNotes')
    expect(idempotencyKey).toMatch(/^usage-refund-7-/)
    expect(showSuccess).toHaveBeenCalledWith(expect.stringContaining('admin.users.usageRefund.success'))
    expect(wrapper.emitted('success')).toHaveLength(1)
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('reloads the preview for another period and resets filters', async () => {
    const wrapper = mountModal()
    await flushPromises()
    await wrapper.get('[data-test="usage-refund-group-5"]').trigger('click')

    previewUsageRefund.mockResolvedValueOnce(makePreview({ period_days: 7 }))
    await wrapper.get('[data-test="usage-refund-period-7"]').trigger('click')
    await flushPromises()

    expect(previewUsageRefund).toHaveBeenLastCalledWith(7, 7)
    expect(wrapper.get('[data-test="usage-refund-amount"]').text()).toBe('+$3.75')
  })

  it('re-previews when the server reports an expired preview', async () => {
    applyUsageRefund.mockRejectedValueOnce({ status: 409, reason: 'USAGE_REFUND_PREVIEW_EXPIRED', message: 'expired' })
    const wrapper = mountModal()
    await flushPromises()

    await wrapper.get('[data-test="usage-refund-submit"]').trigger('click')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.users.usageRefund.previewExpired')
    expect(previewUsageRefund).toHaveBeenCalledTimes(2)
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('disables submit when nothing is refundable or the ratio is invalid', async () => {
    previewUsageRefund.mockResolvedValue(makePreview({ items: [] }))
    const wrapper = mountModal()
    await flushPromises()

    expect(wrapper.find('[data-test="usage-refund-empty"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="usage-refund-submit"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()

    previewUsageRefund.mockResolvedValue(makePreview())
    const second = mountModal()
    await flushPromises()
    await second.get('[data-test="usage-refund-ratio"]').setValue(0)
    expect(second.get('[data-test="usage-refund-submit"]').attributes('disabled')).toBeDefined()
    await second.get('[data-test="usage-refund-ratio"]').setValue(101)
    expect(second.get('[data-test="usage-refund-submit"]').attributes('disabled')).toBeDefined()
  })
})
