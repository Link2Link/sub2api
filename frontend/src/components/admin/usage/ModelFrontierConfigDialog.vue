<template>
  <BaseDialog :show="show" :title="t('usage.modelFrontier.config.title')" width="wide" @close="emit('close')">
    <div class="space-y-5" data-testid="model-frontier-config-dialog">
      <div v-if="loading" class="py-8 text-center text-sm text-gray-500 dark:text-gray-400">
        {{ t('common.loading') }}
      </div>
      <template v-else>
        <!-- 数据源状态 -->
        <div class="rounded-xl border border-gray-200 p-4 text-xs dark:border-dark-700">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-sm font-semibold text-gray-800 dark:text-gray-100">Artificial Analysis</span>
            <span
              class="rounded-full px-2 py-0.5 font-medium"
              :class="view?.api_key_configured
                ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300'
                : 'bg-gray-100 text-gray-500 dark:bg-dark-700 dark:text-gray-400'"
            >
              {{ view?.api_key_configured ? t('usage.modelFrontier.config.keyConfigured') : t('usage.modelFrontier.config.keyMissing') }}
            </span>
          </div>
          <dl class="mt-3 grid grid-cols-2 gap-x-4 gap-y-1.5 text-gray-600 dark:text-gray-300 sm:grid-cols-4">
            <div>
              <dt class="text-gray-400">{{ t('usage.modelFrontier.config.modelCount') }}</dt>
              <dd class="font-medium">{{ view?.source.model_count ?? 0 }}</dd>
            </div>
            <div>
              <dt class="text-gray-400">{{ t('usage.modelFrontier.config.indexVersion') }}</dt>
              <dd class="font-medium">{{ view?.source.intelligence_index_version || '—' }}</dd>
            </div>
            <div>
              <dt class="text-gray-400">{{ t('usage.modelFrontier.config.fetchedAt') }}</dt>
              <dd class="font-medium">{{ view?.source.fetched_at ? formatDateTime(view.source.fetched_at) : '—' }}</dd>
            </div>
            <div>
              <dt class="text-gray-400">{{ t('usage.modelFrontier.config.lastAttempt') }}</dt>
              <dd class="font-medium">{{ view?.source.last_attempt_at ? formatDateTime(view.source.last_attempt_at) : '—' }}</dd>
            </div>
          </dl>
          <p v-if="view?.source.last_error" class="mt-3 rounded-lg bg-rose-50 px-3 py-2 text-rose-700 dark:bg-rose-500/10 dark:text-rose-200">
            {{ view.source.last_error }}
          </p>
          <p class="mt-3 text-gray-500 dark:text-gray-400">{{ t('usage.modelFrontier.config.sourceHint') }}</p>
        </div>

        <!-- API Key -->
        <div>
          <label class="input-label" for="model-frontier-api-key">{{ t('usage.modelFrontier.config.apiKey') }}</label>
          <div class="mt-1 flex gap-2">
            <input
              id="model-frontier-api-key"
              v-model="apiKey"
              type="password"
              autocomplete="off"
              class="input flex-1"
              :placeholder="view?.api_key_configured ? t('usage.modelFrontier.config.apiKeyKeep') : t('usage.modelFrontier.config.apiKeyPlaceholder')"
            />
            <button
              v-if="view?.api_key_configured"
              type="button"
              class="btn btn-secondary"
              :disabled="saving"
              @click="clearKey"
            >
              {{ t('usage.modelFrontier.config.clearKey') }}
            </button>
          </div>
          <p class="input-hint mt-1.5">
            {{ t('usage.modelFrontier.config.apiKeyHint') }}
            <a
              href="https://artificialanalysis.ai/data-api"
              target="_blank"
              rel="noopener noreferrer"
              class="text-primary-600 hover:underline dark:text-primary-400"
            >artificialanalysis.ai/data-api</a>
          </p>
        </div>

        <!-- 别名规则 -->
        <div>
          <label class="input-label" for="model-frontier-aliases">{{ t('usage.modelFrontier.config.aliases') }}</label>
          <textarea
            id="model-frontier-aliases"
            v-model="aliases"
            rows="8"
            spellcheck="false"
            class="input mt-1 w-full resize-y font-mono text-xs"
            :placeholder="aliasPlaceholder"
          ></textarea>
          <ul class="input-hint mt-1.5 list-disc space-y-0.5 pl-4">
            <li>{{ t('usage.modelFrontier.config.aliasHintFormat') }}</li>
            <li>{{ t('usage.modelFrontier.config.aliasHintTarget') }}</li>
            <li>{{ t('usage.modelFrontier.config.aliasHintEffort') }}</li>
          </ul>
          <p v-if="view?.alias_errors?.length" class="input-error-text mt-1.5">{{ view.alias_errors.join('; ') }}</p>
        </div>

        <div v-if="unmatched.length">
          <p class="text-xs font-medium text-gray-600 dark:text-gray-300">
            {{ t('usage.modelFrontier.config.unmatchedPick') }}
          </p>
          <div class="mt-2 flex max-h-32 flex-wrap gap-1.5 overflow-y-auto">
            <button
              v-for="item in unmatched.slice(0, 60)"
              :key="`${item.model}@${item.reasoning_effort}`"
              type="button"
              class="rounded-md bg-gray-100 px-2 py-0.5 font-mono text-[11px] text-gray-600 hover:bg-primary-50 hover:text-primary-700 dark:bg-dark-700 dark:text-gray-300 dark:hover:bg-primary-500/10"
              @click="appendAlias(item.model)"
            >
              {{ item.model }}<span v-if="item.reasoning_effort" class="text-gray-400">@{{ item.reasoning_effort }}</span>
            </button>
          </div>
        </div>
      </template>
    </div>

    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-between gap-2">
        <button
          type="button"
          class="btn btn-secondary"
          :disabled="refreshing || saving || !view?.api_key_configured"
          @click="refreshNow"
        >
          <Icon name="refresh" size="sm" :class="refreshing ? 'animate-spin' : ''" />
          {{ t('usage.modelFrontier.config.refreshNow') }}
        </button>
        <div class="flex gap-2">
          <button type="button" class="btn btn-secondary" @click="emit('close')">{{ t('common.cancel') }}</button>
          <button type="button" class="btn btn-primary" :disabled="saving || refreshing" @click="save">
            {{ saving ? t('common.saving') : t('common.save') }}
          </button>
        </div>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'
import {
  getModelFrontierConfig,
  refreshModelFrontierSource,
  updateModelFrontierConfig,
  type ModelFrontierConfigView
} from '@/api/admin/usage'
import type { ModelFrontierUnmatched } from '@/api/usage'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'

const props = withDefaults(defineProps<{ show: boolean; unmatched?: ModelFrontierUnmatched[] }>(), {
  unmatched: () => []
})
const emit = defineEmits<{ close: []; saved: [] }>()

const { t } = useI18n()
const appStore = useAppStore()

const view = ref<ModelFrontierConfigView | null>(null)
const apiKey = ref('')
const aliases = ref('')
const loading = ref(false)
const saving = ref(false)
const refreshing = ref(false)

const aliasPlaceholder = [
  '# model[@effort] => AA slug / AA name / score / -',
  'deepseek-reasoner => DeepSeek V4 Flash',
  'gpt-5.1-codex-mini@high => gpt-5-1-codex-mini',
  'my-private-model => 55',
  'embedding-* => -'
].join('\n')

const applyView = (next: ModelFrontierConfigView) => {
  view.value = next
  aliases.value = next.aliases ?? ''
  apiKey.value = ''
}

const loadConfig = async () => {
  loading.value = true
  try {
    applyView(await getModelFrontierConfig())
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('usage.modelFrontier.config.loadFailed')))
  } finally {
    loading.value = false
  }
}

watch(
  () => props.show,
  (visible) => {
    if (visible) void loadConfig()
  },
  { immediate: true }
)

const appendAlias = (model: string) => {
  const line = `${model} => `
  const current = aliases.value.replace(/\s+$/, '')
  aliases.value = current ? `${current}\n${line}` : line
}

const save = async () => {
  saving.value = true
  try {
    const next = await updateModelFrontierConfig({
      api_key: apiKey.value.trim() || undefined,
      aliases: aliases.value
    })
    applyView(next)
    if (next.source.last_error) {
      appStore.showWarning(t('usage.modelFrontier.config.savedWithFetchError'))
    } else {
      appStore.showSuccess(t('usage.modelFrontier.config.saved'))
    }
    emit('saved')
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('usage.modelFrontier.config.saveFailed')))
  } finally {
    saving.value = false
  }
}

const clearKey = async () => {
  saving.value = true
  try {
    applyView(await updateModelFrontierConfig({ clear_api_key: true }))
    appStore.showSuccess(t('usage.modelFrontier.config.keyCleared'))
    emit('saved')
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('usage.modelFrontier.config.saveFailed')))
  } finally {
    saving.value = false
  }
}

const refreshNow = async () => {
  refreshing.value = true
  try {
    const next = await refreshModelFrontierSource()
    view.value = next
    appStore.showSuccess(t('usage.modelFrontier.config.refreshed', { n: next.source.model_count }))
    emit('saved')
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('usage.modelFrontier.config.refreshFailed')))
    // 只刷新状态区，保留未保存的别名编辑。
    try {
      view.value = await getModelFrontierConfig()
    } catch {
      // ignore
    }
  } finally {
    refreshing.value = false
  }
}
</script>
