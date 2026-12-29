<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { useRuntimeStore } from '@/stores/runtime'
import { useToastStore } from '@/stores/toast'
import { uiErrText, uiText, useI18n, type I18nKey } from '@/composables/useI18n'
import { api, type CustomRuntimeView, type NodeInstallJob, type OptionalToolStatus } from '@/serverapi'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import PageHeader from '@/components/PageHeader.vue'
import ToolTokenLoginDialog from '@/components/ToolTokenLoginDialog.vue'
import { icons } from '@/utils/icons'

const router = useRouter()
const store = useRuntimeStore()
const { node, browser, tools, auth, loading, checking, busy, toolsBusy, browserBusy } = storeToRefs(store)
const toast = useToastStore()
const { t } = useI18n()
const terminalEnabled = __TERMINAL_ENABLED__

function authFor(tool: string) {
  return auth.value[tool]
}

// gh / glab 终端登录：跳到终端页并自动输入登录命令（见 TerminalView 的 ?cmd= 处理）。
function goLogin(tool: string) {
  const cmd = tool === 'gh' ? 'gh auth login' : 'glab auth login'
  router.replace({ path: '/', query: { view: 'terminal', cmd } }).catch(() => {})
}

// Token 登录弹窗
const tokenLoginVisible = ref(false)
const tokenLoginTool = ref('gh')
const tokenLoginBusy = ref(false)
const tokenLoginError = ref('')

function openTokenLogin(tool: string) {
  tokenLoginTool.value = tool
  tokenLoginError.value = ''
  tokenLoginVisible.value = true
}

async function submitTokenLogin(payload: { token: string; hostname: string }) {
  tokenLoginBusy.value = true
  tokenLoginError.value = ''
  try {
    await store.loginWithToken(tokenLoginTool.value, payload.token, payload.hostname)
    tokenLoginVisible.value = false
    toast.show(t('runtime_login_done'), 'success')
  } catch (e) {
    tokenLoginError.value = uiErrText(e, t('runtime_login_failed'))
  } finally {
    tokenLoginBusy.value = false
  }
}

// 退出登录确认
const logoutVisible = ref(false)
const logoutTarget = ref('')
function askLogout(tool: string) {
  logoutTarget.value = tool
  logoutVisible.value = true
}
async function confirmLogout() {
  const tool = logoutTarget.value
  if (!tool) return
  logoutTarget.value = ''
  try {
    await store.logoutTool(tool, authFor(tool)?.host || '')
    toast.show(t('runtime_logout_done'), 'success')
  } catch (e) {
    toast.show(uiErrText(e, t('runtime_logout_failed')), 'error', 6000)
  }
}

// 运行时页分页：内置托管运行时 / 自定义运行时。
const runtimeTab = ref<'builtin' | 'custom'>('builtin')

// 自定义运行时（模型经内置 MCP runtime_register 注册）：页面只负责查看与删除。
const customRuntimes = ref<CustomRuntimeView[]>([])
const customLoaded = ref(false)
const customDeleteVisible = ref(false)
const customDeleteTarget = ref<CustomRuntimeView | null>(null)
const customDeleting = ref(false)

async function loadCustom(showError = false) {
  try {
    const r = await api.customRuntimes()
    customRuntimes.value = r.custom || []
    customLoaded.value = true
  } catch (e) {
    if (showError) toast.show(uiErrText(e, t('runtime_custom_load_failed')), 'error', 6000)
  }
}

function askDeleteCustom(rt: CustomRuntimeView) {
  customDeleteTarget.value = rt
  customDeleteVisible.value = true
}

async function confirmDeleteCustom() {
  const target = customDeleteTarget.value
  if (!target) return
  customDeleting.value = true
  try {
    const r = await api.deleteCustomRuntime(target.name)
    customRuntimes.value = r.custom || []
    customDeleteVisible.value = false
    customDeleteTarget.value = null
    toast.show(t('runtime_custom_deleted'), 'success')
  } catch (e) {
    toast.show(uiErrText(e, t('runtime_custom_delete_failed')), 'error', 6000)
  } finally {
    customDeleting.value = false
  }
}

const jobRunning = computed(() => node.value?.job?.running === true)
const browserRunning = computed(() => browser.value?.job?.running === true)
const toolsRunning = computed(() => tools.value.some((x) => x.job?.running === true))
const anyJobRunning = computed(() => jobRunning.value || toolsRunning.value || browserRunning.value)
const otherVersions = computed(() => (node.value?.versions || []).filter((v) => !v.active))

const TOOL_NAME_KEYS: Record<string, I18nKey> = {
  gh: 'runtime_tool_gh_name',
  glab: 'runtime_tool_glab_name',
  python: 'runtime_tool_python_name'
}
function toolName(tool: string): string {
  const k = TOOL_NAME_KEYS[tool]
  return k ? t(k) : tool
}

function jobPercent(job?: NodeInstallJob): number {
  if (!job || !job.total || job.total <= 0 || !job.progress) return 0
  return Math.min(100, Math.max(0, Math.round((job.progress / job.total) * 100)))
}

function formatBytes(n?: number): string {
  if (!n || n <= 0) return '—'
  const mb = n / (1024 * 1024)
  if (mb >= 1024) return (mb / 1024).toFixed(2) + ' GB'
  return mb.toFixed(1) + ' MB'
}

// 删除/卸载确认弹窗
const deleteVisible = ref(false)
const deleteTarget = ref('')
function askDelete(version: string) {
  deleteTarget.value = version
  deleteVisible.value = true
}
async function confirmDelete() {
  const v = deleteTarget.value
  if (!v) return
  deleteTarget.value = ''
  await store.removeVersion(v)
}

const toolDeleteVisible = ref(false)
const toolDeleteTarget = ref('')
function askUninstallTool(tool: string) {
  toolDeleteTarget.value = tool
  toolDeleteVisible.value = true
}
async function confirmUninstallTool() {
  const tool = toolDeleteTarget.value
  if (!tool) return
  toolDeleteTarget.value = ''
  await store.deleteTool(tool)
}

// 任务终态只提示一次：打开页面时若已有「已结束」的任务（seq 相同），不重复弹；
// 若打开时任务还在进行（seq 相同但 running=true），它结束时仍要提示。
let lastNotifiedSeq = 0
const toolNotifiedSeq: Record<string, number> = {}
// 初始加载期间 watch 会先于「记录初始 seq」触发，这时不能弹已完成任务的提示；
// 否则每次切回运行时页都会把上一次安装/更新的完成提示重新弹一遍。
let jobNotificationsReady = false
let pollTimer: ReturnType<typeof setInterval> | null = null

function stopPoll() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function syncPoll() {
  if (anyJobRunning.value) {
    if (!pollTimer) {
      pollTimer = setInterval(() => {
        store.load(false)
        store.loadTools(false)
        store.loadBrowser(false)
      }, 1000)
    }
  } else {
    stopPoll()
  }
}

async function appendRestartHint(msg: string): Promise<string> {
  try {
    const st = await api.dshStatus()
    if (st?.running) return msg + ' · ' + t('runtime_restart_needed')
  } catch {
    /* 状态查不到就不追加提示 */
  }
  return msg
}

async function notifyJobResult() {
  if (!jobNotificationsReady) return
  const job = node.value?.job
  if (!job || job.running) return
  const seq = job.seq || 0
  if (seq <= lastNotifiedSeq) return
  lastNotifiedSeq = seq
  if (job.phase === 'done') {
    const version = job.version || ''
    const doneMsg = job.action === 'update'
      ? t('runtime_node_update_done_toast', { version })
      : t('runtime_node_install_done_toast', { version })
    toast.show(await appendRestartHint(doneMsg), 'success', 5000)
  } else if (job.phase === 'error') {
    toast.show(uiText(job.error, job.errorRef, t('runtime_job_failed')), 'error', 6000)
  } else if (job.cancelled) {
    toast.show(t('runtime_job_cancelled'), 'info')
  }
}

async function notifyToolJob(tool: OptionalToolStatus) {
  if (!jobNotificationsReady) return
  const job = tool.job
  if (!job || job.running) return
  const seq = job.seq || 0
  const last = toolNotifiedSeq[tool.tool] ?? 0
  if (seq <= last) return
  toolNotifiedSeq[tool.tool] = seq
  if (job.phase === 'done') {
    const fallback = job.action === 'update'
      ? t('msg_tool_update_done', { tool: toolName(tool.tool), version: tool.version || '' })
      : t('msg_tool_install_done', { tool: toolName(tool.tool), version: tool.version || '' })
    const msg = uiText(job.message, job.messageRef, fallback)
    toast.show(await appendRestartHint(msg), 'success', 5000)
    if (tool.tool === 'gh' || tool.tool === 'glab') store.loadAuth()
  } else if (job.phase === 'error') {
    toast.show(uiText(job.error, job.errorRef, t('runtime_job_failed')), 'error', 6000)
  } else if (job.cancelled) {
    toast.show(t('runtime_job_cancelled'), 'info')
  }
}

// 内置浏览器删除确认
const browserDeleteVisible = ref(false)
function askDeleteBrowser() {
  browserDeleteVisible.value = true
}
async function confirmDeleteBrowser() {
  await store.deleteBrowser()
}

let browserNotifiedSeq = 0
async function notifyBrowserJob() {
  if (!jobNotificationsReady) return
  const job = browser.value?.job
  if (!job || job.running) return
  const seq = job.seq || 0
  if (seq <= browserNotifiedSeq) return
  browserNotifiedSeq = seq
  if (job.phase === 'done') {
    const fallback = t('msg_browser_done', { version: job.version || '' })
    toast.show(uiText(job.message, job.messageRef, fallback), 'success', 5000)
  } else if (job.phase === 'error') {
    toast.show(uiText(job.error, job.errorRef, t('runtime_job_failed')), 'error', 6000)
  } else if (job.cancelled) {
    toast.show(t('runtime_job_cancelled'), 'info')
  }
}

// 顶栏「检查更新」：汇总节点与可选工具的结果，简单 toast 一下。
async function onCheckClick() {
  const [okNode, okTools, okBrowser] = await Promise.all([
    store.check(true),
    store.checkTools(true),
    store.checkBrowser(true)
  ])
  const parts: string[] = []
  const n = node.value
  if (n?.updateAvailable && n.latest) parts.push('Node.js v' + n.latest)
  for (const tool of tools.value) {
    if (tool.updateAvailable && tool.latest) parts.push(`${toolName(tool.tool)} v${tool.latest}`)
  }
  const b = browser.value
  if (b?.updateAvailable && b.latest) parts.push(`${t('runtime_browser_name')} v${b.latest}`)
  if (parts.length > 0) {
    toast.show(t('runtime_updates_found', { list: parts.join(', ') }), 'info', 5000)
    return
  }
  const failed = !okNode || !okTools || !okBrowser || !!node.value?.checkError || !!browser.value?.checkError || tools.value.some((x) => !!x.checkError)
  if (failed) {
    toast.show(t('runtime_check_failed'), 'error', 5000)
    return
  }
  toast.show(t('runtime_up_to_date'), 'success')
}

watch(anyJobRunning, syncPoll)
watch(
  () => node.value?.job,
  () => {
    notifyJobResult()
  },
  { deep: true }
)
watch(
  tools,
  (list) => {
    for (const tool of list) notifyToolJob(tool)
  },
  { deep: true }
)
watch(
  () => browser.value?.job,
  () => {
    notifyBrowserJob()
  },
  { deep: true }
)

onMounted(async () => {
  // 登录态探测要起 gh/glab 子进程，不阻塞任务通知的初始化与轮询。
  void store.loadAuth()
  await Promise.all([store.load(true), store.loadTools(true), store.loadBrowser(true), loadCustom(true)])
  const initial = node.value?.job
  lastNotifiedSeq = initial && !initial.running ? initial.seq || 0 : 0
  const initialBrowser = browser.value?.job
  browserNotifiedSeq = initialBrowser && !initialBrowser.running ? initialBrowser.seq || 0 : 0
  for (const tool of tools.value) {
    const j = tool.job
    toolNotifiedSeq[tool.tool] = j && !j.running ? j.seq || 0 : 0
  }
  jobNotificationsReady = true
  syncPoll()
  // 进页面只读缓存状态，不联网检查更新：Node / gh / glab / Python / Playwright 的
  // 检查都要打镜像源或 GitHub，每次切到运行时页都查一遍既慢又浪费额度。
  // 需要最新版本时由用户点顶栏「检查更新」（onCheckClick）。
})

onBeforeUnmount(stopPoll)
</script>

<template>
  <div class="px-4 sm:px-8 pt-3 sm:pt-4 pb-6 max-w-6xl mx-auto">
    <PageHeader sticky :title="t('nav_runtime')" :icon="icons.runtime" class="mb-3">
      <button
        class="g-btn-secondary h-8 px-3 text-xs"
        :disabled="loading || checking || anyJobRunning"
        @click="store.load(true); store.loadTools(true); store.loadBrowser(true); store.loadAuth(); loadCustom(true)"
      >{{ t('runtime_refresh') }}</button>
      <button
        class="g-btn-secondary h-8 px-3 text-xs"
        :disabled="checking || anyJobRunning"
        @click="onCheckClick()"
      >{{ checking ? t('runtime_checking') : t('runtime_check_updates') }}</button>
    </PageHeader>

    <!-- 分页：内置托管运行时 / 自定义运行时 -->
    <div class="mb-3 flex flex-wrap items-center gap-2" role="tablist">
      <button
        type="button"
        role="tab"
        class="g-chip h-8 px-3.5 transition-colors"
        :class="runtimeTab === 'builtin' ? 'g-chip-active' : 'hover:bg-black/10 dark:hover:bg-white/20'"
        :aria-selected="runtimeTab === 'builtin'"
        @click="runtimeTab = 'builtin'"
      >{{ t('runtime_tab_builtin') }}</button>
      <button
        type="button"
        role="tab"
        class="g-chip h-8 px-3.5 transition-colors"
        :class="runtimeTab === 'custom' ? 'g-chip-active' : 'hover:bg-black/10 dark:hover:bg-white/20'"
        :aria-selected="runtimeTab === 'custom'"
        @click="runtimeTab = 'custom'"
      >
        {{ t('runtime_tab_custom') }}
        <span v-if="customRuntimes.length > 0" class="tabular-nums">{{ customRuntimes.length }}</span>
      </button>
    </div>

    <template v-if="runtimeTab === 'builtin'">
    <p class="mb-3 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">{{ t('runtime_builtin_hint') }}</p>
    <!-- 必选：Node.js -->
    <section class="g-card p-5">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-wrap items-center gap-2 min-w-0">
          <h3 class="font-display text-base font-semibold text-ink dark:text-white">{{ t('runtime_node_name') }}</h3>
          <span class="text-xs font-medium px-1.5 py-0.5 rounded bg-brand/10 text-brand">{{ t('runtime_node_required') }}</span>
          <span
            v-if="node"
            class="text-xs font-medium px-1.5 py-0.5 rounded"
            :class="node.installed
              ? 'bg-success/10 text-success-ink dark:text-[#34D399]'
              : 'bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]'"
          >{{ node.installed ? t('runtime_status_installed') : t('runtime_status_not_installed') }}</span>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button
            v-if="node && !node.installed"
            class="g-btn-primary !h-9 !text-sm"
            :disabled="!node.supported || jobRunning || busy"
            @click="store.install()"
          >{{ t('runtime_install_node') }}</button>
          <button
            v-else-if="node && node.updateAvailable"
            class="g-btn-primary !h-9 !text-sm"
            :disabled="!node.supported || jobRunning || busy"
            @click="store.update()"
          >{{ t('runtime_update_to', { version: node.latest || '' }) }}</button>
        </div>
      </div>

      <div v-if="node && !node.supported" class="mt-3 rounded-lg px-3 py-2 text-xs bg-danger/10 border border-danger/30 text-danger-ink">
        {{ t('err_node_unsupported') }}
      </div>

      <p v-if="node && !node.installed && !jobRunning" class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">
        {{ t('runtime_not_installed_hint') }}
      </p>

      <p v-if="node && node.installed" class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD]">
        <span class="font-mono text-ink dark:text-white">v{{ node.version }}</span>
        <span v-if="node.sizeBytes"> · {{ formatBytes(node.sizeBytes) }}</span>
        <span v-if="node.latest && !node.updateAvailable"> · {{ t('runtime_up_to_date') }}</span>
        <span v-else-if="node.updateAvailable && node.latest" class="text-warning-ink dark:text-[#FBBF24]">
          · {{ t('runtime_update_available') }} v{{ node.latest }}
        </span>
      </p>
      <div v-if="node?.checkError" class="mt-2 text-xs text-danger-ink break-words select-text">{{ uiText(node.checkError, node.checkErrorRef) }}</div>

      <div v-if="node?.job && node.job.running" class="mt-4 rounded-lg border border-line dark:border-[#2A2A32] p-3">
        <div class="flex items-center justify-between gap-3">
          <div class="text-sm text-ink dark:text-white">{{ uiText(node.job.message, node.job.messageRef) }}</div>
          <button
            class="g-btn-danger h-8 px-3 text-xs flex-shrink-0"
            :disabled="busy"
            @click="store.cancel()"
          >{{ t('runtime_cancel') }}</button>
        </div>
        <div class="mt-2 h-1.5 rounded-full bg-black/10 dark:bg-white/10 overflow-hidden">
          <div
            v-if="node.job.total && node.job.total > 0"
            class="h-full rounded-full bg-brand transition-all"
            :style="{ width: jobPercent(node.job) + '%' }"
          ></div>
          <div v-else class="h-full rounded-full bg-brand progress-indeterminate"></div>
        </div>
        <div v-if="node.job.total && node.job.total > 0" class="mt-1 text-xs text-ink-faint dark:text-[#8A8A92] text-right font-mono">
          {{ jobPercent(node.job) }}% · {{ formatBytes(node.job.progress) }} / {{ formatBytes(node.job.total) }}
        </div>
      </div>

      <div
        v-if="node?.job && !node.job.running && (node.job.phase === 'error' || node.job.cancelled)"
        class="mt-4 rounded-lg px-3 py-2 text-xs break-words select-text"
        :class="node.job.phase === 'error'
          ? 'bg-danger/10 dark:bg-[#EF4444]/10 border border-danger/30 dark:border-[#EF4444]/30 text-danger-ink'
          : 'bg-black/5 dark:bg-white/5 border border-line dark:border-[#2A2A32] text-ink-soft dark:text-[#A6A6AD]'"
      >
        <template v-if="node.job.phase === 'error'">{{ uiText(node.job.error, node.job.errorRef, t('runtime_job_failed')) }}</template>
        <template v-else>{{ t('runtime_job_cancelled') }}</template>
      </div>

      <div v-if="otherVersions.length > 0" class="mt-4 pt-3 border-t border-line dark:border-[#2A2A32]">
        <h4 class="text-xs font-medium text-ink-faint dark:text-[#8A8A92] mb-2">{{ t('runtime_other_versions') }}</h4>
        <ul class="flex flex-col gap-2">
          <li
            v-for="v in otherVersions"
            :key="v.version"
            class="flex items-center justify-between gap-3 rounded-lg border border-line dark:border-[#2A2A32] px-3 py-2"
          >
            <div class="flex items-center gap-2 min-w-0">
              <span class="font-mono text-sm text-ink dark:text-white">v{{ v.version }}</span>
              <span class="text-xs text-ink-faint dark:text-[#8A8A92]">{{ formatBytes(v.sizeBytes) }}</span>
            </div>
            <button
              class="g-btn-danger h-8 px-3 text-xs"
              :disabled="jobRunning || busy"
              @click="askDelete(v.version)"
            >{{ t('runtime_delete') }}</button>
          </li>
        </ul>
      </div>
    </section>

    <!-- 可选：内置浏览器 -->
    <section class="g-card p-5 mt-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-wrap items-center gap-2 min-w-0">
          <h3 class="font-display text-base font-semibold text-ink dark:text-white">{{ t('runtime_browser_name') }}</h3>
          <span class="text-xs font-medium px-1.5 py-0.5 rounded bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]">{{ t('runtime_optional') }}</span>
          <span
            v-if="browser"
            class="text-xs font-medium px-1.5 py-0.5 rounded"
            :class="browser.installed
              ? 'bg-success/10 text-success-ink dark:text-[#34D399]'
              : 'bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]'"
          >{{ browser.installed ? t('runtime_status_installed') : t('runtime_status_not_installed') }}</span>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button
            v-if="browser && !browser.installed"
            class="g-btn-primary !h-9 !text-sm"
            :disabled="!browser.supported || browserRunning || browserBusy"
            @click="store.installBrowser()"
          >{{ t('runtime_install_tool') }}</button>
          <button
            v-else-if="browser && browser.updateAvailable"
            class="g-btn-primary !h-9 !text-sm"
            :disabled="!browser.supported || browserRunning || browserBusy"
            @click="store.updateBrowser()"
          >{{ t('runtime_update_to', { version: browser.latest || '' }) }}</button>
          <button
            v-if="browser && browser.installed"
            class="g-btn-danger h-8 px-3 text-xs"
            :disabled="browserRunning || browserBusy"
            @click="askDeleteBrowser()"
          >{{ t('runtime_uninstall') }}</button>
        </div>
      </div>

      <div v-if="browser && !browser.supported" class="mt-3 rounded-lg px-3 py-2 text-xs bg-danger/10 border border-danger/30 text-danger-ink">
        {{ t('runtime_browser_not_supported') }}
      </div>
      <p class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">{{ t('runtime_browser_hint') }}</p>

      <p v-if="browser && browser.installed" class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD]">
        <span class="font-mono text-ink dark:text-white">Playwright v{{ browser.version }}</span>
        <template v-if="browser.kernelVersion"> · <span class="font-mono">Chromium {{ browser.kernelVersion }}</span></template>
        <span v-if="browser.sizeBytes"> · {{ formatBytes(browser.sizeBytes) }}</span>
        <span v-if="browser.latest && !browser.updateAvailable"> · {{ t('runtime_up_to_date') }}</span>
        <span v-else-if="browser.updateAvailable && browser.latest" class="text-warning-ink dark:text-[#FBBF24]">
          · {{ t('runtime_update_available') }} v{{ browser.latest }}
        </span>
      </p>
      <div
        v-if="browser && browser.installed && !browser.available && browser.problem"
        class="mt-2 rounded-lg px-3 py-2 text-xs bg-danger/10 border border-danger/30 text-danger-ink break-words select-text"
      >{{ browser.problem }}</div>
      <div v-if="browser?.checkError" class="mt-2 text-xs text-danger-ink break-words select-text">{{ uiText(browser.checkError, browser.checkErrorRef) }}</div>

      <div v-if="browser?.job && browser.job.running" class="mt-4 rounded-lg border border-line dark:border-[#2A2A32] p-3">
        <div class="flex items-center justify-between gap-3">
          <div class="text-sm text-ink dark:text-white">{{ uiText(browser.job.message, browser.job.messageRef) }}</div>
          <button
            class="g-btn-danger h-8 px-3 text-xs flex-shrink-0"
            :disabled="browserBusy"
            @click="store.cancelBrowser()"
          >{{ t('runtime_cancel') }}</button>
        </div>
        <div class="mt-2 h-1.5 rounded-full bg-black/10 dark:bg-white/10 overflow-hidden">
          <div class="h-full rounded-full bg-brand progress-indeterminate"></div>
        </div>
      </div>
      <div
        v-if="browser?.job && !browser.job.running && (browser.job.phase === 'error' || browser.job.cancelled)"
        class="mt-4 rounded-lg px-3 py-2 text-xs break-words select-text"
        :class="browser.job.phase === 'error'
          ? 'bg-danger/10 dark:bg-[#EF4444]/10 border border-danger/30 dark:border-[#EF4444]/30 text-danger-ink'
          : 'bg-black/5 dark:bg-white/5 border border-line dark:border-[#2A2A32] text-ink-soft dark:text-[#A6A6AD]'"
      >
        <template v-if="browser.job.phase === 'error'">{{ uiText(browser.job.error, browser.job.errorRef, t('runtime_job_failed')) }}</template>
        <template v-else>{{ t('runtime_job_cancelled') }}</template>
      </div>
    </section>

    <!-- 可选：gh / glab / python -->
    <section v-for="tool in tools" :key="tool.tool" class="g-card p-5 mt-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-wrap items-center gap-2 min-w-0">
          <h3 class="font-display text-base font-semibold text-ink dark:text-white">{{ toolName(tool.tool) }}</h3>
          <span class="text-xs font-medium px-1.5 py-0.5 rounded bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]">{{ t('runtime_optional') }}</span>
          <span
            class="text-xs font-medium px-1.5 py-0.5 rounded"
            :class="tool.installed
              ? 'bg-success/10 text-success-ink dark:text-[#34D399]'
              : 'bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]'"
          >{{ tool.installed ? t('runtime_status_installed') : t('runtime_status_not_installed') }}</span>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button
            v-if="!tool.installed"
            class="g-btn-primary !h-9 !text-sm"
            :disabled="!tool.supported || tool.job?.running || toolsBusy === tool.tool"
            @click="store.installTool(tool.tool)"
          >{{ t('runtime_install_tool') }}</button>
          <button
            v-else-if="tool.updateAvailable"
            class="g-btn-primary !h-9 !text-sm"
            :disabled="!tool.supported || tool.job?.running || toolsBusy === tool.tool"
            @click="store.updateTool(tool.tool)"
          >{{ t('runtime_update_to', { version: tool.latest || '' }) }}</button>
          <button
            v-if="tool.installed"
            class="g-btn-danger h-8 px-3 text-xs"
            :disabled="tool.job?.running || toolsBusy === tool.tool"
            @click="askUninstallTool(tool.tool)"
          >{{ t('runtime_uninstall') }}</button>
        </div>
      </div>

      <div v-if="!tool.supported" class="mt-3 rounded-lg px-3 py-2 text-xs bg-danger/10 border border-danger/30 text-danger-ink">
        {{ t('err_tool_unsupported', { tool: toolName(tool.tool) }) }}
      </div>

      <p v-if="tool.installed" class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD]">
        <span class="font-mono text-ink dark:text-white">v{{ tool.version }}</span>
        <span v-if="tool.sizeBytes"> · {{ formatBytes(tool.sizeBytes) }}</span>
        <span v-if="tool.latest && !tool.updateAvailable"> · {{ t('runtime_up_to_date') }}</span>
        <span v-else-if="tool.updateAvailable && tool.latest" class="text-warning-ink dark:text-[#FBBF24]">
          · {{ t('runtime_update_available') }} v{{ tool.latest }}
        </span>
      </p>
      <p
        v-if="!tool.installed && !tool.job?.running && tool.supported && (tool.tool === 'gh' || tool.tool === 'glab')"
        class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed"
      >{{ t('runtime_tool_proxy_hint') }}</p>
      <div
        v-if="tool.installed && (tool.tool === 'gh' || tool.tool === 'glab') && authFor(tool.tool)"
        class="mt-1.5 flex flex-wrap items-center gap-2 text-sm"
      >
        <template v-if="authFor(tool.tool)!.loggedIn">
          <span class="text-xs font-medium px-1.5 py-0.5 rounded bg-success/10 text-success-ink dark:text-[#34D399]">{{ t('runtime_logged_in') }}</span>
          <span class="text-ink-soft dark:text-[#A6A6AD]">
            {{ authFor(tool.tool)!.account || '—' }}<template v-if="authFor(tool.tool)!.host"> · {{ authFor(tool.tool)!.host }}</template>
          </span>
          <button
            class="g-btn-secondary h-8 px-3 text-xs"
            @click="askLogout(tool.tool)"
          >{{ t('runtime_logout') }}</button>
        </template>
        <template v-else>
          <span class="text-xs font-medium px-1.5 py-0.5 rounded bg-black/5 dark:bg-white/10 text-ink-soft dark:text-[#A6A6AD]">{{ t('runtime_not_logged_in') }}</span>
          <button
            v-if="terminalEnabled"
            class="g-btn-secondary h-8 px-3 text-xs"
            @click="goLogin(tool.tool)"
          >{{ t('runtime_login_terminal') }}</button>
          <button
            class="g-btn-secondary h-8 px-3 text-xs"
            @click="openTokenLogin(tool.tool)"
          >{{ t('runtime_token_login') }}</button>
        </template>
        <span v-if="authFor(tool.tool)!.error" class="text-xs text-danger-ink break-words select-text">
          {{ t('runtime_auth_check_failed') }} {{ authFor(tool.tool)!.error }}
        </span>
      </div>
      <div v-if="tool.checkError" class="mt-2 text-xs text-danger-ink break-words select-text">{{ uiText(tool.checkError, tool.checkErrorRef) }}</div>

      <div v-if="tool.job && tool.job.running" class="mt-4 rounded-lg border border-line dark:border-[#2A2A32] p-3">
        <div class="flex items-center justify-between gap-3">
          <div class="text-sm text-ink dark:text-white">{{ uiText(tool.job.message, tool.job.messageRef) }}</div>
          <button
            class="g-btn-danger h-8 px-3 text-xs flex-shrink-0"
            :disabled="toolsBusy === tool.tool"
            @click="store.cancelTool(tool.tool)"
          >{{ t('runtime_cancel') }}</button>
        </div>
        <div class="mt-2 h-1.5 rounded-full bg-black/10 dark:bg-white/10 overflow-hidden">
          <div
            v-if="tool.job.total && tool.job.total > 0"
            class="h-full rounded-full bg-brand transition-all"
            :style="{ width: jobPercent(tool.job) + '%' }"
          ></div>
          <div v-else class="h-full rounded-full bg-brand progress-indeterminate"></div>
        </div>
        <div v-if="tool.job.total && tool.job.total > 0" class="mt-1 text-xs text-ink-faint dark:text-[#8A8A92] text-right font-mono">
          {{ jobPercent(tool.job) }}% · {{ formatBytes(tool.job.progress) }} / {{ formatBytes(tool.job.total) }}
        </div>
      </div>

      <div
        v-if="tool.job && !tool.job.running && (tool.job.phase === 'error' || tool.job.cancelled)"
        class="mt-4 rounded-lg px-3 py-2 text-xs break-words select-text"
        :class="tool.job.phase === 'error'
          ? 'bg-danger/10 dark:bg-[#EF4444]/10 border border-danger/30 dark:border-[#EF4444]/30 text-danger-ink'
          : 'bg-black/5 dark:bg-white/5 border border-line dark:border-[#2A2A32] text-ink-soft dark:text-[#A6A6AD]'"
      >
        <template v-if="tool.job.phase === 'error'">{{ uiText(tool.job.error, tool.job.errorRef, t('runtime_job_failed')) }}</template>
        <template v-else>{{ t('runtime_job_cancelled') }}</template>
      </div>
    </section>

    </template>

    <template v-else>
      <p class="mb-3 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">{{ t('runtime_custom_hint') }}</p>
      <div
        v-if="customLoaded && customRuntimes.length === 0"
        class="g-card p-5 text-sm text-ink-faint dark:text-[#8A8A92]"
      >{{ t('runtime_custom_empty') }}</div>
      <div v-else-if="customRuntimes.length > 0" class="flex flex-col gap-4">
        <section v-for="rt in customRuntimes" :key="rt.name" class="g-card p-5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-2 min-w-0">
              <span class="font-mono text-sm font-medium text-ink dark:text-white break-all">{{ rt.name }}</span>
              <span class="font-mono text-xs text-ink-soft dark:text-[#A6A6AD]">v{{ rt.version }}</span>
              <span v-if="rt.size_bytes" class="text-xs text-ink-faint dark:text-[#8A8A92]">{{ formatBytes(rt.size_bytes) }}</span>
              <span
                v-if="!rt.installed"
                class="text-xs font-medium px-1.5 py-0.5 rounded bg-danger/10 text-danger-ink"
              >{{ t('runtime_custom_missing') }}</span>
            </div>
            <button
              class="g-btn-danger h-8 px-3 text-xs"
              :disabled="customDeleting"
              @click="askDeleteCustom(rt)"
            >{{ t('runtime_delete') }}</button>
          </div>
          <p v-if="rt.description" class="mt-1.5 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">{{ rt.description }}</p>
          <p v-if="rt.bins && rt.bins.length > 0" class="mt-1.5 text-xs text-ink-soft dark:text-[#A6A6AD] break-all">
            {{ t('runtime_custom_commands_list', { list: rt.bins.map((b) => b.name).join(', ') }) }}
          </p>
          <p v-if="rt.missing && rt.missing.length > 0" class="mt-1 text-xs text-danger-ink break-words select-text">
            {{ t('runtime_custom_missing_list', { list: rt.missing.join(', ') }) }}
          </p>
        </section>
      </div>
    </template>

    <ConfirmDialog
      v-model:visible="browserDeleteVisible"
      :title="t('runtime_browser_delete_confirm_title')"
      :message="t('runtime_browser_delete_confirm_msg')"
      :confirm-text="t('runtime_uninstall')"
      :cancel-text="t('confirm_cancel')"
      :confirm-loading="browserBusy"
      danger
      @confirm="confirmDeleteBrowser"
    />

    <ConfirmDialog
      v-model:visible="customDeleteVisible"
      :title="t('runtime_custom_delete_confirm_title')"
      :message="t('runtime_custom_delete_confirm_msg', { name: customDeleteTarget?.name || '' })"
      :confirm-text="t('runtime_delete')"
      :cancel-text="t('confirm_cancel')"
      :confirm-loading="customDeleting"
      danger
      @confirm="confirmDeleteCustom"
    />

    <ConfirmDialog
      v-model:visible="deleteVisible"
      :title="t('runtime_delete_confirm_title', { version: deleteTarget })"
      :message="t('runtime_delete_confirm_msg', { version: deleteTarget })"
      :confirm-text="t('runtime_delete')"
      :cancel-text="t('confirm_cancel')"
      danger
      @confirm="confirmDelete"
    />

    <ConfirmDialog
      v-model:visible="toolDeleteVisible"
      :title="t('runtime_tool_delete_confirm_title', { tool: toolName(toolDeleteTarget) })"
      :message="t('runtime_tool_delete_confirm_msg', { tool: toolName(toolDeleteTarget) })"
      :confirm-text="t('runtime_uninstall')"
      :cancel-text="t('confirm_cancel')"
      danger
      @confirm="confirmUninstallTool"
    />

    <ConfirmDialog
      v-model:visible="logoutVisible"
      :title="t('runtime_logout_confirm_title', { tool: toolName(logoutTarget) })"
      :message="t('runtime_logout_confirm_msg', { tool: toolName(logoutTarget) })"
      :confirm-text="t('runtime_logout')"
      :cancel-text="t('confirm_cancel')"
      danger
      @confirm="confirmLogout"
    />

    <ToolTokenLoginDialog
      v-model:visible="tokenLoginVisible"
      :tool="tokenLoginTool"
      :tool-name="toolName(tokenLoginTool)"
      :busy="tokenLoginBusy"
      :error="tokenLoginError"
      @submit="submitTokenLogin"
    />
  </div>
</template>
