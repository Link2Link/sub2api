<template>
  <div class="card flex flex-col p-4" :data-testid="`model-frontier-chart-${axis}`">
    <div class="mb-3 flex items-start justify-between gap-3">
      <div class="min-w-0">
        <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ title }}</h3>
        <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">{{ subtitle }}</p>
      </div>
      <span
        class="inline-flex shrink-0 items-center gap-1 rounded-full bg-emerald-50 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300"
      >
        <span class="inline-block h-0 w-4 border-t-2 border-dashed border-emerald-500"></span>
        {{ t('usage.modelFrontier.paretoLine') }}
      </span>
    </div>

    <label v-if="axis === 'cost' && groups.length" class="mb-3 flex items-center gap-2 text-xs text-gray-600 dark:text-gray-300">
      {{ t('usage.modelFrontier.costGroup') }}
      <select v-model.number="selectedGroup" class="input w-auto py-1 text-xs" data-testid="model-frontier-group">
        <option :value="0">{{ t('usage.modelFrontier.lowestGroupCost') }}</option>
        <option v-for="[id, name] in groups" :key="id" :value="id">{{ name }}</option>
      </select>
    </label>
    <div v-if="loading" class="flex h-96 items-center justify-center">
      <LoadingSpinner />
    </div>
    <div
      v-else-if="!plotted.length"
      class="flex h-96 items-center justify-center px-6 text-center text-sm text-gray-500 dark:text-gray-400"
    >
      {{ emptyText }}
    </div>
    <template v-else>
      <div class="relative h-96">
        <Scatter :data="chartData" :options="chartOptions" :plugins="[labelPlugin]" />
      </div>
      <div class="mt-3 space-y-2">
        <p class="text-xs text-gray-600 dark:text-gray-300" data-testid="model-frontier-list">
          <span class="font-medium text-emerald-600 dark:text-emerald-400">{{ t('usage.modelFrontier.frontierModels') }}:</span>
          {{ frontierSummary }}
        </p>
        <div v-if="creators.length" class="flex flex-wrap gap-x-3 gap-y-1">
          <span
            v-for="creator in creators"
            :key="creator.name"
            class="inline-flex items-center gap-1 text-[11px] text-gray-500 dark:text-gray-400"
          >
            <span class="inline-block h-2 w-2 rounded-full" :style="{ backgroundColor: creator.color }"></span>
            {{ creator.name }}
          </span>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Chart as ChartJS,
  LinearScale,
  LogarithmicScale,
  PointElement,
  LineElement,
  Tooltip,
  type Chart,
  type Plugin
} from 'chart.js'
import { Scatter } from 'vue-chartjs'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import type { ModelFrontierPoint } from '@/api/usage'
import { formatDateTime } from '@/utils/format'
import { computeParetoFrontier } from '@/utils/paretoFrontier'

ChartJS.register(LinearScale, LogarithmicScale, PointElement, LineElement, Tooltip)

type Axis = 'cost' | 'speed'
type LabelAlign = 'left' | 'right' | 'center'

const props = withDefaults(
  defineProps<{
    axis: Axis
    title: string
    subtitle?: string
    points: ModelFrontierPoint[]
    loading?: boolean
    emptyText?: string
    showAdminDetails?: boolean
    recentSampleLimit?: number
  }>(),
  {
    subtitle: '',
    loading: false,
    emptyText: '',
    showAdminDetails: false,
    recentSampleLimit: 50
  }
)

const { t } = useI18n()

const FALLBACK_COLORS = ['#3b82f6', '#10b981', '#f59e0b', '#ef4444', '#8b5cf6', '#ec4899', '#14b8a6', '#f97316', '#6366f1', '#84cc16']
const FRONTIER_COLOR = '#10b981'
const MAX_LABELS_ALL_POINTS = 12

const isDark = () => typeof document !== 'undefined' && document.documentElement.classList.contains('dark')

const selectedGroup = ref(0)
const groups = computed(() => {
  const choices = new Map<number, string>()
  for (const p of props.points) {
    for (const q of p.group_costs ?? []) choices.set(q.group_id, q.group_name)
  }
  return [...choices].sort((a, b) => a[1].localeCompare(b[1]) || a[0] - b[0])
})
watch(groups, (options) => {
  if (selectedGroup.value && !options.some(([id]) => id === selectedGroup.value)) selectedGroup.value = 0
})
const quoteOf = (p: ModelFrontierPoint) => selectedGroup.value
  ? p.group_costs?.find(q => q.group_id === selectedGroup.value)
  : p.group_costs?.[0]

const xOf = (p: ModelFrontierPoint): number | null => {
  const v = props.axis === 'cost' ? quoteOf(p)?.cost_per_million_tokens : p.avg_output_tps
  return v != null && Number.isFinite(v) && (props.axis === 'cost' ? v >= 0 : v > 0) ? v : null
}

const plotted = computed(() => props.points.filter((p) => xOf(p) !== null && Number.isFinite(p.intelligence_index)))

const frontier = computed(() =>
  computeParetoFrontier(plotted.value, (p) => xOf(p) as number, (p) => p.intelligence_index, props.axis === 'cost' ? 'lower' : 'higher')
)
const frontierKeys = computed(() => new Set(frontier.value.map((p) => p.key)))

const pointLabel = (p: ModelFrontierPoint) => {
  const effort = p.score_reasoning_effort || p.reasoning_effort
  return effort ? `${p.model} (${effort})` : p.model
}

const frontierSummary = computed(() => frontier.value.map(pointLabel).join(' → '))

const hashIndex = (value: string) => {
  let h = 0
  for (let i = 0; i < value.length; i++) h = (h * 31 + value.charCodeAt(i)) >>> 0
  return h % FALLBACK_COLORS.length
}

const relativeLuminance = (hex: string): number | null => {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex.trim())
  if (!m) return null
  const n = parseInt(m[1], 16)
  const channel = (c: number) => {
    const s = c / 255
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4)
  }
  return 0.2126 * channel((n >> 16) & 255) + 0.7152 * channel((n >> 8) & 255) + 0.0722 * channel(n & 255)
}

// AA 的厂商色优先；在当前主题下对比度过低（如深色模式下的纯黑）时换成可读的替代色。
const colorOf = (p: ModelFrontierPoint) => {
  const fallback = FALLBACK_COLORS[hashIndex(p.creator || p.model)]
  const color = p.creator_color?.trim()
  if (!color) return fallback
  const lum = relativeLuminance(color)
  if (lum === null) return fallback
  if (isDark() && lum < 0.06) return '#d1d5db'
  if (!isDark() && lum > 0.85) return '#6b7280'
  return color.startsWith('#') ? color : `#${color}`
}

const creators = computed(() => {
  const seen = new Map<string, string>()
  for (const p of plotted.value) {
    const name = p.creator || (p.score_source === 'manual' ? t('usage.modelFrontier.manualScore') : '')
    if (name && !seen.has(name)) seen.set(name, colorOf(p))
  }
  return Array.from(seen, ([name, color]) => ({ name, color })).slice(0, 12)
})

const formatCost = (v: number) => {
  if (v >= 100) return `$${v.toFixed(0)}`
  if (v >= 10) return `$${v.toFixed(1)}`
  if (v >= 1) return `$${v.toFixed(2)}`
  return `$${Number(v.toPrecision(4))}`
}
const chartData = computed(() => {
  const isFrontier = (p: ModelFrontierPoint) => frontierKeys.value.has(p.key)
  return {
    datasets: [
      {
        label: 'frontier',
        data: frontier.value.map((p) => ({ x: xOf(p) as number, y: p.intelligence_index })),
        showLine: true,
        borderColor: FRONTIER_COLOR,
        borderDash: [6, 4],
        borderWidth: 2,
        pointRadius: 0,
        pointHoverRadius: 0,
        pointHitRadius: 0,
        fill: false,
        order: 2
      },
      {
        label: 'models',
        data: plotted.value.map((p) => ({ x: xOf(p) as number, y: p.intelligence_index })),
        pointBackgroundColor: plotted.value.map(colorOf),
        pointBorderColor: plotted.value.map((p) => (isFrontier(p) ? FRONTIER_COLOR : isDark() ? '#1f2937' : '#ffffff')),
        pointBorderWidth: plotted.value.map((p) => (isFrontier(p) ? 2.5 : 1)),
        pointRadius: plotted.value.map((p) => (isFrontier(p) ? 7 : 5)),
        pointHoverRadius: 9,
        order: 1
      }
    ]
  }
})

const axisBounds = computed(() => {
  const xs = plotted.value.map((p) => xOf(p) as number)
  const ys = plotted.value.map((p) => p.intelligence_index)
  const minX = Math.min(...xs)
  const maxX = Math.max(...xs)
  const minY = Math.min(...ys)
  const maxY = Math.max(...ys)
  return { minX, maxX, minY, maxY }
})

const matchTypeLabel = (p: ModelFrontierPoint) => t(`usage.modelFrontier.matchTypes.${p.match_type}`)

const tooltipLines = (p: ModelFrontierPoint): string[] => {
  const lines: string[] = []
  lines.push(
    p.score_source === 'manual'
      ? `${t('usage.modelFrontier.intelligence')}: ${p.intelligence_index.toFixed(1)} (${t('usage.modelFrontier.manualScore')})`
      : `${t('usage.modelFrontier.intelligence')}: ${p.intelligence_index.toFixed(1)} · ${p.aa_name ?? ''}`
  )
  const q = quoteOf(p)
  if (q) {
    lines.push(`${t('usage.modelFrontier.standardCostPerMillion')}: ${formatCost(q.cost_per_million_tokens)} · ${q.group_name} (${q.rate_multiplier}×)`)
  }
  if (p.cost_per_million_tokens != null) {
    lines.push(`${t('usage.modelFrontier.costPerMillion')}: ${formatCost(p.cost_per_million_tokens)}`)
  }
  if (p.avg_output_tps != null) {
    lines.push(
      `${t('usage.modelFrontier.recentTps', { n: props.recentSampleLimit })}: ${p.avg_output_tps.toFixed(1)} tok/s (${t('usage.modelFrontier.samples', { n: p.tps_sample_count })})`
    )
  }
  if (p.models && p.models.length > 1) {
    lines.push(`${t('usage.modelFrontier.mergedModels')}: ${p.models.join(', ')}`)
  }
  lines.push(`${t('usage.modelFrontier.matchType')}: ${matchTypeLabel(p)}`)
  if (props.showAdminDetails && p.requests != null) {
    const activity =
      p.decayed_requests != null
        ? ` (${t('usage.modelFrontier.decayedRequests', { n: p.decayed_requests.toFixed(1) })})`
        : ''
    lines.push(
      `${t('usage.modelFrontier.requests')}: ${p.requests.toLocaleString()}${activity} · ${t('usage.modelFrontier.actualCost')}: $${(p.actual_cost ?? 0).toFixed(2)}`
    )
  }
  if (props.showAdminDetails && p.last_used_at) {
    lines.push(`${t('usage.modelFrontier.lastUsedAt')}: ${formatDateTime(p.last_used_at)}`)
  }
  if (frontierKeys.value.has(p.key)) lines.push(`★ ${t('usage.modelFrontier.onFrontier')}`)
  return lines
}

const chartOptions = computed(() => {
  const dark = isDark()
  const tickColor = dark ? '#9ca3af' : '#6b7280'
  const gridColor = dark ? 'rgba(75, 85, 99, 0.3)' : 'rgba(229, 231, 235, 0.8)'
  const { minX, maxX, minY, maxY } = axisBounds.value
  const isCost = props.axis === 'cost'
  const yPad = Math.max(2, (maxY - minY) * 0.12)

  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: { duration: 250 },
    layout: { padding: { top: 8, right: 12 } },
    plugins: {
      legend: { display: false },
      tooltip: {
        filter: (item: any) => item.datasetIndex === 1,
        callbacks: {
          title: (items: any[]) => {
            const p = plotted.value[items?.[0]?.dataIndex ?? -1]
            return p ? pointLabel(p) : ''
          },
          label: (ctx: any) => {
            const p = plotted.value[ctx.dataIndex]
            return p ? tooltipLines(p) : ''
          }
        }
      }
    },
    scales: {
      x: isCost
        ? {
            type: minX === 0 ? 'linear' as const : 'logarithmic' as const,
            min: minX / 1.8,
            max: maxX > 0 ? maxX * 1.8 : 1,
            grid: { color: gridColor },
            title: { display: true, text: t(minX === 0 ? 'usage.modelFrontier.costAxisLinear' : 'usage.modelFrontier.costAxis'), color: tickColor, font: { size: 11 } },
            ticks: {
              color: tickColor,
              font: { size: 10 },
              autoSkip: true,
              maxRotation: 0,
              callback: (value: number | string) => {
                const v = Number(value)
                if (minX === 0) return formatCost(v)
                if (!Number.isFinite(v) || v <= 0) return ''
                const mantissa = Number((v / Math.pow(10, Math.floor(Math.log10(v)))).toFixed(6))
                return [1, 2, 5].includes(mantissa) ? `$${Number(v.toPrecision(2))}` : ''
              }
            }
          }
        : {
            type: 'linear' as const,
            min: 0,
            suggestedMax: maxX * 1.15,
            grid: { color: gridColor },
            title: { display: true, text: t('usage.modelFrontier.speedAxis', { n: props.recentSampleLimit }), color: tickColor, font: { size: 11 } },
            ticks: { color: tickColor, font: { size: 10 }, maxTicksLimit: 8 }
          },
      y: {
        type: 'linear' as const,
        suggestedMin: Math.max(0, Math.floor(minY - yPad)),
        suggestedMax: Math.ceil(maxY + yPad),
        grid: { color: gridColor },
        title: { display: true, text: t('usage.modelFrontier.intelligenceAxis'), color: tickColor, font: { size: 11 } },
        ticks: { color: tickColor, font: { size: 10 } }
      }
    }
  }
})

// 在点旁标注模型名：前沿点始终标注；点少时全部标注；做简单的矩形碰撞规避，避免文字叠成一团。
const labelPlugin: Plugin<'scatter'> = {
  id: 'modelFrontierLabels',
  afterDatasetsDraw(chart: Chart<'scatter'>) {
    const meta = chart.getDatasetMeta(1)
    if (!meta?.data?.length) return
    const ctx = chart.ctx
    const area = chart.chartArea
    const dark = isDark()
    const labelAll = plotted.value.length <= MAX_LABELS_ALL_POINTS
    const placed: Array<{ x1: number; y1: number; x2: number; y2: number }> = []
    const overlaps = (r: { x1: number; y1: number; x2: number; y2: number }) =>
      placed.some((o) => r.x1 < o.x2 && r.x2 > o.x1 && r.y1 < o.y2 && r.y2 > o.y1)
    // 所有点先作为障碍物，避免文字压住其他点。
    for (const raw of meta.data) {
      const el = raw as unknown as { x: number; y: number }
      placed.push({ x1: el.x - 6, y1: el.y - 6, x2: el.x + 6, y2: el.y + 6 })
    }

    // 前沿点优先占位
    const order = plotted.value
      .map((p, i) => ({ p, i, frontier: frontierKeys.value.has(p.key) }))
      .sort((a, b) => Number(b.frontier) - Number(a.frontier))

    ctx.save()
    ctx.font = '11px ui-sans-serif, system-ui, -apple-system, sans-serif'
    ctx.textBaseline = 'middle'
    for (const { p, i, frontier: onFrontier } of order) {
      if (!onFrontier && !labelAll) continue
      const el = meta.data[i] as unknown as { x: number; y: number } | undefined
      if (!el) continue
      const text = pointLabel(p)
      const width = ctx.measureText(text).width
      const height = 12
      const candidates = [
        { x: el.x + 9, y: el.y - 9, align: 'left' as LabelAlign },
        { x: el.x - 9, y: el.y - 9, align: 'right' as LabelAlign },
        { x: el.x + 9, y: el.y + 10, align: 'left' as LabelAlign },
        { x: el.x - 9, y: el.y + 10, align: 'right' as LabelAlign },
        { x: el.x, y: el.y - 16, align: 'center' as LabelAlign },
        { x: el.x, y: el.y + 17, align: 'center' as LabelAlign }
      ]
      for (const c of candidates) {
        const x1 = c.align === 'left' ? c.x : c.align === 'right' ? c.x - width : c.x - width / 2
        const rect = { x1, y1: c.y - height / 2, x2: x1 + width, y2: c.y + height / 2 }
        if (rect.x1 < area.left || rect.x2 > area.right || rect.y1 < area.top || rect.y2 > area.bottom) continue
        if (overlaps(rect)) continue
        placed.push(rect)
        ctx.textAlign = c.align
        ctx.fillStyle = onFrontier ? (dark ? '#e5e7eb' : '#111827') : dark ? '#9ca3af' : '#6b7280'
        ctx.fillText(text, c.x, c.y)
        break
      }
    }
    ctx.restore()
  }
}
</script>
