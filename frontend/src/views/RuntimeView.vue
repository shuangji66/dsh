<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useRuntimeStore } from '@/stores/runtime'
import { useToastStore } from '@/stores/toast'
import { uiText, useI18n } from '@/composables/useI18n'
import { api } from '@/serverapi'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import PageHeader from '@/components/PageHeader.vue'
import { icons } from '@/utils/icons'

const store = useRuntimeStore()
const { node, loading, checking, busy } = storeToRefs(store)
const toast = useToastStore()
const { t } = useI18n()

const jobRunning = computed(() => node.value?.job?.running === true)
const otherVersions = computed(() => (node.value?.versions || []).filter((v) => !v.active))
const percent = computed(() => {
  const j = node.value?.job
  if (!j || !j.total || j.total <= 0 || !j.progress) return 0
  return Math.min(100, Math.max(0, Math.round((j.progress / j.total) * 100)))
})

function formatBytes(n?: number): string {
  if (!n || n <= 0) return '—'
  const mb = n / (1024 * 1024)
  if (mb >= 1024) return (mb / 1024).toFixed(2) + ' GB'
  return mb.toFixed(1) + ' MB'
}

// 删除已安装版本的确认弹窗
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

// 任务终态只提示一次：打开页面时若已有「已结束」的任务（seq 相同），不重复弹；
// 若打开时任务还在进行（seq 相同但 running=true），它结束时仍要提示。
let lastNotifiedSeq = 0
let pollTimer: ReturnType<typeof setInterval> | null = null

function stopPoll() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function syncPoll() {
  if (jobRunning.value) {
    if (!pollTimer) {
      pollTimer = setInterval(() => {
        store.load(false)
      }, 1000)
    }
  } else {
    stopPoll()
  }
}

async function notifyJobResult() {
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
    let text = doneMsg
    try {
      const st = await api.dshStatus()
      if (st?.running) text = doneMsg + ' · ' + t('runtime_restart_needed')
    } catch {
      /* 状态查不到就不追加提示 */
    }
    toast.show(text, 'success', 5000)
  } else if (job.phase === 'error') {
    toast.show(uiText(job.error, job.errorRef, t('runtime_job_failed')), 'error', 6000)
  } else if (job.cancelled) {
    toast.show(t('runtime_job_cancelled'), 'info')
  }
}

// 顶栏「检查更新」：结果简单 toast 一下（有更新 / 已是最新 / 最新版本号；失败由 store 弹错误 toast）。
async function onCheckClick() {
  const ok = await store.check(false)
  if (!ok) return
  const n = node.value
  if (!n) return
  if (n.updateAvailable && n.latest) {
    toast.show(t('runtime_update_available_toast', { version: n.latest }), 'info')
  } else if (n.installed) {
    toast.show(t('runtime_up_to_date'), 'success')
  } else if (n.latest) {
    toast.show(t('runtime_latest_checked', { version: n.latest }), 'info')
  }
}

watch(jobRunning, syncPoll)
watch(
  () => node.value?.job,
  () => {
    notifyJobResult()
  },
  { deep: true }
)

onMounted(async () => {
  await store.load(true)
  const initial = node.value?.job
  lastNotifiedSeq = initial && !initial.running ? initial.seq || 0 : 0
  syncPoll()
  // 进页面静默查一次最新版本（失败只体现在 checkError 文案里，不弹 toast）。
  store.check(true)
})

onBeforeUnmount(stopPoll)
</script>

<template>
  <div class="px-4 sm:px-8 pt-3 sm:pt-4 pb-6 max-w-6xl mx-auto">
    <PageHeader sticky :title="t('nav_runtime')" :icon="icons.runtime" class="mb-3">
      <button
        class="g-btn-secondary h-8 px-3 text-xs"
        :disabled="loading || checking || jobRunning"
        @click="store.load(true)"
      >{{ t('runtime_refresh') }}</button>
      <button
        class="g-btn-secondary h-8 px-3 text-xs"
        :disabled="checking || jobRunning"
        @click="onCheckClick()"
      >{{ checking ? t('runtime_checking') : t('runtime_check_updates') }}</button>
    </PageHeader>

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

      <!-- 未安装指引 -->
      <p v-if="node && !node.installed && !jobRunning" class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD] leading-relaxed">
        {{ t('runtime_not_installed_hint') }}
      </p>

      <!-- 已安装：版本 + 占用 + 更新状态一行带过 -->
      <p v-if="node && node.installed" class="mt-2 text-sm text-ink-soft dark:text-[#A6A6AD]">
        <span class="font-mono text-ink dark:text-white">v{{ node.version }}</span>
        <span v-if="node.sizeBytes"> · {{ formatBytes(node.sizeBytes) }}</span>
        <span v-if="node.latest && !node.updateAvailable"> · {{ t('runtime_up_to_date') }}</span>
        <span v-else-if="node.updateAvailable && node.latest" class="text-warning-ink dark:text-[#FBBF24]">
          · {{ t('runtime_update_available') }} v{{ node.latest }}
        </span>
      </p>
      <div v-if="node?.checkError" class="mt-2 text-xs text-danger-ink break-words select-text">{{ node.checkError }}</div>

      <!-- 安装/更新任务进度 -->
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
            :style="{ width: percent + '%' }"
          ></div>
          <div v-else class="h-full rounded-full bg-brand progress-indeterminate"></div>
        </div>
        <div v-if="node.job.total && node.job.total > 0" class="mt-1 text-xs text-ink-faint dark:text-[#8A8A92] text-right font-mono">
          {{ percent }}% · {{ formatBytes(node.job.progress) }} / {{ formatBytes(node.job.total) }}
        </div>
      </div>

      <!-- 失败 / 已取消的残留提示 -->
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

      <!-- 其他已安装版本（生效版本已在上面展示；有旧版本可删时才出现） -->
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

    <ConfirmDialog
      v-model:visible="deleteVisible"
      :title="t('runtime_delete_confirm_title', { version: deleteTarget })"
      :message="t('runtime_delete_confirm_msg', { version: deleteTarget })"
      :confirm-text="t('runtime_delete')"
      :cancel-text="t('confirm_cancel')"
      danger
      @confirm="confirmDelete"
    />
  </div>
</template>
