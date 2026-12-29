import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api, type BrowserRuntimeStatus, type NodeRuntimeStatus, type OptionalToolStatus, type ToolAuthStatus } from '@/serverapi'
import { useToastStore } from '@/stores/toast'
import { uiErrText, useI18n } from '@/composables/useI18n'

// 运行时页的状态（托管 Node.js）。页面与 App.vue 的「未安装提醒」共用这一份。
export const useRuntimeStore = defineStore('runtime', () => {
  const node = ref<NodeRuntimeStatus | null>(null)
  const browser = ref<BrowserRuntimeStatus | null>(null)
  const browserBusy = ref(false)
  const tools = ref<OptionalToolStatus[]>([])
  const auth = ref<Record<string, ToolAuthStatus>>({})
  const loading = ref(false)
  const checking = ref(false)
  const busy = ref(false)
  const toolsBusy = ref<string | null>(null)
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

  // --- 可选托管运行时（gh / glab / python） ---
  function patchTool(t: OptionalToolStatus) {
    const i = tools.value.findIndex((x) => x.tool === t.tool)
    if (i >= 0) tools.value[i] = t
    else tools.value.push(t)
  }

  async function loadTools(showError = false): Promise<boolean> {
    try {
      const r = await api.runtimeTools()
      tools.value = r.tools
      return true
    } catch (e) {
      if (showError) toast.show(uiErrText(e, t('runtime_load_failed')), 'error')
      return false
    }
  }

  async function loadAuth(): Promise<boolean> {
    try {
      const r = await api.runtimeToolsAuth()
      const next: Record<string, ToolAuthStatus> = {}
      for (const a of r.auth) next[a.tool] = a
      auth.value = next
      return true
    } catch {
      return false
    }
  }

  // Token 登录 / 退出登录：成功后立刻更新卡片上的登录态，失败把错误抛给调用方
  // （弹窗要内联显示失败原因，不能只弹一条 toast 就把弹窗关掉）。
  async function loginWithToken(tool: string, token: string, hostname = ''): Promise<ToolAuthStatus> {
    const r = await api.loginRuntimeTool(tool, token, hostname)
    auth.value = { ...auth.value, [r.auth.tool]: r.auth }
    return r.auth
  }

  async function logoutTool(tool: string, hostname = ''): Promise<ToolAuthStatus> {
    const r = await api.logoutRuntimeTool(tool, hostname)
    auth.value = { ...auth.value, [r.auth.tool]: r.auth }
    return r.auth
  }

  async function checkTools(silent = false): Promise<boolean> {
    try {
      const r = await api.checkRuntimeTools()
      tools.value = r.tools
      return true
    } catch (e) {
      if (!silent) toast.show(uiErrText(e, t('runtime_check_failed')), 'error')
      return false
    }
  }

  async function installTool(tool: string): Promise<boolean> {
    toolsBusy.value = tool
    try {
      const r = await api.installRuntimeTool(tool)
      patchTool(r.tool)
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      toolsBusy.value = null
    }
  }

  async function updateTool(tool: string): Promise<boolean> {
    toolsBusy.value = tool
    try {
      const r = await api.updateRuntimeTool(tool)
      patchTool(r.tool)
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      toolsBusy.value = null
    }
  }

  async function cancelTool(tool: string): Promise<boolean> {
    toolsBusy.value = tool
    try {
      const r = await api.cancelRuntimeTool(tool)
      patchTool(r.tool)
      return r.cancelled
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      toolsBusy.value = null
    }
  }

  async function deleteTool(tool: string): Promise<boolean> {
    toolsBusy.value = tool
    try {
      const r = await api.deleteRuntimeTool(tool)
      patchTool(r.tool)
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('runtime_delete_failed')), 'error')
      return false
    } finally {
      toolsBusy.value = null
    }
  }

  // --- 内置浏览器运行时（可选，默认不安装） ---
  async function loadBrowser(showError = false): Promise<boolean> {
    try {
      const r = await api.browserRuntime()
      browser.value = r.browser
      return true
    } catch (e) {
      if (showError) toast.show(uiErrText(e, t('runtime_load_failed')), 'error')
      return false
    }
  }

  async function checkBrowser(silent = false): Promise<boolean> {
    try {
      const r = await api.checkBrowserRuntime()
      browser.value = r.browser
      return true
    } catch (e) {
      if (!silent) toast.show(uiErrText(e, t('runtime_check_failed')), 'error')
      return false
    }
  }

  async function installBrowser(): Promise<boolean> {
    browserBusy.value = true
    try {
      const r = await api.installBrowserRuntime()
      browser.value = r.browser
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      browserBusy.value = false
    }
  }

  async function updateBrowser(): Promise<boolean> {
    browserBusy.value = true
    try {
      const r = await api.updateBrowserRuntime()
      browser.value = r.browser
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      browserBusy.value = false
    }
  }

  async function cancelBrowser(): Promise<boolean> {
    browserBusy.value = true
    try {
      const r = await api.cancelBrowserRuntime()
      browser.value = r.browser
      return r.cancelled
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      browserBusy.value = false
    }
  }

  async function deleteBrowser(): Promise<boolean> {
    browserBusy.value = true
    try {
      const r = await api.deleteBrowserRuntime()
      browser.value = r.browser
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('runtime_delete_failed')), 'error')
      return false
    } finally {
      browserBusy.value = false
    }
  }

  return {
    node,
    browser,
    browserBusy,
    tools,
    auth,
    loading,
    checking,
    busy,
    toolsBusy,
    loaded,
    load,
    check,
    install,
    update,
    cancel,
    removeVersion,
    loadBrowser,
    checkBrowser,
    installBrowser,
    updateBrowser,
    cancelBrowser,
    deleteBrowser,
    loadTools,
    loadAuth,
    loginWithToken,
    logoutTool,
    checkTools,
    installTool,
    updateTool,
    cancelTool,
    deleteTool
  }
})
