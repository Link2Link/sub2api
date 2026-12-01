<template>
  <BaseDialog
    :show="show"
    :title="t('admin.users.usageRefund.title')"
    width="wide"
    @close="$emit('close')"
  >
    <div v-if="user" class="space-y-5" data-test="usage-refund-modal">
      <!-- User header -->
      <div class="flex items-center gap-3 rounded-xl bg-gray-50 p-4 dark:bg-dark-700">
        <div class="flex h-10 w-10 items-center justify-center rounded-full bg-primary-100">
          <span class="text-lg font-medium text-primary-700">{{ user.email.charAt(0).toUpperCase() }}</span>
        </div>
        <div class="min-w-0 flex-1">
          <p class="truncate font-medium text-gray-900 dark:text-gray-100">{{ user.email }}</p>
          <p class="text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.users.currentBalance') }}: ${{ formatAmount(user.balance) }}
          </p>
        </div>
      </div>

      <p class="text-xs text-gray-500 dark:text-dark-400">{{ t('admin.users.usageRefund.description') }}</p>

      <!-- Period -->
      <div>
        <label class="input-label">{{ t('admin.users.usageRefund.period') }}</label>
        <div class="flex flex-wrap gap-2">
          <button
            v-for="days in periodOptions"
            :key="days"
            type="button"
            :data-test="`usage-refund-period-${days}`"
            :class="chipClass(periodDays === days)"
            :disabled="loading || submitting"
            @click="selectPeriod(days)"
          >
            {{ t(`admin.users.usageRefund.periods.d${days}`) }}
          </button>
        </div>
        <p v-if="preview" class="mt-1.5 text-xs text-gray-500 dark:text-dark-400" data-test="usage-refund-range">
          {{ t('admin.users.usageRefund.range', { start: formatRangeTime(preview.range_start), end: formatRangeTime(preview.range_end), timezone: preview.timezone }) }}
        </p>
      </div>

      <!-- Loading / error -->
      <div v-if="loading" class="flex justify-center py-6">
        <svg class="h-6 w-6 animate-spin text-primary-500" fill="none" viewBox="0 0 24 24">
          <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
          <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4z" />
        </svg>
      </div>
      <div v-else-if="loadError" class="rounded-xl border border-red-200 bg-red-50 p-4 text-sm text-red-700 dark:border-red-900 dark:bg-red-950 dark:text-red-300">
        {{ loadError }}
        <button type="button" class="ml-2 underline" @click="loadPreview">{{ t('common.refresh') }}</button>
      </div>

      <template v-else-if="preview">
        <div v-if="windowCount === 0" class="rounded-xl border border-gray-200 p-6 text-center text-sm text-gray-500 dark:border-dark-600 dark:text-dark-400" data-test="usage-refund-empty">
          {{ t('admin.users.usageRefund.empty') }}
        </div>

        <template v-else>
          <!-- Group filter -->
          <div v-if="groupOptions.length > 1">
            <label class="input-label">{{ t('admin.users.usageRefund.groups') }}</label>
            <div class="flex flex-wrap gap-2">
              <button type="button" :class="chipClass(selectedGroups.length === 0)" @click="selectedGroups = []">
                {{ t('admin.users.usageRefund.all') }}
              </button>
              <button
                v-for="option in groupOptions"
                :key="option.id"
                type="button"
                :data-test="`usage-refund-group-${option.id}`"
                :class="chipClass(selectedGroups.includes(option.id))"
                @click="toggleGroup(option.id)"
              >
                {{ option.label }}
                <span class="ml-1 opacity-70">${{ formatAmount(option.amount) }}</span>
              </button>
            </div>
          </div>

          <!-- Model filter -->
          <div v-if="modelOptions.length > 1">
            <label class="input-label">{{ t('admin.users.usageRefund.models') }}</label>
            <div class="flex max-h-32 flex-wrap gap-2 overflow-y-auto">
              <button type="button" :class="chipClass(selectedModels.length === 0)" @click="selectedModels = []">
                {{ t('admin.users.usageRefund.all') }}
              </button>
              <button
                v-for="option in modelOptions"
                :key="option.model"
                type="button"
                :data-test="`usage-refund-model-${option.model}`"
                :class="chipClass(selectedModels.includes(option.model))"
                @click="toggleModel(option.model)"
              >
                {{ option.model }}
                <span class="ml-1 opacity-70">${{ formatAmount(option.amount) }}</span>
              </button>
            </div>
          </div>

          <!-- Ratio -->
          <div>
            <label class="input-label">{{ t('admin.users.usageRefund.ratio') }}</label>
            <div class="flex items-center gap-2">
              <div class="relative w-32">
                <input
                  v-model.number="ratio"
                  data-test="usage-refund-ratio"
                  type="number"
                  min="1"
                  max="100"
                  step="1"
                  class="input pr-8"
                />
                <span class="absolute right-3 top-1/2 -translate-y-1/2 text-gray-500">%</span>
              </div>
              <button v-for="preset in [100, 50]" :key="preset" type="button" :class="chipClass(ratio === preset)" @click="ratio = preset">
                {{ preset }}%
              </button>
            </div>
            <p v-if="!ratioValid" class="mt-1 text-xs text-red-600 dark:text-red-400">{{ t('admin.users.usageRefund.ratioInvalid') }}</p>
          </div>

          <!-- Summary -->
          <div class="space-y-1.5 rounded-xl border border-blue-200 bg-blue-50 p-4 text-sm dark:border-blue-800 dark:bg-blue-950" data-test="usage-refund-summary">
            <div class="flex justify-between">
              <span class="text-gray-600 dark:text-gray-300">{{ t('admin.users.usageRefund.windowConsumed') }}</span>
              <span class="text-gray-900 dark:text-gray-100">${{ formatAmount(windowAmount) }} · {{ t('admin.users.usageRefund.requests', { count: windowCount }) }}</span>
            </div>
            <div v-if="refundedCount > 0" class="flex justify-between" data-test="usage-refund-already">
              <span class="text-gray-600 dark:text-gray-300">{{ t('admin.users.usageRefund.alreadyRefunded') }}</span>
              <span class="text-gray-500 dark:text-gray-400">-${{ formatAmount(refundedAmount) }} · {{ t('admin.users.usageRefund.requests', { count: refundedCount }) }}</span>
            </div>
            <div class="flex justify-between">
              <span class="text-gray-600 dark:text-gray-300">{{ t('admin.users.usageRefund.selectedConsumed') }}</span>
              <span class="text-gray-900 dark:text-gray-100" data-test="usage-refund-selected">${{ formatAmount(selectedAmount) }} · {{ t('admin.users.usageRefund.requests', { count: selectedCount }) }}</span>
            </div>
            <div class="flex justify-between border-t border-blue-200 pt-1.5 dark:border-blue-800">
              <span class="font-medium text-gray-700 dark:text-gray-200">{{ t('admin.users.usageRefund.refundAmount', { ratio: ratioValid ? ratio : '—' }) }}</span>
              <span class="font-bold text-emerald-600 dark:text-emerald-400" data-test="usage-refund-amount">+${{ formatAmount(refundAmount) }}</span>
            </div>
            <div class="flex justify-between">
              <span class="text-gray-600 dark:text-gray-300">{{ t('admin.users.newBalance') }}</span>
              <span class="text-gray-900 dark:text-gray-100">${{ formatAmount(user.balance + refundAmount) }}</span>
            </div>
          </div>
          <p v-if="preview.truncated" class="text-xs text-amber-600 dark:text-amber-400">{{ t('admin.users.usageRefund.truncated') }}</p>
          <p class="text-xs text-gray-500 dark:text-dark-400">{{ t('admin.users.usageRefund.onceHint') }}</p>
        </template>

        <!-- Recent refunds -->
        <div v-if="preview.recent_refunds.length > 0" class="rounded-xl border border-gray-200 dark:border-dark-600">
          <button type="button" class="flex w-full items-center justify-between px-4 py-2 text-sm text-gray-700 dark:text-gray-300" @click="showRecent = !showRecent">
            <span>{{ t('admin.users.usageRefund.recent', { count: preview.recent_refunds.length }) }}</span>
            <Icon :name="showRecent ? 'chevronUp' : 'chevronDown'" size="sm" />
          </button>
          <ul v-if="showRecent" class="max-h-40 divide-y divide-gray-100 overflow-y-auto border-t border-gray-100 text-xs dark:divide-dark-700 dark:border-dark-700" data-test="usage-refund-recent">
            <li v-for="item in preview.recent_refunds" :key="item.id" class="flex items-start justify-between gap-3 px-4 py-2">
              <div class="min-w-0">
                <p class="text-gray-700 dark:text-gray-300">
                  {{ formatRangeTime(item.range_start) }} ~ {{ formatRangeTime(item.range_end) }} · {{ item.ratio_percent }}%
                  <span v-if="item.group_ids.length || item.models.length" class="text-gray-400">· {{ t('admin.users.usageRefund.filtered') }}</span>
                </p>
                <p v-if="item.notes" class="truncate text-gray-400" :title="item.notes">{{ item.notes }}</p>
              </div>
              <div class="flex-shrink-0 text-right">
                <p class="font-medium text-emerald-600 dark:text-emerald-400">+${{ formatAmount(item.refund_amount) }}</p>
                <p class="text-gray-400">{{ formatDateTime(item.created_at) }}</p>
              </div>
            </li>
          </ul>
        </div>

        <!-- Notes -->
        <div v-if="windowCount > 0">
          <label class="input-label">{{ t('admin.users.notes') }}</label>
          <textarea v-model="notes" rows="2" class="input" maxlength="500" :placeholder="defaultNotes" data-test="usage-refund-notes"></textarea>
        </div>
      </template>
    </div>

    <template #footer>
      <div class="flex justify-end gap-3">
        <button type="button" class="btn btn-secondary" @click="$emit('close')">{{ t('common.cancel') }}</button>
        <button
          type="button"
          data-test="usage-refund-submit"
          class="btn bg-emerald-600 text-white disabled:opacity-50"
          :disabled="!canSubmit"
          @click="submit"
        >
          {{ submitting ? t('common.saving') : t('admin.users.usageRefund.confirm', { amount: formatAmount(refundAmount) }) }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { UsageRefundBreakdownItem, UsageRefundPeriodDays, UsageRefundPreview } from '@/api/admin/users'
import { useAppStore } from '@/stores/app'
import { extractApiErrorCode, extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import type { AdminUser } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'

const props = defineProps<{ show: boolean; user: AdminUser | null }>()
const emit = defineEmits<{ close: []; success: [] }>()
const { t } = useI18n()
const appStore = useAppStore()

const periodOptions: UsageRefundPeriodDays[] = [1, 3, 7]

const periodDays = ref<UsageRefundPeriodDays>(1)
const preview = ref<UsageRefundPreview | null>(null)
const loading = ref(false)
const loadError = ref('')
const submitting = ref(false)
const selectedGroups = ref<number[]>([])
const selectedModels = ref<string[]>([])
const ratio = ref<number>(100)
const notes = ref('')
const showRecent = ref(false)
// 每份预览一个幂等键：同一次提交的网络重试会重放首次结果。
let idempotencyKey = ''
let requestVersion = 0

const newIdempotencyKey = (userId: number) => {
  const random = globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
  return `usage-refund-${userId}-${random}`
}

const round8 = (value: number) => Math.round(value * 1e8) / 1e8

const formatAmount = (value: number) => {
  if (!Number.isFinite(value) || Math.abs(value) < 1e-10) return '0.00'
  const fixed = value.toFixed(4).replace(/0+$/, '')
  const [intPart, decPart = ''] = fixed.split('.')
  return `${intPart}.${decPart.padEnd(2, '0')}`
}

const validTimeZone = computed(() => {
  const tz = preview.value?.timezone
  if (!tz) return undefined
  try {
    new Intl.DateTimeFormat(undefined, { timeZone: tz })
    return tz
  } catch {
    return undefined
  }
})

// 时段按站点时区的自然日计算，展示也用站点时区。
const formatRangeTime = (value: string) =>
  formatDateTime(value, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
    timeZone: validTimeZone.value
  })

const chipClass = (active: boolean) => [
  'rounded-lg border px-3 py-1.5 text-sm transition-colors disabled:opacity-50',
  active
    ? 'border-primary-500 bg-primary-50 text-primary-700 dark:border-primary-400 dark:bg-primary-900/30 dark:text-primary-300'
    : 'border-gray-200 bg-white text-gray-700 hover:bg-gray-50 dark:border-dark-600 dark:bg-dark-800 dark:text-gray-300 dark:hover:bg-dark-700'
]

const items = computed<UsageRefundBreakdownItem[]>(() => preview.value?.items ?? [])

const matchesGroup = (item: UsageRefundBreakdownItem) =>
  selectedGroups.value.length === 0 || selectedGroups.value.includes(item.group_id)
const matchesModel = (item: UsageRefundBreakdownItem) =>
  selectedModels.value.length === 0 || selectedModels.value.includes(item.model)

const groupLabel = (item: UsageRefundBreakdownItem) =>
  item.group_id === 0 ? t('admin.users.usageRefund.noGroup') : item.group_name || `#${item.group_id}`

const groupOptions = computed(() => {
  const byId = new Map<number, { id: number; label: string; amount: number }>()
  for (const item of items.value) {
    if (item.refundable_count <= 0) continue
    const option = byId.get(item.group_id) ?? { id: item.group_id, label: groupLabel(item), amount: 0 }
    option.amount += item.refundable_amount
    byId.set(item.group_id, option)
  }
  return [...byId.values()].sort((a, b) => b.amount - a.amount)
})

// 模型选项随分组筛选收窄，只列出仍有可返还消耗的模型。
const modelOptions = computed(() => {
  const byModel = new Map<string, { model: string; amount: number }>()
  for (const item of items.value) {
    if (item.refundable_count <= 0 || !matchesGroup(item)) continue
    const option = byModel.get(item.model) ?? { model: item.model, amount: 0 }
    option.amount += item.refundable_amount
    byModel.set(item.model, option)
  }
  return [...byModel.values()].sort((a, b) => b.amount - a.amount)
})

watch(modelOptions, (options) => {
  const available = new Set(options.map(option => option.model))
  if (selectedModels.value.some(model => !available.has(model))) {
    selectedModels.value = selectedModels.value.filter(model => available.has(model))
  }
})

const sum = (list: UsageRefundBreakdownItem[], pick: (item: UsageRefundBreakdownItem) => number) =>
  round8(list.reduce((total, item) => total + pick(item), 0))

const windowAmount = computed(() => sum(items.value, item => item.refundable_amount + item.refunded_amount))
const windowCount = computed(() => items.value.reduce((n, item) => n + item.refundable_count + item.refunded_count, 0))
const refundedAmount = computed(() => sum(items.value, item => item.refunded_amount))
const refundedCount = computed(() => items.value.reduce((n, item) => n + item.refunded_count, 0))

const selectedItems = computed(() => items.value.filter(item => matchesGroup(item) && matchesModel(item)))
const selectedAmount = computed(() => sum(selectedItems.value, item => item.refundable_amount))
const selectedCount = computed(() => selectedItems.value.reduce((n, item) => n + item.refundable_count, 0))

const ratioValid = computed(() => Number.isInteger(ratio.value) && ratio.value >= 1 && ratio.value <= 100)
// 预估值；以服务端 numeric 计算结果为准（ROUND(合计 × 比例 / 100, 8)）。
const refundAmount = computed(() => (ratioValid.value ? round8((selectedAmount.value * ratio.value) / 100) : 0))

const canSubmit = computed(
  () => !!preview.value && !loading.value && !submitting.value && ratioValid.value && selectedCount.value > 0 && refundAmount.value > 0
)

const defaultNotes = computed(() => {
  if (!preview.value) return ''
  const dateOnly = (value: string) =>
    formatDateTime(value, { year: 'numeric', month: '2-digit', day: '2-digit', timeZone: validTimeZone.value })
  return t('admin.users.usageRefund.defaultNotes', {
    start: dateOnly(preview.value.range_start),
    end: dateOnly(preview.value.range_end),
    ratio: ratioValid.value ? ratio.value : 100
  })
})

const toggleGroup = (id: number) => {
  selectedGroups.value = selectedGroups.value.includes(id)
    ? selectedGroups.value.filter(value => value !== id)
    : [...selectedGroups.value, id]
}

const toggleModel = (model: string) => {
  selectedModels.value = selectedModels.value.includes(model)
    ? selectedModels.value.filter(value => value !== model)
    : [...selectedModels.value, model]
}

const loadPreview = async () => {
  const user = props.user
  if (!user) return
  const version = ++requestVersion
  loading.value = true
  loadError.value = ''
  try {
    const result = await adminAPI.users.previewUsageRefund(user.id, periodDays.value)
    if (version !== requestVersion) return
    preview.value = result
    idempotencyKey = newIdempotencyKey(user.id)
  } catch (error) {
    if (version !== requestVersion) return
    preview.value = null
    loadError.value = extractApiErrorMessage(error, t('common.error'))
  } finally {
    if (version === requestVersion) loading.value = false
  }
}

const selectPeriod = (days: UsageRefundPeriodDays) => {
  if (periodDays.value === days && preview.value) return
  periodDays.value = days
  selectedGroups.value = []
  selectedModels.value = []
  loadPreview()
}

const submit = async () => {
  const user = props.user
  if (!user || !preview.value || !canSubmit.value) return
  submitting.value = true
  try {
    const refund = await adminAPI.users.applyUsageRefund(
      user.id,
      {
        period_days: periodDays.value,
        range_end: preview.value.range_end,
        group_ids: [...selectedGroups.value],
        models: [...selectedModels.value],
        ratio_percent: ratio.value,
        notes: notes.value.trim() || defaultNotes.value
      },
      idempotencyKey
    )
    appStore.showSuccess(
      t('admin.users.usageRefund.success', { amount: formatAmount(refund.refund_amount), count: refund.request_count })
    )
    emit('success')
    emit('close')
  } catch (error) {
    const code = extractApiErrorCode(error)
    if (code === 'USAGE_REFUND_PREVIEW_EXPIRED' || code === 'USAGE_REFUND_NOTHING_TO_REFUND') {
      appStore.showError(t(code === 'USAGE_REFUND_PREVIEW_EXPIRED'
        ? 'admin.users.usageRefund.previewExpired'
        : 'admin.users.usageRefund.nothingToRefund'))
      await loadPreview()
    } else {
      appStore.showError(extractApiErrorMessage(error, t('common.error')))
    }
  } finally {
    submitting.value = false
  }
}

watch(
  () => props.show,
  (visible) => {
    requestVersion++
    if (!visible) return
    periodDays.value = 1
    preview.value = null
    loadError.value = ''
    selectedGroups.value = []
    selectedModels.value = []
    ratio.value = 100
    notes.value = ''
    showRecent.value = false
    loadPreview()
  },
  { immediate: true }
)
</script>
