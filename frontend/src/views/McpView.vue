<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useToastStore } from '@/stores/toast'
import { uiErrText, useI18n, type I18nKey } from '@/composables/useI18n'
import { api, type McpListResponse, type McpSavePayload, type McpServer } from '@/serverapi'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import PageHeader from '@/components/PageHeader.vue'
import McpServerDialog from '@/components/McpServerDialog.vue'
import { icons } from '@/utils/icons'

const toast = useToastStore()
const { t } = useI18n()

const loading = ref(false)
const available = ref(true)
const connectorsEnabled = ref(true)
const revision = ref('')
const servers = ref<McpServer[]>([])
const loadError = ref('')
const togglingId = ref('')

function apply(r: McpListResponse) {
  available.value = r.available
  connectorsEnabled.value = r.connectorsEnabled !== false
  revision.value = r.revision || ''
  servers.value = r.servers || []
}

function errCode(e: unknown): string {
  return (e as { code?: string } | null)?.code || ''
}

async function load(showError = false): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    apply(await api.mcpList())
  } catch (e) {
    loadError.value = uiErrText(e, t('mcp_load_failed'))
    if (showError) toast.show(loadError.value, 'error', 6000)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
})

const ORIGIN_KEYS: Record<string, I18nKey> = {
  profile: 'mcp_origin_profile',
  home: 'mcp_origin_home',
  servers: 'mcp_origin_servers',
  external: 'mcp_origin_external'
}
function originLabel(origin: string): string {
  const k = ORIGIN_KEYS[origin]
  return k ? t(k) : origin
}

function transportLabel(transport: string): string {
  if (transport === 'stdio') return t('mcp_transport_stdio')
  if (transport === 'streamable-http') return t('mcp_transport_http')
  return transport || '—'
}

function summary(s: McpServer): string {
  if (s.transport === 'streamable-http') return s.url || '—'
  const parts = [s.command || '', ...(s.args || [])].filter((x) => x !== '')
  return parts.length > 0 ? parts.join(' ') : '—'
}

function readonlyLabel(s: McpServer): string {
  if (s.unrecognized || s.readonlyReason === 'unrecognized') return t('mcp_readonly_unrecognized')
  switch (s.readonlyReason) {
    case 'home':
      return t('mcp_readonly_home')
    case 'servers':
      return t('mcp_readonly_servers')
    case 'external':
      return t('mcp_readonly_external')
    case 'builtin':
      return t('mcp_readonly_builtin')
    default:
      return ''
  }
}

async function toggleServer(s: McpServer) {
  if (!s.toggleable || togglingId.value) return
  togglingId.value = s.id
  try {
    apply(await api.mcpToggle(s.id, !s.enabled, revision.value))
  } catch (e) {
    toast.show(uiErrText(e, t('mcp_toggle_failed')), 'error', 6000)
    if (errCode(e) === 'err_mcp_conflict') load()
  } finally {
    togglingId.value = ''
  }
}

const dialogVisible = ref(false)
const editingServer = ref<McpServer | null>(null)
const dialogBusy = ref(false)
const dialogError = ref('')

function openAdd() {
  editingServer.value = null
  dialogError.value = ''
  dialogVisible.value = true
}

function openEdit(s: McpServer) {
  if (!s.editable) return
  editingServer.value = s
  dialogError.value = ''
  dialogVisible.value = true
}

async function submitSave(payload: McpSavePayload) {
  dialogBusy.value = true
  dialogError.value = ''
  try {
    apply(await api.mcpSave(payload))
    dialogVisible.value = false
    toast.show(t('mcp_saved'), 'success', 5000)
  } catch (e) {
    dialogError.value = uiErrText(e, t('mcp_save_failed'))
  } finally {
    dialogBusy.value = false
  }
}

const deleteVisible = ref(false)
const deleteTarget = ref<McpServer | null>(null)
const deleting = ref(false)

function askDelete(s: McpServer) {
  if (!s.removable) return
  deleteTarget.value = s
  deleteVisible.value = true
}

async function confirmDelete() {
  const target = deleteTarget.value
  if (!target) return
  deleting.value = true
  try {
    apply(await api.mcpDelete(target.id, revision.value))
    deleteVisible.value = false
    deleteTarget.value = null
    toast.show(t('mcp_deleted'), 'success')
  } catch (e) {
    toast.show(uiErrText(e, t('mcp_delete_failed')), 'error', 6000)
    if (errCode(e) === 'err_mcp_conflict') load()
  } finally {
    deleting.value = false
  }
}

const hasServers = computed(() => servers.value.length > 0)
</script>

<template>
  <div class="px-4 sm:px-8 pt-3 sm:pt-4 pb-6 max-w-6xl mx-auto">
    <PageHeader sticky :title="t('nav_mcp')" :icon="icons.mcp" class="mb-3">
      <button
        class="g-btn-secondary h-8 px-3 text-xs"
        :disabled="loading"
        @click="load(true)"
      >{{ t('mcp_refresh') }}</button>
      <button
        class="g-btn-secondary h-8 px-3 text-xs"
        :disabled="!available || loading || !!loadError"
        @click="openAdd"
      >{{ t('mcp_add') }}</button>
    </PageHeader>

    <div v-if="!available" class="g-card p-5">
      <p class="text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">{{ t('mcp_unavailable') }}</p>
    </div>

    <template v-else>
      <p
        v-if="!connectorsEnabled"
        class="mb-3 rounded-lg px-3 py-2 text-xs bg-black/5 dark:bg-white/5 border border-line dark:border-[#2A2A32] text-ink-soft dark:text-[#A6A6AD] leading-relaxed"
      >{{ t('mcp_connectors_disabled_hint') }}</p>

      <div v-if="loadError" class="g-card p-5">
        <p class="text-sm text-danger-ink break-words select-text">{{ loadError }}</p>
      </div>

      <div v-else-if="loading && !hasServers" class="g-card p-5">
        <p class="text-sm text-ink-soft dark:text-[#A6A6AD]">{{ t('mcp_loading') }}</p>
      </div>

      <div v-else-if="!hasServers" class="g-card p-5">
        <p class="text-sm font-medium text-ink dark:text-white">{{ t('mcp_empty') }}</p>
        <p class="mt-1 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">{{ t('mcp_empty_hint') }}</p>
      </div>

      <section v-else class="g-card p-4 sm:p-5">
        <ul class="flex flex-col gap-3">
          <li
            v-for="s in servers"
            :key="s.id"
            class="rounded-lg border border-line dark:border-[#2A2A32] p-3"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-2 min-w-0">
                <span class="font-mono text-sm font-medium text-ink dark:text-white break-all">{{ s.name }}</span>
                <template v-if="!s.builtin">
                  <span class="text-xs font-medium px-1.5 py-0.5 rounded bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]">
                    {{ originLabel(s.origin) }}
                  </span>
                  <span class="text-xs font-medium px-1.5 py-0.5 rounded bg-brand/10 text-brand">
                    {{ transportLabel(s.transport) }}
                  </span>
                </template>
                <span v-else class="text-xs font-medium px-1.5 py-0.5 rounded bg-brand/10 text-brand">
                  {{ t('mcp_builtin') }}
                </span>
                <span v-if="s.oauth" class="text-xs font-medium px-1.5 py-0.5 rounded bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]">
                  OAuth
                </span>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <button
                  v-if="s.toggleable"
                  type="button"
                  class="inline-flex items-center select-none"
                  :disabled="togglingId === s.id"
                  :aria-label="s.enabled ? t('mcp_disable') : t('mcp_enable')"
                  :title="s.enabled ? t('mcp_disable') : t('mcp_enable')"
                  @click="toggleServer(s)"
                >
                  <span
                    class="inline-block w-9 h-5 rounded-full p-0.5 transition-colors duration-200"
                    :class="s.enabled ? 'bg-brand' : 'bg-[#3A3A44]'"
                  >
                    <span
                      class="block w-4 h-4 rounded-full bg-white shadow transition-transform duration-200"
                      :class="s.enabled ? 'translate-x-4' : 'translate-x-0'"
                    ></span>
                  </span>
                </button>
                <span
                  v-else
                  class="text-xs font-medium px-1.5 py-0.5 rounded"
                  :class="s.enabled
                    ? 'bg-success/10 text-success-ink dark:text-[#34D399]'
                    : 'bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]'"
                >{{ s.enabled ? t('mcp_enabled') : t('mcp_disabled') }}</span>
                <button
                  v-if="s.editable"
                  class="g-btn-secondary h-8 px-3 text-xs"
                  @click="openEdit(s)"
                >{{ t('mcp_edit') }}</button>
                <button
                  v-if="s.removable"
                  class="g-btn-danger h-8 px-3 text-xs"
                  @click="askDelete(s)"
                >{{ t('mcp_delete') }}</button>
              </div>
            </div>

            <p
              v-if="s.builtin"
              class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed"
            >{{ s.name === 'harness-browser' ? t('mcp_builtin_browser_desc') : t('mcp_builtin_runtime_desc') }}</p>
            <p
              v-else
              class="mt-2 font-mono text-xs text-ink-soft dark:text-[#A6A6AD] break-all select-text"
            >{{ summary(s) }}</p>
            <p
              v-if="readonlyLabel(s)"
              class="mt-1.5 text-xs text-ink-faint dark:text-[#8A8A92] leading-relaxed"
            >{{ readonlyLabel(s) }}</p>
            <p
              v-if="s.oauth"
              class="mt-1.5 text-xs text-ink-faint dark:text-[#8A8A92] leading-relaxed"
            >{{ t('mcp_oauth_hint') }}</p>
          </li>
        </ul>
      </section>
    </template>

    <McpServerDialog
      v-model:visible="dialogVisible"
      :revision="revision"
      :server="editingServer"
      :busy="dialogBusy"
      :error="dialogError"
      @save="submitSave"
    />

    <ConfirmDialog
      v-model:visible="deleteVisible"
      :title="t('mcp_delete_confirm_title')"
      :message="t('mcp_delete_confirm_msg', { name: deleteTarget?.name || '' })"
      :confirm-text="t('mcp_delete')"
      :cancel-text="t('mcp_cancel')"
      :confirm-loading="deleting"
      danger
      @confirm="confirmDelete"
    />
  </div>
</template>
