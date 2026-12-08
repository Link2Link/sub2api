<template>
  <label class="flex items-center justify-between gap-4">
    <span>
      <span class="input-label mb-0">{{ t('admin.accounts.openai.serviceTier') }}</span>
      <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.openai.serviceTierHint') }}</span>
    </span>
    <select v-model="tier" class="input w-44 shrink-0" data-testid="openai-service-tier">
      <option value="inherit">{{ t('admin.accounts.openai.serviceTierInherit') }}</option>
      <option value="default">{{ t('admin.accounts.openai.serviceTierStandard') }}</option>
      <option value="priority">Fast</option>
      <option value="ultrafast">UltraFast</option>
    </select>
  </label>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { OpenAIServiceTier } from './openaiServiceTier'

const tier = defineModel<OpenAIServiceTier>({ required: true })
const { t } = useI18n()
</script>
