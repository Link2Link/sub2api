<template>
  <div class="card" data-testid="upstream-sub2api-sites-settings">
    <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
      <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
        {{ t('admin.settings.upstreamSub2APISites.title') }}
      </h2>
      <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
        {{ t('admin.settings.upstreamSub2APISites.description') }}
      </p>
    </div>

    <div class="space-y-4 p-6">
      <div
        v-if="loading"
        class="flex items-center gap-2 text-sm text-gray-500"
      >
        <div class="h-4 w-4 animate-spin rounded-full border-b-2 border-primary-600"></div>
        {{ t('common.loading') }}
      </div>

      <template v-else>
        <!-- Configured sites list -->
        <div v-if="sites.length > 0" class="divide-y divide-gray-100 rounded-lg border border-gray-200 dark:divide-dark-700 dark:border-dark-600">
          <div
            v-for="site in sites"
            :key="site.origin"
            class="flex flex-wrap items-center justify-between gap-3 px-4 py-3"
            :data-testid="`upstream-site-row-${site.origin}`"
          >
            <div class="min-w-0 space-y-0.5">
              <div class="flex flex-wrap items-center gap-2">
                <span class="font-mono text-sm font-medium text-gray-900 dark:text-white">
                  {{ site.origin }}
                </span>
                <span
                  v-if="site.name"
                  class="rounded bg-gray-100 px-1.5 py-0.5 text-xs text-gray-600 dark:bg-dark-700 dark:text-gray-300"
                >
                  {{ site.name }}
                </span>
              </div>
              <div class="flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
                <span v-if="site.has_admin_api_key" class="font-mono text-emerald-600 dark:text-emerald-400">
                  {{ site.admin_api_key_masked || t('admin.settings.upstreamSub2APISites.keyConfigured') }}
                </span>
                <span v-else class="text-amber-600 dark:text-amber-400">
                  {{ t('admin.settings.upstreamSub2APISites.keyMissing') }}
                </span>
              </div>
            </div>
            <div class="flex items-center gap-2">
              <button
                type="button"
                class="btn btn-secondary btn-sm"
                :disabled="saving"
                @click="startEdit(site)"
              >
                {{ t('common.edit') }}
              </button>
              <button
                type="button"
                class="btn btn-secondary btn-sm text-red-600 hover:text-red-700 dark:text-red-400"
                :disabled="saving"
                :data-testid="`upstream-site-delete-${site.origin}`"
                @click="removeSite(site)"
              >
                {{ t('common.delete') }}
              </button>
            </div>
          </div>
        </div>
        <p v-else class="text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.upstreamSub2APISites.empty') }}
        </p>

        <!-- Add / Edit form -->
        <div class="space-y-3 rounded-lg border border-gray-200 bg-gray-50/70 p-4 dark:border-dark-600 dark:bg-dark-800/50">
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label class="mb-1 block text-xs font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.upstreamSub2APISites.baseUrlLabel') }}
              </label>
              <input
                v-model="form.base_url"
                type="url"
                class="input font-mono text-sm"
                :placeholder="t('admin.settings.upstreamSub2APISites.baseUrlPlaceholder')"
                data-testid="upstream-site-base-url"
              />
            </div>
            <div>
              <label class="mb-1 block text-xs font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.upstreamSub2APISites.nameLabel') }}
              </label>
              <input
                v-model="form.name"
                type="text"
                maxlength="100"
                class="input text-sm"
                :placeholder="t('admin.settings.upstreamSub2APISites.namePlaceholder')"
                data-testid="upstream-site-name"
              />
            </div>
          </div>

          <div>
            <label class="mb-1 block text-xs font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.upstreamSub2APISites.adminKeyLabel') }}
            </label>
            <input
              v-model="form.admin_api_key"
              type="password"
              autocomplete="off"
              class="input font-mono text-sm"
              :placeholder="editingOrigin
                ? t('admin.settings.upstreamSub2APISites.adminKeyEditPlaceholder')
                : t('admin.settings.upstreamSub2APISites.adminKeyPlaceholder')"
              data-testid="upstream-site-admin-key"
              @keydown.enter.prevent="saveSite"
            />
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.upstreamSub2APISites.adminKeyHint') }}
            </p>
          </div>

          <div class="flex items-center justify-end gap-2 pt-1">
            <button
              v-if="editingOrigin"
              type="button"
              class="btn btn-secondary btn-sm"
              :disabled="saving"
              @click="resetForm"
            >
              {{ t('common.cancel') }}
            </button>
            <button
              type="button"
              class="btn btn-primary btn-sm"
              :disabled="saving || !canSubmit"
              data-testid="upstream-site-save"
              @click="saveSite"
            >
              {{ saving
                ? t('common.saving')
                : editingOrigin
                  ? t('admin.settings.upstreamSub2APISites.updateSite')
                  : t('admin.settings.upstreamSub2APISites.addSite') }}
            </button>
          </div>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import { useAppStore } from '@/stores'
import type { UpstreamSub2APISiteConfigView } from '@/types'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(true)
const saving = ref(false)
const sites = ref<UpstreamSub2APISiteConfigView[]>([])
const editingOrigin = ref('')

const form = reactive({
  base_url: '',
  name: '',
  admin_api_key: ''
})

const canSubmit = computed(() => {
  if (!form.base_url.trim()) return false
  if (!editingOrigin.value && !form.admin_api_key.trim()) return false
  return true
})

const resetForm = () => {
  editingOrigin.value = ''
  form.base_url = ''
  form.name = ''
  form.admin_api_key = ''
}

const startEdit = (site: UpstreamSub2APISiteConfigView) => {
  editingOrigin.value = site.origin
  form.base_url = site.origin
  form.name = site.name ?? ''
  form.admin_api_key = ''
}

const loadSites = async () => {
  loading.value = true
  try {
    if (typeof adminAPI.accounts?.listUpstreamSub2APISites === 'function') {
      sites.value = await adminAPI.accounts.listUpstreamSub2APISites()
    }
  } catch {
    sites.value = []
  } finally {
    loading.value = false
  }
}

const saveSite = async () => {
  if (saving.value || !canSubmit.value) return
  saving.value = true
  try {
    const saved = await adminAPI.accounts.upsertUpstreamSub2APISite({
      base_url: form.base_url.trim(),
      name: form.name.trim() || undefined,
      admin_api_key: form.admin_api_key.trim() || undefined
    })
    const idx = sites.value.findIndex((s) => s.origin === saved.origin)
    if (idx >= 0) {
      sites.value = sites.value.map((s) => (s.origin === saved.origin ? saved : s))
    } else {
      sites.value = [...sites.value, saved].sort((a, b) => a.origin.localeCompare(b.origin))
    }
    resetForm()
    appStore.showSuccess(t('admin.settings.upstreamSub2APISites.saved'))
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.upstreamSub2APISites.saveFailed'))
    )
  } finally {
    saving.value = false
  }
}

const removeSite = async (site: UpstreamSub2APISiteConfigView) => {
  if (saving.value) return
  saving.value = true
  try {
    await adminAPI.accounts.deleteUpstreamSub2APISite(site.origin)
    sites.value = sites.value.filter((s) => s.origin !== site.origin)
    if (editingOrigin.value === site.origin) resetForm()
    appStore.showSuccess(t('admin.settings.upstreamSub2APISites.deleted'))
  } catch (error) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.upstreamSub2APISites.deleteFailed'))
    )
  } finally {
    saving.value = false
  }
}

onMounted(() => {
  void loadSites()
})
</script>
