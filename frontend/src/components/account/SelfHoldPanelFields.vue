<template>
  <fieldset class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-600">
    <legend class="px-1 text-sm font-medium">{{ t('admin.accounts.selfHold.panel') }}</legend>
    <label class="block">
      <span class="input-label">{{ t('admin.accounts.selfHold.url') }}</span>
      <input v-model.trim="url" type="url" required class="input" placeholder="https://panel.example.com/usage/" />
    </label>
    <p v-if="url.startsWith('http://')" class="input-hint">{{ t('admin.accounts.selfHold.httpHint') }}</p>
    <div class="grid gap-3 sm:grid-cols-2">
      <label>
        <span class="input-label">{{ t('admin.accounts.selfHold.username') }}</span>
        <input v-model.trim="username" type="text" required class="input" autocomplete="off" />
      </label>
      <label>
        <span class="input-label">{{ t('admin.accounts.selfHold.password') }}</span>
        <input v-model="password" type="password" :required="!hasPassword" class="input" autocomplete="new-password"
          :placeholder="hasPassword ? t('admin.accounts.selfHold.keepPassword') : ''" />
      </label>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'

defineProps<{ hasPassword?: boolean }>()
const url = defineModel<string>('url', { required: true })
const username = defineModel<string>('username', { required: true })
const password = defineModel<string>('password', { required: true })
const { t } = useI18n()
</script>
