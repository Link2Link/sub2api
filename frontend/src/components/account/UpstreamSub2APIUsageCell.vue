<template>
  <div
    v-if="visible"
    class="min-w-0 max-w-full space-y-1"
    data-testid="upstream-sub2api-usage-cell"
  >
    <!-- Header line: plan name / balance / remaining / expiry -->
    <div v-if="usage" class="flex flex-wrap items-center gap-1 text-[10px] leading-4">
      <span
        v-if="usage.plan_name"
        class="max-w-[140px] truncate rounded bg-sky-100 px-1.5 py-0.5 font-medium text-sky-700 dark:bg-sky-900/40 dark:text-sky-300"
        :title="usage.plan_name"
        data-testid="upstream-sub2api-plan-name"
      >
        {{ usage.plan_name }}
      </span>
      <span
        v-if="balanceSummary"
        class="rounded bg-emerald-50 px-1.5 py-0.5 font-mono font-medium text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300"
        :title="t('admin.accounts.upstreamBilling.usageRemainingTooltip')"
        data-testid="upstream-sub2api-balance"
      >
        {{ balanceSummary }}
      </span>
      <span
        v-if="expiryLabel"
        class="text-[9px] text-gray-500 dark:text-gray-400"
        :title="t('admin.accounts.upstreamBilling.usageExpiresTooltip', { value: expiryLabel })"
        data-testid="upstream-sub2api-expires"
      >
        {{ expiryLabel }}
      </span>
    </div>

    <!-- Subscription / Quota / Rate-limit progress bars -->
    <div v-if="bars.length > 0" class="space-y-1">
      <div v-for="bar in bars" :key="bar.key" :title="bar.tooltip" :data-testid="`upstream-sub2api-bar-${bar.key}`">
        <UsageProgressBar
          :label="bar.label"
          :utilization="bar.utilization"
          :resets-at="bar.resetsAt"
          :color="bar.color"
        />
      </div>
    </div>

    <!-- Error feedback on manual refresh -->
    <div
      v-if="error"
      class="truncate text-[10px] leading-4 text-red-600 dark:text-red-400"
      :title="error"
      data-testid="upstream-sub2api-usage-error"
    >
      {{ error }}
    </div>

    <!-- Explicit refresh action -->
    <div class="flex items-center gap-1.5 pt-0.5">
      <button
        type="button"
        class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
        :disabled="refreshing"
        :title="t('admin.accounts.upstreamBilling.usageRefreshTooltip')"
        data-testid="upstream-sub2api-usage-refresh"
        @click="refreshUsage"
      >
        <svg
          class="h-2.5 w-2.5"
          :class="{ 'animate-spin': refreshing }"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
        >
          <path
            stroke-linecap="round"
            stroke-linejoin="round"
            stroke-width="2"
            d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
          />
        </svg>
        {{ usage ? t('admin.accounts.usageWindow.activeQuery') : t('admin.accounts.upstreamBilling.usageFetch') }}
      </button>
      <span
        v-if="fetchedAtText"
        class="text-[9px] text-gray-400 dark:text-gray-500"
        :title="t('admin.accounts.upstreamBilling.updatedAt', { value: fetchedAtText })"
      >
        {{ fetchedAtShort }}
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { Account, UpstreamBillingProbeSnapshot, UpstreamSub2APIUsageData } from '@/types'
import { formatDateTime } from '@/utils/format'
import UsageProgressBar from './UsageProgressBar.vue'

interface UpstreamUsageBar {
  key: string
  label: string
  utilization: number
  resetsAt?: string | null
  color: 'indigo' | 'emerald' | 'purple' | 'amber'
  tooltip: string
}

const AUTO_FETCH_DEBOUNCE_MS = 5 * 60 * 1000
const lastAutoFetchAt = new Map<number, number>()

const props = defineProps<{ account: Account }>()
const emit = defineEmits<{ updated: [snapshot: UpstreamBillingProbeSnapshot] }>()
const { t } = useI18n()

const refreshing = ref(false)
const error = ref<string | null>(null)
const localSnapshot = ref<UpstreamBillingProbeSnapshot | undefined>(props.account.extra?.upstream_billing_probe)

watch(
  () => props.account.extra?.upstream_billing_probe,
  (next) => {
    localSnapshot.value = next
  }
)

watch(
  () => props.account.id,
  () => {
    error.value = null
    refreshing.value = false
    localSnapshot.value = props.account.extra?.upstream_billing_probe
  }
)

const snapshot = computed(() => localSnapshot.value)
const usage = computed<UpstreamSub2APIUsageData | null>(() => snapshot.value?.usage ?? null)

const isDetectedSub2APIUpstream = computed(() => {
  if (props.account.type !== 'apikey') return false
  if (usage.value) return true
  return snapshot.value?.status === 'ok' && snapshot.value?.data?.object === 'sub2api.key_billing'
})

const visible = computed(() => isDetectedSub2APIUpstream.value)

const formatUSD = (value: number): string => {
  if (!Number.isFinite(value)) return '$0.00'
  return value >= 100 ? `$${value.toFixed(1)}` : `$${value.toFixed(2)}`
}

const calcUtilization = (used: number, limit: number): number => {
  if (!Number.isFinite(limit) || limit <= 0) return 0
  if (!Number.isFinite(used) || used <= 0) return 0
  return Math.round((used / limit) * 1000) / 10
}

const bars = computed<UpstreamUsageBar[]>(() => {
  const u = usage.value
  if (!u) return []
  const items: UpstreamUsageBar[] = []

  if (u.subscription) {
    const sub = u.subscription
    if (typeof sub.daily_limit_usd === 'number' && sub.daily_limit_usd > 0) {
      const used = sub.daily_usage_usd ?? 0
      items.push({
        key: 'sub-1d',
        label: '1d',
        utilization: calcUtilization(used, sub.daily_limit_usd),
        color: 'indigo',
        tooltip: `${t('admin.accounts.upstreamBilling.usageDaily')}: ${formatUSD(used)} / ${formatUSD(sub.daily_limit_usd)}`
      })
    }
    if (typeof sub.weekly_limit_usd === 'number' && sub.weekly_limit_usd > 0) {
      const used = sub.weekly_usage_usd ?? 0
      let resetsAt: string | null = null
      if (sub.weekly_window_start) {
        const startMs = Date.parse(sub.weekly_window_start)
        if (Number.isFinite(startMs)) {
          resetsAt = new Date(startMs + 7 * 24 * 60 * 60 * 1000).toISOString()
        }
      }
      items.push({
        key: 'sub-7d',
        label: '7d',
        utilization: calcUtilization(used, sub.weekly_limit_usd),
        resetsAt,
        color: 'emerald',
        tooltip: `${t('admin.accounts.upstreamBilling.usageWeekly')}: ${formatUSD(used)} / ${formatUSD(sub.weekly_limit_usd)}`
      })
    }
    if (typeof sub.monthly_limit_usd === 'number' && sub.monthly_limit_usd > 0) {
      const used = sub.monthly_usage_usd ?? 0
      items.push({
        key: 'sub-30d',
        label: '30d',
        utilization: calcUtilization(used, sub.monthly_limit_usd),
        color: 'purple',
        tooltip: `${t('admin.accounts.upstreamBilling.usageMonthly')}: ${formatUSD(used)} / ${formatUSD(sub.monthly_limit_usd)}`
      })
    }
  }

  if (u.rate_limits && u.rate_limits.length > 0) {
    const colorMap: Record<string, 'indigo' | 'emerald' | 'purple' | 'amber'> = {
      '5h': 'indigo',
      '1d': 'amber',
      '7d': 'emerald'
    }
    for (const rl of u.rate_limits) {
      if (rl.limit <= 0) continue
      items.push({
        key: `rl-${rl.window}`,
        label: rl.window,
        utilization: calcUtilization(rl.used, rl.limit),
        resetsAt: rl.reset_at ?? null,
        color: colorMap[rl.window] ?? 'indigo',
        tooltip: `${rl.window}: ${formatUSD(rl.used)} / ${formatUSD(rl.limit)}`
      })
    }
  }

  if (u.quota && u.quota.limit > 0) {
    items.push({
      key: 'quota-total',
      label: 'total',
      utilization: calcUtilization(u.quota.used, u.quota.limit),
      color: 'purple',
      tooltip: `${t('admin.accounts.upstreamBilling.usageQuota')}: ${formatUSD(u.quota.used)} / ${formatUSD(u.quota.limit)}`
    })
  }

  return items
})

const balanceSummary = computed(() => {
  const u = usage.value
  if (!u) return ''
  if (typeof u.balance === 'number' && Number.isFinite(u.balance)) {
    return `${t('admin.accounts.upstreamBilling.usageBalance')} ${formatUSD(u.balance)}`
  }
  if (typeof u.remaining === 'number' && Number.isFinite(u.remaining)) {
    if (u.remaining < 0) return t('admin.accounts.upstreamBilling.usageUnlimited')
    return `${t('admin.accounts.upstreamBilling.usageRemaining')} ${formatUSD(u.remaining)}`
  }
  return ''
})

const expiryLabel = computed(() => {
  const raw = usage.value?.subscription?.expires_at || usage.value?.expires_at
  if (!raw) return ''
  const ms = Date.parse(raw)
  if (!Number.isFinite(ms)) return ''
  const date = new Date(ms)
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${t('admin.accounts.subscriptionExpires')} ${month}-${day}`
})

const fetchedAtText = computed(() => {
  const raw = usage.value?.fetched_at
  if (!raw) return ''
  return formatDateTime(raw)
})

const fetchedAtShort = computed(() => {
  const raw = usage.value?.fetched_at
  if (!raw) return ''
  const ms = Date.parse(raw)
  if (!Number.isFinite(ms)) return ''
  const date = new Date(ms)
  const hh = String(date.getHours()).padStart(2, '0')
  const mm = String(date.getMinutes()).padStart(2, '0')
  return `${hh}:${mm}`
})

const refreshUsage = async () => {
  if (refreshing.value) return
  refreshing.value = true
  error.value = null
  try {
    const result = await adminAPI.accounts.probeUpstreamUsage(props.account.id)
    if (result.snapshot) {
      localSnapshot.value = result.snapshot
      emit('updated', result.snapshot)
    }
  } catch (err) {
    const e = err as { message?: string; response?: { data?: { message?: string } } }
    error.value = e?.response?.data?.message || e?.message || t('admin.accounts.upstreamBilling.usageFetchFailed')
  } finally {
    refreshing.value = false
  }
}

onMounted(() => {
  if (!visible.value || usage.value) return
  // 已确认上游为 Sub2API 但尚未拉取过 /v1/usage 时自动拉取一次（带模块级去抖）。
  const last = lastAutoFetchAt.get(props.account.id) ?? 0
  if (Date.now() - last < AUTO_FETCH_DEBOUNCE_MS) return
  lastAutoFetchAt.set(props.account.id, Date.now())
  void refreshUsage()
})
</script>
