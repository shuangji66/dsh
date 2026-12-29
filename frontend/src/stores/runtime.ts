import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api, type NodeRuntimeStatus } from '@/serverapi'
import { useToastStore } from '@/stores/toast'
import { uiErrText, useI18n } from '@/composables/useI18n'

// 运行时页的状态（托管 Node.js）。页面与 App.vue 的「未安装提醒」共用这一份。
export const useRuntimeStore = defineStore('runtime', () => {
  const node = ref<NodeRuntimeStatus | null>(null)
  const loading = ref(false)
  const checking = ref(false)
  const busy = ref(false)
  const loaded = ref(false)
  const toast = useToastStore()
  const { t } = useI18n()

  async function load(showError = false): Promise<boolean> {
    loading.value = true
    try {
      const r = await api.nodeRuntime()
      node.value = r.node
      loaded.value = true
      return true
    } catch (e) {
      if (showError) toast.show(uiErrText(e, t('runtime_load_failed')), 'error')
      return false
    } finally {
      loading.value = false
    }
  }

  async function check(silent = false): Promise<boolean> {
    checking.value = true
    try {
      const r = await api.checkNodeRuntime()
      node.value = r.node
      return true
    } catch (e) {
      if (!silent) toast.show(uiErrText(e, t('runtime_load_failed')), 'error')
      return false
    } finally {
      checking.value = false
    }
  }

  async function install(): Promise<boolean> {
    busy.value = true
    try {
      const r = await api.installNodeRuntime()
      node.value = r.node
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      busy.value = false
    }
  }

  async function update(): Promise<boolean> {
    busy.value = true
    try {
      const r = await api.updateNodeRuntime()
      node.value = r.node
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      busy.value = false
    }
  }

  async function cancel(): Promise<boolean> {
    busy.value = true
    try {
      const r = await api.cancelNodeRuntime()
      node.value = r.node
      return r.cancelled
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      busy.value = false
    }
  }

  async function removeVersion(version: string): Promise<boolean> {
    busy.value = true
    try {
      const r = await api.deleteNodeVersion(version)
      node.value = r.node
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('runtime_delete_failed')), 'error')
      return false
    } finally {
      busy.value = false
    }
  }

  return { node, loading, checking, busy, loaded, load, check, install, update, cancel, removeVersion }
})
