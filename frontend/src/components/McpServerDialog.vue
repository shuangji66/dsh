<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from '@/composables/useI18n'
import { useBodyScrollLock } from '@/composables/useBodyScrollLock'
import { useDialogA11y } from '@/composables/useDialogA11y'
import DialogCloseButton from '@/components/DialogCloseButton.vue'
import type { McpKVInput, McpSavePayload, McpServer } from '@/serverapi'

// MCP 服务器新增 / 编辑弹窗。
// 只编辑基本字段（transport / command / args / env / cwd / url / headers）；
// 已有条目的 oauth 等字段由后端原样保留，OAuth 授权交给 dsh 的 Connectors 页面。
const props = defineProps<{
  visible: boolean
  revision: string
  server: McpServer | null
  busy?: boolean
  error?: string
}>()

const emit = defineEmits<{
  (e: 'update:visible', v: boolean): void
  (e: 'save', payload: McpSavePayload): void
}>()

const { t } = useI18n()
const open = ref(props.visible)
const localError = ref('')

interface KVRow {
  key: string
  value: string
  secret: boolean
  ref?: string
  configured?: boolean
}

const name = ref('')
const transport = ref<'stdio' | 'streamable-http'>('stdio')
const command = ref('')
const argsText = ref('')
const cwd = ref('')
const url = ref('')
const envRows = ref<KVRow[]>([])
const headersRows = ref<KVRow[]>([])

const NAME_RE = /^[A-Za-z0-9_-]{1,32}$/

function rowsFromServer(list?: { key: string; value?: string; secret?: boolean; ref?: string; configured?: boolean }[]): KVRow[] {
  if (!list || list.length === 0) return []
  return list.map((r) => ({
    key: r.key,
    value: r.secret ? '' : (r.value || ''),
    secret: !!r.secret,
    ref: r.ref,
    configured: !!r.configured
  }))
}

function reset() {
  const s = props.server
  localError.value = ''
  if (s) {
    name.value = s.name
    transport.value = s.transport === 'streamable-http' ? 'streamable-http' : 'stdio'
    command.value = s.command || ''
    argsText.value = (s.args || []).join('\n')
    cwd.value = s.cwd || ''
    url.value = s.url || ''
    envRows.value = rowsFromServer(s.env)
    headersRows.value = rowsFromServer(s.headers)
  } else {
    name.value = ''
    transport.value = 'stdio'
    command.value = ''
    argsText.value = ''
    cwd.value = ''
    url.value = ''
    envRows.value = []
    headersRows.value = []
  }
}

watch(
  () => props.visible,
  (v) => {
    open.value = v
    if (v) reset()
  }
)
watch(
  () => props.server,
  () => {
    if (open.value) reset()
  }
)

useBodyScrollLock(() => open.value)

const panel = ref<HTMLElement | null>(null)
useDialogA11y(() => open.value, panel, {
  onClose: () => {
    if (!props.busy) close()
  }
})

function close() {
  if (props.busy) return
  open.value = false
  emit('update:visible', false)
}

function addRow(rows: KVRow[]) {
  rows.push({ key: '', value: '', secret: false })
}

function removeRow(rows: KVRow[], index: number) {
  rows.splice(index, 1)
}

// 切换「密钥」勾选：取消勾选时丢掉旧引用（后端按明文行处理，旧 ref 已不适用）；
// 勾上时也不沿用旧 ref —— 让后端按「新密钥」重新生成引用名。
function toggleSecret(row: KVRow, on: boolean) {
  row.secret = on
  if (!on) {
    row.ref = undefined
    row.configured = false
  }
}

function collectRows(rows: KVRow[]): McpKVInput[] | null {
  const out: McpKVInput[] = []
  for (const row of rows) {
    const key = row.key.trim()
    if (!key) {
      if (row.value.trim() === '' && !row.secret && !row.ref) continue
      localError.value = t('err_mcp_field_missing')
      return null
    }
    // 取消勾选 secret 时不要把旧 ref 带过去：后端按「明文行」处理（secret=false 的行
    // 直接写 value），带 ref 只会让它们错位；同时把旧 ref 丢掉，下次再勾选会重新生成。
    if (!row.secret) {
      row.ref = undefined
      row.configured = false
    }
    out.push({
      key,
      value: row.value,
      secret: row.secret,
      ref: row.secret ? row.ref : undefined
    })
  }
  return out
}

function submit() {
  if (props.busy) return
  localError.value = ''
  if (!props.server) {
    if (!NAME_RE.test(name.value.trim())) {
      localError.value = t('err_mcp_name_invalid')
      return
    }
  }
  const payload: McpSavePayload = {
    revision: props.revision,
    id: props.server?.id,
    name: props.server ? props.server.name : name.value.trim(),
    transport: transport.value
  }
  if (transport.value === 'stdio') {
    if (command.value.trim() === '') {
      localError.value = t('err_mcp_command_required')
      return
    }
    const env = collectRows(envRows.value)
    if (env === null) return
    payload.command = command.value.trim()
    payload.args = argsText.value.split('\n').map((a) => a.trim()).filter((a) => a !== '')
    payload.env = env
    payload.cwd = cwd.value.trim()
  } else {
    const rawURL = url.value.trim()
    if (!/^https?:\/\//i.test(rawURL)) {
      localError.value = t('err_mcp_url_invalid')
      return
    }
    const headers = collectRows(headersRows.value)
    if (headers === null) return
    payload.url = rawURL
    payload.headers = headers
  }
  emit('save', payload)
}
</script>

<template>
  <Teleport to="body">
    <Transition
      enter-active-class="transition duration-200 ease-out"
      enter-from-class="opacity-0"
      enter-to-class="opacity-100"
      leave-active-class="transition duration-150 ease-in"
      leave-from-class="opacity-100"
      leave-to-class="opacity-0"
    >
      <div v-if="open" class="fixed inset-0 z-50 flex items-center justify-center p-4 backdrop-blur-sm">
        <div class="g-modal-mask" @click="close"></div>
        <div
          ref="panel"
          tabindex="-1"
          role="dialog"
          aria-modal="true"
          :aria-label="props.server ? t('mcp_edit_title') : t('mcp_add_title')"
          class="relative w-full max-w-xl max-h-[90dvh] flex flex-col bg-white dark:bg-[#16161B] border border-[#E8E8EC] dark:border-[#2A2A32] rounded-xl shadow-card p-6 outline-none"
        >
          <DialogCloseButton :label="t('dialog_close')" :disabled="props.busy" @close="close" />
          <h3 class="g-dialog-title mb-4">{{ props.server ? t('mcp_edit_title') : t('mcp_add_title') }}</h3>

          <!-- 滚动条贴弹窗右边缘：面板的 p-6 让滚动容器整体内缩了 24px，
               用 -mr-6 把容器右边拉到面板内边缘（滚动条右对齐），再用 pr-6 保持内容右留白 -->
          <div class="-mr-6 flex-1 min-h-0 overflow-y-auto pr-6">
            <label class="block mb-1 text-sm font-medium text-ink dark:text-white">{{ t('mcp_name') }}</label>
            <input
              v-model="name"
              type="text"
              class="g-input mb-1"
              :disabled="props.busy || !!props.server"
              autocomplete="off"
              spellcheck="false"
              placeholder="github"
              data-autofocus
            />
            <p class="text-xs text-ink-faint dark:text-[#8A8A92] leading-relaxed">{{ t('mcp_name_hint') }}</p>

            <label class="block mt-4 mb-1 text-sm font-medium text-ink dark:text-white">{{ t('mcp_transport') }}</label>
            <select v-model="transport" class="g-input mb-1" :disabled="props.busy">
              <option value="stdio">{{ t('mcp_transport_stdio') }}</option>
              <option value="streamable-http">{{ t('mcp_transport_http') }}</option>
            </select>

            <template v-if="transport === 'stdio'">
              <label class="block mt-4 mb-1 text-sm font-medium text-ink dark:text-white">{{ t('mcp_command') }}</label>
              <input
                v-model="command"
                type="text"
                class="g-input"
                :disabled="props.busy"
                autocomplete="off"
                spellcheck="false"
                placeholder="npx"
              />

              <label class="block mt-3 mb-1 text-sm font-medium text-ink dark:text-white">{{ t('mcp_args') }}</label>
              <textarea
                v-model="argsText"
                class="g-input font-mono text-xs"
                rows="3"
                :disabled="props.busy"
                autocomplete="off"
                spellcheck="false"
                placeholder="-y&#10;@modelcontextprotocol/server-github"
              ></textarea>

              <label class="block mt-3 mb-1 text-sm font-medium text-ink dark:text-white">{{ t('mcp_cwd') }}</label>
              <input
                v-model="cwd"
                type="text"
                class="g-input"
                :disabled="props.busy"
                autocomplete="off"
                spellcheck="false"
              />

              <div class="mt-4 flex items-center justify-between gap-2">
                <label class="text-sm font-medium text-ink dark:text-white">{{ t('mcp_env') }}</label>
                <button
                  type="button"
                  class="g-btn-secondary h-8 px-3 text-xs"
                  :disabled="props.busy"
                  @click="addRow(envRows)"
                >{{ t('mcp_add_row') }}</button>
              </div>
              <p class="mt-1 text-xs text-ink-faint dark:text-[#8A8A92] leading-relaxed">{{ t('mcp_secret_hint') }}</p>
              <div v-if="envRows.length > 0" class="mt-2 flex flex-col gap-2">
                <div v-for="(row, i) in envRows" :key="i" class="rounded-lg border border-line dark:border-[#2A2A32] p-2">
                  <div class="flex flex-wrap items-center gap-2">
                    <input
                      v-model="row.key"
                      type="text"
                      class="g-input h-8 py-0 px-2 text-xs font-mono flex-1 min-w-24"
                      :disabled="props.busy"
                      autocomplete="off"
                      spellcheck="false"
                      :placeholder="t('mcp_key')"
                    />
                    <input
                      v-model="row.value"
                      :type="row.secret ? 'password' : 'text'"
                      class="g-input h-8 py-0 px-2 text-xs font-mono flex-[2] min-w-32"
                      :disabled="props.busy"
                      autocomplete="off"
                      spellcheck="false"
                      :placeholder="row.secret && row.ref && row.configured ? t('mcp_secret_keep') : t('mcp_value')"
                    />
                    <label class="flex items-center gap-1 text-xs text-ink-soft dark:text-[#A6A6AD] select-none">
                      <input
                        :checked="row.secret"
                        type="checkbox"
                        :disabled="props.busy"
                        @change="toggleSecret(row, ($event.target as HTMLInputElement).checked)"
                      />
                      {{ t('mcp_secret') }}
                    </label>
                    <button
                      type="button"
                      class="g-btn-ghost h-8 px-2 text-xs"
                      :disabled="props.busy"
                      @click="removeRow(envRows, i)"
                    >{{ t('mcp_remove_row') }}</button>
                  </div>
                  <p v-if="row.secret && row.ref" class="mt-1 text-xs text-ink-faint dark:text-[#8A8A92] font-mono break-all select-text">
                    {{ row.ref }}
                  </p>
                </div>
              </div>
            </template>

            <template v-else>
              <label class="block mt-4 mb-1 text-sm font-medium text-ink dark:text-white">{{ t('mcp_url') }}</label>
              <input
                v-model="url"
                type="text"
                class="g-input font-mono text-xs"
                :disabled="props.busy"
                autocomplete="off"
                spellcheck="false"
                placeholder="https://mcp.example.com/mcp"
              />

              <div class="mt-4 flex items-center justify-between gap-2">
                <label class="text-sm font-medium text-ink dark:text-white">{{ t('mcp_headers') }}</label>
                <button
                  type="button"
                  class="g-btn-secondary h-8 px-3 text-xs"
                  :disabled="props.busy"
                  @click="addRow(headersRows)"
                >{{ t('mcp_add_row') }}</button>
              </div>
              <p class="mt-1 text-xs text-ink-faint dark:text-[#8A8A92] leading-relaxed">{{ t('mcp_secret_hint') }}</p>
              <div v-if="headersRows.length > 0" class="mt-2 flex flex-col gap-2">
                <div v-for="(row, i) in headersRows" :key="i" class="rounded-lg border border-line dark:border-[#2A2A32] p-2">
                  <div class="flex flex-wrap items-center gap-2">
                    <input
                      v-model="row.key"
                      type="text"
                      class="g-input h-8 py-0 px-2 text-xs font-mono flex-1 min-w-24"
                      :disabled="props.busy"
                      autocomplete="off"
                      spellcheck="false"
                      :placeholder="t('mcp_key')"
                    />
                    <input
                      v-model="row.value"
                      :type="row.secret ? 'password' : 'text'"
                      class="g-input h-8 py-0 px-2 text-xs font-mono flex-[2] min-w-32"
                      :disabled="props.busy"
                      autocomplete="off"
                      spellcheck="false"
                      :placeholder="row.secret && row.ref && row.configured ? t('mcp_secret_keep') : t('mcp_value')"
                    />
                    <label class="flex items-center gap-1 text-xs text-ink-soft dark:text-[#A6A6AD] select-none">
                      <input
                        :checked="row.secret"
                        type="checkbox"
                        :disabled="props.busy"
                        @change="toggleSecret(row, ($event.target as HTMLInputElement).checked)"
                      />
                      {{ t('mcp_secret') }}
                    </label>
                    <button
                      type="button"
                      class="g-btn-ghost h-8 px-2 text-xs"
                      :disabled="props.busy"
                      @click="removeRow(headersRows, i)"
                    >{{ t('mcp_remove_row') }}</button>
                  </div>
                  <p v-if="row.secret && row.ref" class="mt-1 text-xs text-ink-faint dark:text-[#8A8A92] font-mono break-all select-text">
                    {{ row.ref }}
                  </p>
                </div>
              </div>
            </template>

            <p
              v-if="props.server?.oauth"
              class="mt-4 rounded-lg px-3 py-2 text-xs bg-black/5 dark:bg-white/5 border border-line dark:border-[#2A2A32] text-ink-soft dark:text-[#A6A6AD] leading-relaxed"
            >{{ t('mcp_oauth_hint') }}</p>
          </div>

          <p v-if="localError || props.error" class="mt-3 text-sm text-danger-ink break-words select-text">
            {{ localError || props.error }}
          </p>

          <div class="g-dialog-actions">
            <button class="g-btn-secondary" :disabled="props.busy" @click="close">{{ t('mcp_cancel') }}</button>
            <button class="g-btn-secondary" :disabled="props.busy" @click="submit">
              {{ props.busy ? t('mcp_saving') : t('mcp_save') }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
