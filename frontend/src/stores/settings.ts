import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api, type AppConfig, type DshStatus, type RuntimeInfo } from '@/serverapi'
import { useToastStore } from '@/stores/toast'
import { uiErrText, useI18n } from '@/composables/useI18n'

// 手动设置的 node 堆内存上限阈值（MB）。MEM_LIMIT_MIN_MB 与后端 config.go 的
// minDshMemLimitMB 保持一致（低于它后端也拒绝保存）；MEM_LIMIT_WARN_MB 只用于前端
// 黄字提醒，不进后端校验。
export const MEM_LIMIT_MIN_MB = 500
export const MEM_LIMIT_WARN_MB = 800

export const useSettingsStore = defineStore('settings', () => {
  const config = ref<AppConfig>({
    dshPort: 13080,
    proxyPort: 3079,
    proxyEnabled: false,
    proxyAddr: 'http://127.0.0.1:7890',
    // npm 镜像源默认阿里云（与后端 config.go 的 npmRegistryDefault 一致）
    npmRegistry: 'aliyun',
    // 「加速dsh」默认开启（与后端 defaultConfig 一致）
    npmEnvEnabled: true,
    authEnabled: true,
    password: '',
    authTTLHours: 4,
    // 0 = 未设置：真实值由后端按当前 node 自身的堆上限补齐（runtime.nodeHeapLimitMB），
    // 这里不再预置一个写死的 2048。load() 后即被后端下发的配置覆盖。
    dshMemLimit: 0,
    dshMemAuto: true,
    dshEnvEnabled: false
  })
  const runtime = ref<RuntimeInfo | null>(null)
  const status = ref<DshStatus | null>(null)
  const locked = ref(false)
  const loading = ref(false)
  // 后端已经设过访问密码（GET /api/settings 只回这个标志，不回明文）。输入框是「只写」
  // 语义：留空 = 不改；勾选 clearPassword = 显式清除。
  const hasPassword = ref(false)
  // 「清除密码」勾选项（只在设置页的密码输入框旁可见）。
  const clearPassword = ref(false)

  // 「上次保存生效」的代理设置快照（load()/save() 成功后更新）。
  // 为什么需要单独记一份：save() 里拿本地 config 与同一 tick 的提交快照比较时，两者取自
  // 同一个对象、必然相等，「代理设置已变更 → 请重启」的提示（saved_proxy_restart）恒不出现。
  // 只有与「已保存生效的值」比较才能判出本次保存是否真的改了代理设置。
  const appliedProxy = ref<{ enabled: boolean; addr: string } | null>(null)
  // 「上次保存生效」的自定义环境变量开关快照（同上：只有与已保存值比较才判得出变化）
  const appliedDshEnvEnabled = ref<boolean | null>(null)
  // 「上次保存生效」的 npm 镜像源环境变量快照：它同时看开关与源 —— 开关打开时换源
  // 也会改变注入 dsh 的环境变量，同样要重启才生效。
  const appliedNpmEnv = ref<{ enabled: boolean; registry: string } | null>(null)

  function markApplied(cfg: AppConfig) {
    appliedProxy.value = { enabled: cfg.proxyEnabled, addr: cfg.proxyAddr }
    appliedDshEnvEnabled.value = cfg.dshEnvEnabled
    appliedNpmEnv.value = { enabled: cfg.npmEnvEnabled, registry: cfg.npmRegistry }
  }

  // 弹窗保存过变量表（变量表不在整份 config 里，单独落盘）。设置页保存时据此补一条
  // 「环境变量已变更 → 重启 dsh」的提示。只在保存成功后清掉。
  const dshEnvDirty = ref(false)
  function markDshEnvDirty() {
    dshEnvDirty.value = true
  }

  // savedSeq 每次**成功**保存后自增（含设置页那些「即时保存」的开关 —— 它们提交的同样是
  // 整份配置）。设置页据此清掉「有未保存的修改」的提示状态：即时保存会把页面上其它只改了
  // 本地 config 的字段（端口/密码/内存上限等）一并写下去，此时它们已无需再点保存。
  const savedSeq = ref(0)

  const toast = useToastStore()
  const { t } = useI18n()

  // 手动设置的 node 堆内存上限（MB）风险等级：
  //   'danger' —— 低于 MEM_LIMIT_MIN_MB：红字提示并阻止保存（save() 直接返回 false，
  //               后端 handleSaveSettings 有同阈值校验兜底）；
  //   'warn'   —— 低于 MEM_LIMIT_WARN_MB：黄字提示，**不**阻止保存；
  //   null     —— 正常值，或「自动设置」打开（此时输入框禁用，上限由系统 node 决定）。
  // 0/空值不算「低」：后端会按当前 node 自身的堆上限补齐（见 defaultDshMemLimit）。
  const memLimitLevel = computed<'danger' | 'warn' | null>(() => {
    if (config.value.dshMemAuto) return null
    const v = config.value.dshMemLimit
    if (v <= 0) return null
    if (v < MEM_LIMIT_MIN_MB) return 'danger'
    if (v < MEM_LIMIT_WARN_MB) return 'warn'
    return null
  })

  async function load() {
    loading.value = true
    try {
      const p = await api.settings()
      config.value = p.config
      runtime.value = p.runtime
      status.value = p.status
      locked.value = p.locked
      hasPassword.value = p.hasPassword === true
      clearPassword.value = false
      // 后端下发的就是当前生效的配置，作为「已保存」基准
      markApplied(p.config)
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
    } finally {
      loading.value = false
    }
  }

  async function save(showBuiltInToast = true): Promise<boolean> {
    // 堆内存上限过低时整体拒绝保存：配置是整份一起提交的，顺手改别的开关（即时保存）
    // 也会把过低的数值一起写下去。后端 handleSaveSettings 有同阈值校验兜底。
    if (memLimitLevel.value === 'danger') {
      toast.show(t('settings_dsh_mem_too_low'), 'error')
      return false
    }
    loading.value = true
    // 本次要提交的配置快照（提交后 config.value 会被后端下发值覆盖，先留一份）
    const submitted = { ...config.value }
    // 「清除密码」是显式动作，只在这次提交里生效（避免后续无关保存又带上它）。
    const clearing = clearPassword.value
    if (clearing) submitted.password = ''
    try {
      const p = await api.saveSettings(submitted, clearing)
      config.value = p.config
      locked.value = p.locked
      hasPassword.value = p.hasPassword === true
      clearPassword.value = false
      // 占位提示用的「已设过密码」状态也同步进本地 config 的 password 字段语义：
      // 提交成功后本地 password 是后端不回传的口令，清空本地值（输入框只写）。
      config.value.password = ''

      // 部分开关（如设置页的即时保存）由调用方自行弹 toast，此处可关闭内置提示
      if (showBuiltInToast) {
        // 与「上次保存生效」的代理设置比较：dsh 只在启动时读取代理环境变量，
        // 保存后若代理开关/地址变了，必须提示重启才生效。
        // 还没有基准（load() 从未成功过）时不提示 —— 判不出变化时宁可不说，
        // 也不要凭空弹「代理已变更」。
        const prev = appliedProxy.value
        const proxyChanged =
          !!prev &&
          (prev.enabled !== submitted.proxyEnabled || prev.addr !== submitted.proxyAddr)
        // 自定义环境变量：开关变化一定要重启；变量表变化只在开关打开时才算「会生效」。
        // 开关从没保存过（prevEnv 为 null）时不凭空提示，与代理那一套同一取舍。
        const prevEnv = appliedDshEnvEnabled.value
        const envToggleChanged = prevEnv !== null && prevEnv !== submitted.dshEnvEnabled
        // 两条都改了要合成一句：toast 是单条展示，弹两条会互相顶掉，用户只看到后一条，
        // 会以为另一项已经生效。
        const envRestart =
          envToggleChanged || (dshEnvDirty.value && submitted.dshEnvEnabled)
        // npm 镜像源环境变量：开关打开时，打开它或换源都会改 dsh 的启动环境。
        // 关闭方向不需要重启（下一次启动自然不再注入），所以只在提交时开关是开的才算。
        const prevNpm = appliedNpmEnv.value
        const npmEnvChanged =
          !!prevNpm &&
          submitted.npmEnvEnabled &&
          (prevNpm.registry !== submitted.npmRegistry || !prevNpm.enabled)
        const needsRestart = !!status.value?.running
        if (needsRestart && envRestart && proxyChanged) {
          toast.show(t('saved_env_proxy_restart'), 'info', 5000)
        } else if (needsRestart && envRestart) {
          toast.show(t('saved_env_restart'), 'info', 5000)
        } else if (needsRestart && proxyChanged) {
          toast.show(t('saved_proxy_restart'), 'info', 5000)
        } else if (needsRestart && npmEnvChanged) {
          toast.show(t('saved_npm_env_restart'), 'info', 5000)
        } else {
          toast.show(t('saved'), 'success')
        }
      }
      // 不论是否由调用方自己弹 toast，这次保存都已经把变量表的开关/内容写下去了；
      // 下一次「保存配置」不该再重复报「环境变量已变更」。
      dshEnvDirty.value = false
      await load()
      savedSeq.value++
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      loading.value = false
    }
  }

  async function startDsh() {
    try {
      status.value = await api.dshStart()
      locked.value = status.value.running
      toast.show(t('dsh_started'), 'success')
      await load()
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
    }
  }

  async function stopDsh() {
    try {
      status.value = await api.dshStop()
      locked.value = status.value.running
      toast.show(t('dsh_stopped'), 'success')
      await load()
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
    }
  }

  // 返回 true 表示后端确实重启成功。**必须给出成败**：调用方（插件页）只在成功时
  // 收起「重启生效」提示条 —— 早先这里吞掉异常，重启失败时那条提示也照样消失，
  // 用户会以为插件已经生效。
  async function restartDsh(): Promise<boolean> {
    try {
      loading.value = true
      status.value = await api.dshRestart()
      locked.value = status.value.running
      toast.show(t('dsh_restarted'), 'success')
      await load()
      return true
    } catch (e) {
      toast.show(uiErrText(e, t('common_op_failed')), 'error')
      return false
    } finally {
      loading.value = false
    }
  }

  return {
    config,
    runtime,
    status,
    locked,
    loading,
    hasPassword,
    clearPassword,
    memLimitLevel,
    savedSeq,
    dshEnvDirty,
    markDshEnvDirty,
    load,
    save,
    startDsh,
    stopDsh,
    restartDsh
  }
})
