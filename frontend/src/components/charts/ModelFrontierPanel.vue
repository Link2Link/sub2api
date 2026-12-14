<template>
  <section class="space-y-4" data-testid="model-frontier-panel">
    <div class="card p-4">
      <div class="flex flex-wrap items-center gap-3">
        <div class="min-w-0 flex-1">
          <h3 class="flex items-center gap-2 text-sm font-semibold text-gray-900 dark:text-white">
            <Icon name="sparkles" size="sm" class="text-primary-500" />
            {{ t('usage.modelFrontier.title') }}
          </h3>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{
              t('usage.modelFrontier.description', {
                n: sampleLimit,
                minRequests,
                halfLifeDays,
                minDecayed: minDecayedRequests,
                maxIdleDays
              })
            }}
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <div class="inline-flex rounded-lg border border-gray-200 bg-gray-50 p-0.5 dark:border-dark-700 dark:bg-dark-800">
            <button
              v-for="option in windowOptions"
              :key="option.value"
              type="button"
              :data-testid="`model-frontier-window-${option.value}`"
              class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
              :class="currentWindow === option.value
                ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white'
                : 'text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200'"
              @click="selectWindow(option.value)"
            >
              {{ option.label }}
            </button>
          </div>
          <button type="button" class="btn btn-secondary btn-sm" :disabled="loading" @click="load">
            <Icon name="refresh" size="sm" :class="loading ? 'animate-spin' : ''" />
          </button>
          <button
            v-if="admin"
            type="button"
            class="btn btn-secondary btn-sm"
            data-testid="model-frontier-config"
            @click="showConfig = true"
          >
            <Icon name="cog" size="sm" />
            <span class="hidden sm:inline">{{ t('usage.modelFrontier.configButton') }}</span>
          </button>
        </div>
      </div>

      <div
        v-for="(notice, idx) in notices"
        :key="idx"
        class="mt-3 rounded-lg border px-3 py-2 text-xs"
        :class="notice.level === 'error'
          ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-200'
          : 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200'"
        data-testid="model-frontier-notice"
      >
        {{ notice.text }}
      </div>
    </div>

    <div class="grid grid-cols-1 gap-6">
      <ModelFrontierChart
        axis="cost"
        :title="t('usage.modelFrontier.costTitle')"
        :subtitle="data?.cost_mix_percent ? t('usage.modelFrontier.costSubtitle', data.cost_mix_percent) : ''"
        :points="points"
        :loading="loading"
        :empty-text="emptyText('cost')"
        :show-admin-details="admin"
        :recent-sample-limit="sampleLimit"
      />
      <ModelFrontierChart
        axis="speed"
        :title="t('usage.modelFrontier.speedTitle')"
        :subtitle="t('usage.modelFrontier.speedSubtitle', { n: sampleLimit })"
        :points="points"
        :loading="loading"
        :empty-text="emptyText('speed')"
        :show-admin-details="admin"
        :recent-sample-limit="sampleLimit"
      />
    </div>

    <div class="flex flex-wrap items-center justify-between gap-2 px-1 text-[11px] text-gray-400 dark:text-gray-500">
      <span>
        {{ t('usage.modelFrontier.attributionPrefix') }}
        <a
          :href="data?.source.attribution_url || 'https://artificialanalysis.ai/'"
          target="_blank"
          rel="noopener noreferrer"
          class="text-primary-600 hover:underline dark:text-primary-400"
        >Artificial Analysis</a>
        <template v-if="data?.source.intelligence_index_version">
          · Intelligence Index v{{ data.source.intelligence_index_version }}
        </template>
        <template v-if="data?.source.fetched_at">
          · {{ t('usage.modelFrontier.updatedAt', { time: formatDateTime(data.source.fetched_at) }) }}
        </template>
      </span>
      <span v-if="data">
        {{ t('usage.modelFrontier.generatedAt', { time: formatDateTime(data.generated_at) }) }}
      </span>
    </div>

    <details
      v-if="admin && unmatched.length"
      class="card px-4 py-3 text-sm"
      data-testid="model-frontier-unmatched"
    >
      <summary class="cursor-pointer select-none text-xs font-medium text-gray-600 dark:text-gray-300">
        {{ t('usage.modelFrontier.unmatchedTitle', { n: unmatched.length }) }}
      </summary>
      <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('usage.modelFrontier.unmatchedHint') }}</p>
      <div class="mt-2 flex flex-wrap gap-1.5">
        <span
          v-for="item in unmatched.slice(0, 40)"
          :key="`${item.model}@${item.reasoning_effort}`"
          class="inline-flex items-center gap-1 rounded-md bg-gray-100 px-2 py-0.5 font-mono text-[11px] text-gray-600 dark:bg-dark-700 dark:text-gray-300"
          :title="item.reason"
        >
          {{ item.reasoning_effort ? `${item.model}@${item.reasoning_effort}` : item.model }}
          <span class="text-gray-400">×{{ item.requests.toLocaleString() }}</span>
        </span>
      </div>
    </details>

    <ModelFrontierConfigDialog
      v-if="admin"
      :show="showConfig"
      :unmatched="unmatched"
      @close="showConfig = false"
      @saved="onConfigSaved"
    />
  </section>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import ModelFrontierChart from '@/components/charts/ModelFrontierChart.vue'
import { getModelFrontier, type ModelFrontierResponse, type ModelFrontierWindow } from '@/api/usage'
import { adminUsageAPI } from '@/api/admin/usage'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'

const ModelFrontierConfigDialog = defineAsyncComponent(() => import('@/components/admin/usage/ModelFrontierConfigDialog.vue'))

const props = withDefaults(defineProps<{ admin?: boolean }>(), { admin: false })

const { t } = useI18n()

const WINDOW_STORAGE_KEY = 'usage-model-frontier-window'
const readStoredWindow = (): ModelFrontierWindow => {
  try {
    const v = localStorage.getItem(WINDOW_STORAGE_KEY)
    if (v === '1d' || v === '7d' || v === '30d') return v
  } catch {
    // localStorage 不可用时使用默认值
  }
  return '7d'
}

const currentWindow = ref<ModelFrontierWindow>(readStoredWindow())
const data = ref<ModelFrontierResponse | null>(null)
const loading = ref(false)
const loadError = ref('')
const showConfig = ref(false)

const windowOptions = computed(() => [
  { value: '1d' as const, label: t('usage.modelFrontier.windows.1d') },
  { value: '7d' as const, label: t('usage.modelFrontier.windows.7d') },
  { value: '30d' as const, label: t('usage.modelFrontier.windows.30d') }
])

const points = computed(() => data.value?.points ?? [])
const unmatched = computed(() => data.value?.unmatched ?? [])
const sampleLimit = computed(() => data.value?.recent_sample_limit ?? 50)
const minRequests = computed(() => data.value?.min_requests ?? 50)
const minTpsSamples = computed(() => data.value?.min_tps_samples ?? 5)
const halfLifeDays = computed(() => Number(((data.value?.decay_half_life_hours ?? 72) / 24).toFixed(1)))
const minDecayedRequests = computed(() => data.value?.min_decayed_requests ?? 25)
const maxIdleDays = computed(() => data.value?.max_idle_days ?? 7)

const hasScoreSource = computed(() => {
  const source = data.value?.source
  return Boolean(source && (source.model_count > 0 || points.value.some((p) => p.score_source === 'manual')))
})

type Notice = { level: 'warn' | 'error'; text: string }
const notices = computed<Notice[]>(() => {
  const list: Notice[] = []
  if (loadError.value) {
    list.push({ level: 'error', text: loadError.value })
    return list
  }
  const d = data.value
  if (!d) return list
  if (!hasScoreSource.value) {
    list.push({
      level: 'warn',
      text: props.admin ? t('usage.modelFrontier.notConfiguredAdmin') : t('usage.modelFrontier.notConfiguredUser')
    })
  }
  if (props.admin && d.source.last_error) {
    list.push({ level: 'warn', text: t('usage.modelFrontier.lastFetchFailed', { error: d.source.last_error }) })
  }
  if (props.admin && d.alias_errors?.length) {
    list.push({ level: 'warn', text: t('usage.modelFrontier.aliasErrors', { errors: d.alias_errors.join('; ') }) })
  }
  return list
})

const emptyText = (axis: 'cost' | 'speed') => {
  if (loadError.value) return t('usage.modelFrontier.loadFailed')
  if (data.value && !hasScoreSource.value) return t('usage.modelFrontier.noScores')
  if (axis === 'cost') {
    return t('usage.modelFrontier.noCostData', {
      minRequests: minRequests.value,
      maxIdleDays: maxIdleDays.value
    })
  }
  return t('usage.modelFrontier.noSpeedData', {
    minRequests: minRequests.value,
    n: minTpsSamples.value,
    maxIdleDays: maxIdleDays.value
  })
}

let controller: AbortController | null = null
let seq = 0

const load = async () => {
  controller?.abort()
  const current = new AbortController()
  controller = current
  const mySeq = ++seq
  loading.value = true
  loadError.value = ''
  try {
    const resp = props.admin
      ? await adminUsageAPI.getModelFrontier(currentWindow.value, { signal: current.signal })
      : await getModelFrontier(currentWindow.value, { signal: current.signal })
    if (mySeq !== seq) return
    data.value = resp
  } catch (error: any) {
    if (mySeq !== seq || error?.name === 'AbortError' || error?.code === 'ERR_CANCELED') return
    data.value = null
    loadError.value = extractApiErrorMessage(error, t('usage.modelFrontier.loadFailed'))
  } finally {
    if (mySeq === seq) loading.value = false
  }
}

const selectWindow = (value: ModelFrontierWindow) => {
  if (value === currentWindow.value) return
  currentWindow.value = value
  try {
    localStorage.setItem(WINDOW_STORAGE_KEY, value)
  } catch {
    // ignore
  }
  void load()
}

const onConfigSaved = () => {
  void load()
}

onMounted(() => {
  void load()
})

onUnmounted(() => {
  ++seq
  controller?.abort()
})

defineExpose({ reload: load })
</script>
