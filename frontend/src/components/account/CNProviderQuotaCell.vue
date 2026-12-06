<template>
  <div
    v-if="visible"
    data-test="cn-provider-quota"
    class="min-w-[220px] space-y-1"
  >
    <!-- Tier rows: 5h + weekly utilization bars from the current snapshot/probe.
         复用账号页 UsageProgressBar：同阈值配色、同倒计时格式。 -->
    <div v-if="data?.success && data.tiers?.length" class="space-y-1">
      <UsageProgressBar
        v-for="tier in data.tiers"
        :key="tier.window"
        data-test="cn-provider-quota-tier"
        :label="windowLabel(tier.window)"
        :color="tier.window === 'weekly' ? 'emerald' : 'indigo'"
        :utilization="tier.used_percent"
        :resets-at="tier.reset_at"
        :pace-window="usagePaceWindow(tier.window)"
        :window-stats="windowStatsFor(tier.window)"
        :estimated-total-cost="estimatedTotalCostFor(tier)"
        :estimated-total-cost-low-confidence="estimateLowConfidenceFor(tier)"
      />
    </div>

    <!-- Explicit refresh action (aligned with the OpenAI "Query" / Grok "Probe"
         buttons): a verb label tells users this chip is clickable. The previous
         noun label ("5h/weekly") read as a passive caption and users could not
         discover the manual refresh. -->
    <div class="flex flex-wrap items-center gap-1.5">
      <button
        type="button"
        data-test="cn-provider-quota-probe"
        class="inline-flex items-center gap-0.5 whitespace-nowrap rounded px-1.5 py-0.5 text-[10px] font-medium leading-4 text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
        :disabled="loading"
        :title="t('admin.accounts.cnProviders.probeTooltip')"
        @click="handleProbe()"
      >
        <svg
          class="h-2.5 w-2.5"
          :class="{ 'animate-spin': loading }"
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
        {{ t('admin.accounts.cnProviders.probe') }}
      </button>
    </div>

    <div
      v-if="error"
      class="truncate text-[10px] leading-4 text-red-600 dark:text-red-400"
      :title="error"
    >
      {{ truncatedError }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { CNProviderQuotaProbeResult, CNQuotaTier } from '@/api/admin/cnProviders'
import type { Account, WindowStats } from '@/types'
import { estimateWindowTotalCost, isEstimateLowConfidence } from '@/utils/windowCostEstimate'
import { usagePaceWindow } from '@/utils/usagePace'
import { cnQuotaCellVisible } from './credentialsBuilder'
import UsageProgressBar from './UsageProgressBar.vue'

const props = defineProps<{
  account: Account
}>()

const { t } = useI18n()

const visible = computed(() => cnQuotaCellVisible(props.account))

const loading = ref(false)
const error = ref<string | null>(null)
const probeData = ref<CNProviderQuotaProbeResult | null>(null)
let probeGeneration = 0

// 后端周期任务/手动探测写入的 extra 快照键（<provider>_ 前缀，与后端
// cnQuotaExtraUpdates 对齐）。页面加载即有数据，无需等待探测。
const SNAPSHOT_STALE_MS = 15 * 60 * 1000

// 自动探测去抖窗口与最近一次自动探测时间（模块级，跨实例共享）。
const AUTO_PROBE_DEBOUNCE_MS = 5 * 60 * 1000
const lastAutoProbeAt = new Map<number, number>()

const readExtraNumber = (key: string): number | null => {
  const v = (props.account.extra as Record<string, unknown> | undefined)?.[key]
  return typeof v === 'number' && Number.isFinite(v) ? v : null
}

const readExtraString = (key: string): string => {
  const v = (props.account.extra as Record<string, unknown> | undefined)?.[key]
  return typeof v === 'string' ? v : ''
}

// 从持久化快照构造展示数据（缺少 5h/weekly 两档键时返回 null）。
const snapshotData = computed<CNProviderQuotaProbeResult | null>(() => {
  const platform = props.account.platform
  const used5h = readExtraNumber(`${platform}_5h_used_percent`)
  const usedWeekly = readExtraNumber(`${platform}_weekly_used_percent`)
  const usedMonthly = readExtraNumber(`${platform}_monthly_used_percent`)
  if (used5h == null && usedWeekly == null && usedMonthly == null) return null
  const tiers: CNProviderQuotaProbeResult['tiers'] = []
  if (used5h != null) {
    tiers.push({ window: '5h', used_percent: used5h, reset_at: readExtraString(`${platform}_5h_reset_at`) || undefined })
  }
  if (usedWeekly != null) {
    tiers.push({ window: 'weekly', used_percent: usedWeekly, reset_at: readExtraString(`${platform}_weekly_reset_at`) || undefined })
  }
  if (usedMonthly != null) {
    tiers.push({ window: 'monthly', used_percent: usedMonthly, reset_at: readExtraString(`${platform}_monthly_reset_at`) || undefined })
  }
  return { success: true, tiers } as CNProviderQuotaProbeResult
})

const data = computed(() => probeData.value ?? snapshotData.value)

// A list refresh replaces account.extra even when its quota snapshot is
// unchanged. Keep a manual probe until the quota values or snapshot version
// actually change, rather than reverting it on unrelated account updates.
watch(
  [snapshotData, () => readExtraString(`${props.account.platform}_usage_updated_at`)],
  (next, previous) => {
    if (JSON.stringify(next) !== JSON.stringify(previous)) probeData.value = null
  }
)

// 快照是否过期（无更新时间或超过 staleness 窗口）→ 挂载时需要自动探测。
const snapshotIsStale = computed(() => {
  const updatedAt = readExtraString(`${props.account.platform}_usage_updated_at`)
  if (!updatedAt) return true
  const ts = new Date(updatedAt).getTime()
  return Number.isNaN(ts) || Date.now() - ts > SNAPSHOT_STALE_MS
})

// 挂载时：先用持久化快照渲染；快照缺失或过期再自动探测一次（失败显示错误，
// 避免静默失败导致单元格空白无提示）。
onMounted(() => {
  if (!visible.value) return
  loadWindowStats()
  if (!snapshotIsStale.value) return
  // 模块级去抖：列表页每行一个实例，翻页/筛选/刷新会重复挂载；同一账号
  // 短时间内已自动探测过则跳过，避免对上游形成探测风暴。
  const last = lastAutoProbeAt.get(props.account.id) ?? 0
  if (Date.now() - last < AUTO_PROBE_DEBOUNCE_MS) return
  lastAutoProbeAt.set(props.account.id, Date.now())
  handleProbe()
})

const extractErrorMessage = (e: unknown): string => {
  const err = e as {
    message?: string
    reason?: string
    response?: { data?: { message?: string; error?: string } }
  }
  return (
    err?.message ||
    err?.reason ||
    err?.response?.data?.message ||
    err?.response?.data?.error ||
    t('common.error')
  )
}

const truncatedError = computed(() => {
  if (!error.value) return ''
  return error.value.length > 80 ? `${error.value.slice(0, 80)}...` : error.value
})

const windowLabel = (window: string) => {
  if (window === 'weekly') return t('admin.accounts.cnProviders.windowWeekly')
  if (window === 'monthly') return t('admin.accounts.cnProviders.windowMonthly')
  return t('admin.accounts.cnProviders.window5h')
}

// ===== 窗口本地用量 + 预计总费用（仅 MiniMax） =====
// 额度条形图来自上游快照（使用率 / 重置时间）；窗口内的请求数、token、费用来自本地
// 用量库，由 /quota-window-stats 单独返回（只读本地库，不探测上游）。预计总费用 =
// 窗口已产生费用 ÷ 使用率 × 100，与 Anthropic / OpenAI / Grok 的口径一致。
const supportsWindowStats = computed(() => props.account.platform === 'minimax')

const windowStatsByWindow = ref<Record<string, WindowStats>>({})
let statsGeneration = 0

const windowStatsFor = (window: string): WindowStats | null =>
  windowStatsByWindow.value[window] ?? null

const estimatedTotalCostFor = (tier: CNQuotaTier): number | null =>
  estimateWindowTotalCost({
    utilization: tier.used_percent,
    window_stats: windowStatsFor(tier.window)
  })

const estimateLowConfidenceFor = (tier: CNQuotaTier): boolean =>
  isEstimateLowConfidence(estimatedTotalCostFor(tier), tier.used_percent)

const loadWindowStats = async () => {
  if (!supportsWindowStats.value) return
  const generation = ++statsGeneration
  const accountID = props.account.id
  try {
    const result = await adminAPI.cnProviders.queryQuotaWindowStats(accountID)
    if (generation !== statsGeneration) return
    const next: Record<string, WindowStats> = {}
    for (const w of result.windows ?? []) next[w.window] = w.window_stats
    windowStatsByWindow.value = next
  } catch {
    // 窗口用量只是补充信息：查询失败时保持已有数据，不覆盖额度条形图，也不显示错误行。
  }
}

const handleProbe = async () => {
  if (loading.value) return
  const generation = ++probeGeneration
  const accountID = props.account.id
  loading.value = true
  error.value = null
  try {
    const result = await adminAPI.cnProviders.queryQuota(accountID)
    if (generation !== probeGeneration) return
    // 失败时保留已渲染的快照条形图（仅显示错误行），成功才覆盖。
    if (result.success) {
      probeData.value = result
      // 探测刷新了 reset_at，窗口起点可能前移：重新拉一次窗口用量。
      loadWindowStats()
    } else {
      error.value = result.error || t('common.error')
    }
  } catch (e) {
    if (generation === probeGeneration) error.value = extractErrorMessage(e)
  } finally {
    if (generation === probeGeneration) loading.value = false
  }
}

watch(
  [() => props.account.id, () => props.account.platform],
  () => {
    probeGeneration++
    probeData.value = null
    error.value = null
    loading.value = false
    statsGeneration++
    windowStatsByWindow.value = {}
    if (visible.value) loadWindowStats()
  }
)

// 后台周期探测回写快照（usage_updated_at 变化）时窗口起点可能已前移，重新拉取窗口用量。
watch(
  () => readExtraString(`${props.account.platform}_usage_updated_at`),
  () => {
    if (visible.value) loadWindowStats()
  }
)
</script>
