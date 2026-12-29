<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useSettingsStore } from '@/stores/settings'
import { useToastStore } from '@/stores/toast'
import { useI18n } from '@/composables/useI18n'
import { useTheme } from '@/composables/useTheme'
import { useAccountCardVisible, setAccountCardVisible } from '@/composables/useAccountCardVisible'
import PageHeader from '@/components/PageHeader.vue'
import DshEnvDialog from '@/components/DshEnvDialog.vue'
import AboutDialog from '@/components/AboutDialog.vue'
import { icons } from '@/utils/icons'

// 设置页的字段分**两类**，动之前先看清属于哪一类（新增字段时同样要归到某一类）：
//
// ① 即时保存 —— 改动/增删立刻 store.save() 落盘，不需要点「保存配置」：
//    · 「代理dsh」开关 —— 重启 dsh 生效（代理是 dsh 启动时下发的环境变量）
//    · 「自动设置」（堆内存）开关 —— 重启 dsh 生效
//    · 「启用登录鉴权」开关 —— 立即生效
//    · 控制台设置（主题/语言）—— 只写浏览器 localStorage，连后端都不过
//    这些项各自弹的提示见下面各 on* 处理函数。
//
// ② 需点「保存配置」才落盘 —— 只改本地 config，改动后**不生效也不落盘**：
//    · 代理地址（proxyAddr）—— 保存后落盘；dsh 需重启才用上新地址
//    · npm 镜像源（npmRegistry）—— 保存后落盘；dsh / 插件下一次安装、更新与版本检测即用新源
//      （「加速dsh」打开时，换源还会改 dsh 的启动环境，需重启 dsh 生效；
//      那个开关本身是即时保存的，见 onNpmEnvToggle）
//    · dsh 端口（dshPort）—— 保存后落盘；dsh 运行中时该输入框禁用（后端保存时保留旧值）
//    · 反代监听端口（proxyPort）—— 保存时**即时重绑**监听（绑定失败则整次拒绝保存）
//    · node 堆内存上限（dshMemLimit）—— 保存后落盘；重启 dsh 生效
//    · 自定义环境变量开关（dshEnvEnabled）—— 保存后落盘；重启 dsh 生效
//      （变量表本身由弹窗单独加密落盘，见 DshEnvDialog；开关只决定要不要注入）
//    · 访问密码（password）—— 保存后落盘；输入框是「只写」的（后端不回传明文），
//      留空 = 不改旧密码，勾选「清除密码」才会把口令清掉
//    · 登录有效期（authTTLHours）—— 保存后落盘；立即影响后续签发/校验
//    这一类统一走 onPendingChange()：改动后在标题栏显示「未保存」，并弹一次「保存后生效」。
//
// 注意：即时保存提交的是**整份配置**，所以它会把②类里未点保存的改动一并写下去 ——
// 因此任何一次保存成功都要清掉「未保存」状态（见下面 watch store.savedSeq）。

const store = useSettingsStore()
const { config, runtime, locked, loading, memLimitLevel, hasPassword, clearPassword } = storeToRefs(store)
const toast = useToastStore()
const { t } = useI18n()
const { themeMode, setTheme } = useTheme()
const { localePref, setLocalePref } = useI18n()

// 「自定义环境变量」弹窗：变量表单独落盘（变量值加密），开关走设置页的「保存配置」
const envDialogOpen = ref(false)
function onDshEnvSaved() {
  store.markDshEnvDirty()
  if (!config.value.dshEnvEnabled) {
    // 变量表已落盘，但开关没开 —— 提醒用户还要打开开关并保存
    toast.show(t('dsh_env_saved_enable'), 'info', 6000)
  } else if (store.status?.running) {
    toast.show(t('dsh_env_saved_apply'), 'info', 6000)
  } else {
    toast.show(t('dsh_env_saved_plain'), 'success')
  }
}

// 「关于」弹窗（标题栏「保存配置」左侧的按钮打开）：只读信息面板，与设置项无关
const aboutVisible = ref(false)

// npm 镜像源选项：value 必须与后端 npmMirrors 的 Slug 一致（server.go）。
// 默认阿里云；官方源只有用户主动选中时才会被使用。
const npmRegistryOptions = [
  { value: 'aliyun', label: 'settings_npm_registry_aliyun' },
  { value: 'tencent', label: 'settings_npm_registry_tencent' },
  { value: 'huawei', label: 'settings_npm_registry_huawei' },
  { value: 'npmjs', label: 'settings_npm_registry_official' }
] as const

// 访问密码明文/密文切换
const showPassword = ref(false)

// 控制台设置变更：实时生效，仅保存在浏览器 localStorage，不持久化到后端
function onThemeChange() {
  setTheme(themeMode.value)
}
// 语言下拉：写入的是偏好（auto / zh / en），实际界面语言由 useI18n 解析
function onLanguageChange() {
  setLocalePref(localePref.value)
}

// 「显示 DeepSeek 账号卡片」：只影响移动端概览页的显示（桌面端恒显示），
// 不改登录状态、也不落后端 —— 写入 localStorage，见 useAccountCardVisible。
const accountCardVisible = useAccountCardVisible()
const showAccountCard = computed({
  get: () => accountCardVisible.value,
  set: (v: boolean) => setAccountCardVisible(v)
})

// 安全标点：与后端 auth.go 的 safePunctStr 保持一致
const SAFE_PUNCT = new Set('.,-_:/@%^=+~')

// 前端密码校验：至少 8 位，且必须同时含字母、数字、标点；
// 危险标点（ASCII 中不属于安全集合的字符）会拒绝，非 ASCII 字符允许。
function validatePassword(pwd: string): string {
  if (pwd.length < 8) return t('pwd_too_short')
  let hasLetter = false
  let hasDigit = false
  let hasPunct = false
  for (const ch of pwd) {
    if (ch >= '0' && ch <= '9') { hasDigit = true; continue }
    if ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) { hasLetter = true; continue }
    if (SAFE_PUNCT.has(ch)) { hasPunct = true; continue }
    if (ch.charCodeAt(0) < 128) return t('pwd_danger_punct', { ch })
  }
  if (!hasLetter) return t('pwd_missing_letter')
  if (!hasDigit) return t('pwd_missing_digit')
  if (!hasPunct) return t('pwd_missing_punct')
  return ''
}

// 用户可配置端口（dsh 端口 / 反代监听端口）的取值范围，与后端 config.go 的
// minListenPort/maxListenPort 保持一致：下限 1025 是刻意的 —— 应用以自身 uid
// （非 root）运行，绑定 <1025 的特权端口需要 CAP_NET_BIND_SERVICE，注定失败。
const PORT_MIN = 1025
const PORT_MAX = 65535

// 保存前校验：仅当开启登录鉴权且填写了密码时，才要求满足强度要求（≥8位，含字母、数字、标点）；
// 关闭鉴权时不校验，与后端 handleSaveSettings 保持一致
function submit() {
  // 只有填了新密码才校验强度：留空 = 不改（后端 handleSaveSettings 同口径）；
  // 勾选「清除密码」时 password 会被清空，同样不需要校验。
  const pwd = clearPassword.value ? '' : config.value.password
  if (config.value.authEnabled && pwd) {
    const err = validatePassword(pwd)
    if (err) {
      toast.show(err, 'error')
      return
    }
  }
  // 端口校验（后端 handleSaveSettings 有同一套校验，这里先拦一道给出可读提示）：
  // 两个端口都必须落在 1025-65535，且不能相同 —— 相同会争抢同一个 TCP 端口。
  const validPort = (p: unknown) => Number.isInteger(p) && (p as number) >= PORT_MIN && (p as number) <= PORT_MAX
  if (!validPort(config.value.dshPort)) {
    toast.show(t('settings_port_invalid', { min: PORT_MIN, max: PORT_MAX }), 'error')
    return
  }
  if (!validPort(config.value.proxyPort)) {
    toast.show(t('settings_port_invalid', { min: PORT_MIN, max: PORT_MAX }), 'error')
    return
  }
  if (config.value.proxyPort === config.value.dshPort) {
    toast.show(t('settings_port_same'), 'error')
    return
  }
  // 保存成功的「已保存 / 需重启」提示由 store.save() 内置（这里不传 false）
  store.save()
}

// --- ② 类字段（需点保存）的统一提示 ---
//
// 这类字段（代理地址 / 两个端口 / 堆内存上限 / 密码 / 登录有效期）只改本地 config，
// 必须点右上角「保存配置」才落盘生效，因此改动后统一提示一次「保存后生效」，
// 并在标题栏挂一个「未保存」标记（toast 只停几秒，标题栏标记会一直留到保存成功）。
//
// 只绑 @change（失焦/回车/下拉提交时触发），不绑 @input —— 否则边打字边弹，既吵也会
// 把提示消费掉（同一次未保存期间只提示一次，靠 saveHintShown 去重）。
const unsaved = ref(false)
let saveHintShown = false

function onPendingChange() {
  unsaved.value = true
  if (saveHintShown) return
  saveHintShown = true
  toast.show(t('settings_need_save'), 'info', 5000)
}

// 任何一次保存成功（含①类那些即时保存 —— 它们提交整份配置，会把这些字段一并落盘）
// 都清掉「未保存」：store.savedSeq 在 store.save() 成功返回前自增。
watch(
  () => store.savedSeq,
  () => {
    unsaved.value = false
    saveHintShown = false
  }
)

onMounted(() => store.load())

// --- 开关即时保存 ---
// 以下即时保存都要看 store.save() 的返回值：返回 false 表示这次保存被拒绝
// （如堆内存上限过低）或后端报错，此时不能再弹「已保存」的成功提示。

// 「代理dsh」开关：即时保存，提示需重启 dsh 生效（代理是 dsh 启动时下发的环境变量）
async function onProxyToggle() {
  if (!(await store.save(false))) return
  toast.show(t('saved_proxy_restart'), 'info', 5000)
}

// 「加速dsh」开关：即时保存，提示需重启 dsh 生效。
// 与代理同一类东西 —— 它决定 dsh 启动时拿到的 PNPM_CONFIG_REGISTRY / NPM_CONFIG_REGISTRY。
async function onNpmEnvToggle() {
  if (!(await store.save(false))) return
  toast.show(t('saved_npm_env_restart'), 'info', 5000)
}

// 堆内存「自动设置」开关：即时保存，提示需重启 dsh 生效。
// 注意：保存被拒时（手动值 < MEM_LIMIT_MIN_MB）**不把开关回滚**，与鉴权开关的处理
// 相反 —— 回滚成「自动设置」会让上面的输入框重新禁用，用户就没法把值改大了。
async function onMemAutoToggle() {
  if (!(await store.save(false))) return
  toast.show(t('saved_mem_restart'), 'info', 5000)
}

// 堆内存上限输入框的展示值：
//  - 「自动设置」打开时，输入框（禁用）展示当前 node 自身的堆上限 —— 后端用
//    `v8.getHeapStatistics().heap_size_limit` 折算出的 MB 数（runtime.nodeHeapLimitMB），
//    这才是自动设置实际生效的上限；不再展示持久化的手动值；
//  - 关闭时展示并编辑持久化的手动值。
// 写入只发生在关闭状态下（禁用时不会触发 setter），因此展示值不会覆盖手动值。
// 探测不到（后端返回 0）时显示空，避免让用户以为上限是 0。
const memLimit = computed<number | string>({
  get: () =>
    config.value.dshMemAuto
      ? (runtime.value?.nodeHeapLimitMB || '')
      : config.value.dshMemLimit,
  set: (v) => {
    config.value.dshMemLimit = Number(v) || 0
  }
})

// 鉴权登录开关：即时保存。开启前先做前端密码强度校验（i18n 提示，失败回滚开关）；
// 关闭鉴权时不校验密码，允许直接关闭。
// 即时保存不能把「清除密码」勾选项一起带下去：那只是为「保存配置」准备的显式动作，
// 用户切个开关不该顺手把口令清掉（store.save 只在 clearPassword 为真时清，这里先
// 把它记下、关掉，保存后按原值恢复）。
async function onAuthToggle() {
  const wasClearing = clearPassword.value
  clearPassword.value = false
  const pwd = config.value.password
  if (config.value.authEnabled && pwd) {
    const err = validatePassword(pwd)
    if (err) {
      config.value.authEnabled = false // 回滚开关，避免 UI 与后端状态不一致
      clearPassword.value = wasClearing
      toast.show(err, 'error')
      return
    }
  }
  if (!(await store.save(false))) {
    clearPassword.value = wasClearing
    return
  }
  clearPassword.value = wasClearing
  toast.show(t('settings_toggle_saved'), 'success')
}
</script>

<template>
  <div class="pt-3 sm:pt-4 pb-8 sm:pb-12 px-4 sm:px-8 max-w-6xl mx-auto">
    <!-- 页头（图标 + 标题 + 未保存标记 + 关于 + 保存按钮；标题栏按钮统一样式：小一号字号 + 细边框 + 不填充底色） -->
    <PageHeader sticky class="mb-3" :title="t('settings_title')" :icon="icons.settings">
      <!-- ② 类字段（需点保存才生效）改动后的常驻标记：toast 只停几秒，这个留到保存成功 -->
      <span v-if="unsaved" class="text-xs text-warning-ink flex-shrink-0">{{ t('settings_unsaved') }}</span>
      <button class="g-btn-secondary h-8 px-3 text-xs" @click="aboutVisible = true">{{ t('about') }}</button>
      <button class="g-btn-secondary h-8 px-3 text-xs" :disabled="loading" @click="submit()">{{ t('settings_save') }}</button>
    </PageHeader>

    <!-- 五个卡片：端口 / 运行环境 / 登录鉴权 / 加速设置 / 控制台设置。
         桌面固定两列（2×2：控制台设置卡片在桌面隐藏），窄屏沿用 .g-card-grid
         的自适应列数（手机为单列）。 -->
    <div class="g-card-grid g-card-grid-2 g-fade-in">
      <!-- ① 端口：dsh 端口 / 反代监听端口 -->
      <section class="g-card g-card-hover p-5 flex flex-col">
        <h2 class="font-display text-base font-semibold text-ink dark:text-white pb-3 mb-4 border-b border-line dark:border-[#2A2A32]">
          {{ t('settings_card_port') }}
        </h2>

        <div class="flex flex-col gap-4">
          <div>
            <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">{{ t('settings_dsh_port') }}</label>
            <input
              v-model.number="config.dshPort"
              type="number"
              :min="PORT_MIN"
              :max="PORT_MAX"
              autocomplete="off"
              :disabled="locked"
              class="g-input disabled:cursor-not-allowed"
              @change="onPendingChange"
            />
            <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('settings_dsh_port_hint') }}</p>
          </div>

          <!-- 反向代理监听端口（外部端口访问）：由 harness 自己监听，保存后即时重绑生效 -->
          <div>
            <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">{{ t('settings_proxy_port') }}</label>
            <input
              v-model.number="config.proxyPort"
              type="number"
              :min="PORT_MIN"
              :max="PORT_MAX"
              autocomplete="off"
              class="g-input"
              @change="onPendingChange"
            />
            <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('settings_proxy_port_hint') }}</p>
          </div>
        </div>
      </section>

      <!-- ② 运行环境：node 堆内存上限（含自动设置）+ 自定义环境变量开关 -->
      <section class="g-card g-card-hover p-5 flex flex-col">
        <h2 class="font-display text-base font-semibold text-ink dark:text-white pb-3 mb-4 border-b border-line dark:border-[#2A2A32]">
          {{ t('settings_card_node') }}
        </h2>

        <div class="flex flex-col gap-4">
          <!-- node 堆内存上限（MB，单位已在标签里说明，输入框内不再重复） -->
          <div>
            <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">
              {{ t('settings_dsh_mem_limit') }} <span class="text-ink-faint">{{ t('settings_dsh_mem_mb') }}</span>
            </label>
            <input
              v-model.number="memLimit"
              type="number"
              min="1"
              max="65536"
              autocomplete="off"
              :disabled="config.dshMemAuto"
              class="g-input disabled:cursor-not-allowed"
              @change="onPendingChange"
            />
            <!-- 输入框下的说明/告警（两者互斥）：
                 - 手动设置且过低：「<800」黄字提醒但不阻止保存，「<500」红字并阻止保存
                   （阻止逻辑在 store.save()，后端有同阈值校验兜底）；
                 - 其余情况：自动设置时说明当前上限由系统 node 决定，手动时给一般提示。 -->
            <p v-if="memLimitLevel === 'danger'" class="text-xs text-danger-ink mt-1.5">
              {{ t('settings_dsh_mem_too_low') }}
            </p>
            <p v-else-if="memLimitLevel === 'warn'" class="text-xs text-warning-ink mt-1.5">
              {{ t('settings_dsh_mem_warn') }}
            </p>
            <p v-else class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">
              {{ config.dshMemAuto ? t('settings_dsh_mem_auto_hint') : t('settings_dsh_mem_hint') }}
            </p>
            <!-- 自动设置开关：关闭时传 NODE_OPTIONS，由系统 node 自动分配内存 -->
            <div class="flex items-center justify-between gap-3 mt-3">
              <span class="text-sm text-ink dark:text-[#EDEDF0]">{{ t('settings_dsh_mem_auto') }}</span>
              <label class="relative inline-flex items-center cursor-pointer flex-shrink-0">
                <input type="checkbox" v-model="config.dshMemAuto" class="sr-only peer" @change="onMemAutoToggle">
                <span class="w-11 h-6 bg-[#E8E8EC] dark:bg-[#2A2A32] rounded-full peer peer-checked:bg-brand transition-colors"></span>
                <span class="absolute left-0.5 top-0.5 w-5 h-5 bg-white rounded-full transition-transform peer-checked:translate-x-5"></span>
              </label>
            </div>
          </div>

          <!-- 自定义环境变量：开关只决定 buildEnv 要不要注入；变量表由齿轮弹窗单独
               落盘（变量值加密，见 DshEnvDialog）。改完需点「保存配置」并重启 dsh 才生效。 -->
          <div class="pt-4 border-t border-line dark:border-[#2A2A32]">
            <div class="flex items-center justify-between gap-3">
              <span class="text-sm font-medium text-ink dark:text-[#EDEDF0]">{{ t('settings_dsh_env') }}</span>
              <div class="flex items-center gap-2 shrink-0">
                <button
                  class="g-btn-secondary !h-8 !w-8 !p-0"
                  :title="t('settings_dsh_env_edit')"
                  :aria-label="t('settings_dsh_env_edit')"
                  @click="envDialogOpen = true"
                >
                  <svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/></svg>
                </button>
                <label class="relative inline-flex items-center cursor-pointer select-none flex-shrink-0">
                  <input type="checkbox" v-model="config.dshEnvEnabled" class="sr-only peer" :aria-label="t('settings_dsh_env')" @change="onPendingChange">
                  <span class="w-11 h-6 bg-[#E8E8EC] dark:bg-[#2A2A32] rounded-full peer peer-checked:bg-brand transition-colors"></span>
                  <span class="absolute left-0.5 top-0.5 w-5 h-5 bg-white rounded-full transition-transform peer-checked:translate-x-5"></span>
                </label>
              </div>
            </div>
            <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('settings_dsh_env_hint') }}</p>
          </div>
        </div>
      </section>

      <!-- ③ 登录鉴权：开关 + 访问密码 + 登录有效期 -->
      <section class="g-card g-card-hover p-5 flex flex-col">
        <h2 class="font-display text-base font-semibold text-ink dark:text-white pb-3 mb-4 border-b border-line dark:border-[#2A2A32]">
          {{ t('settings_card_auth') }}
        </h2>

        <label class="flex items-center justify-between gap-3 cursor-pointer select-none">
          <span class="text-sm font-medium text-ink dark:text-[#EDEDF0]">{{ t('settings_enable_auth') }}</span>
          <span class="relative inline-flex items-center flex-shrink-0">
            <input type="checkbox" v-model="config.authEnabled" class="sr-only peer" @change="onAuthToggle">
            <span class="w-11 h-6 bg-[#E8E8EC] dark:bg-[#2A2A32] rounded-full peer peer-checked:bg-brand transition-colors"></span>
            <span class="absolute left-0.5 top-0.5 w-5 h-5 bg-white rounded-full transition-transform peer-checked:translate-x-5"></span>
          </span>
        </label>
        <!-- 开关说明：网关访问本就跳过鉴权；端口访问在局域网内可达，建议保持开启。 -->
        <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5 leading-relaxed">{{ t('settings_auth_gateway_hint') }}</p>

        <div class="mt-4">
          <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">
            {{ t('settings_password') }} <span class="text-ink-faint">{{ t('settings_password_hint') }}</span>
          </label>
          <div class="relative">
            <input
              :type="showPassword ? 'text' : 'password'"
              v-model="config.password"
              :placeholder="hasPassword ? t('settings_password_set_placeholder') : t('settings_password_placeholder')"
              autocomplete="new-password"
              class="g-input pr-10"
              :disabled="clearPassword"
              @change="onPendingChange"
            />
            <button
              type="button"
              @click="showPassword = !showPassword"
              class="absolute right-1.5 top-1/2 -translate-y-1/2 w-7 h-7 flex items-center justify-center rounded-md text-ink-soft dark:text-[#A6A6AD] hover:text-ink dark:hover:text-white hover:bg-black/5 dark:hover:bg-white/5 transition-colors"
              :title="showPassword ? t('settings_hide_password') : t('settings_show_password')"
            >
              <svg v-if="showPassword" xmlns="http://www.w3.org/2000/svg" class="w-4.5 h-4.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94"/><path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19"/><line x1="1" y1="1" x2="23" y2="23"/></svg>
              <svg v-else xmlns="http://www.w3.org/2000/svg" class="w-4.5 h-4.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>
            </button>
          </div>
          <label v-if="hasPassword" class="flex items-center gap-1.5 mt-1.5 text-xs text-ink-soft dark:text-[#A6A6AD] select-none">
            <input v-model="clearPassword" type="checkbox" @change="onPendingChange" />
            {{ t('settings_password_clear') }}
          </label>
          <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5 leading-relaxed">{{ t('settings_password_keep_hint') }}</p>
        </div>

        <!-- 登录有效期（小时，单位已在标签里说明，输入框内不再重复） -->
        <div class="mt-4">
          <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">
            {{ t('settings_auth_ttl') }} <span class="text-ink-faint">{{ t('settings_auth_ttl_hour') }}</span>
          </label>
          <input
            v-model.number="config.authTTLHours"
            type="number"
            min="1"
            max="720"
            step="1"
            autocomplete="off"
            class="g-input"
            @change="onPendingChange"
          />
          <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">
            {{ t('settings_auth_ttl_hint') }}
          </p>
        </div>
      </section>

      <!-- ④ 加速设置：「代理dsh」开关 + 代理地址（开启时显示）+ npm 镜像源。
           位置在「登录鉴权」之后（用户指定的卡片顺序）。 -->
      <section class="g-card g-card-hover p-5 flex flex-col">
        <h2 class="font-display text-base font-semibold text-ink dark:text-white pb-3 mb-4 border-b border-line dark:border-[#2A2A32]">
          {{ t('settings_card_proxy') }}
        </h2>

        <label class="flex items-center justify-between gap-3 cursor-pointer select-none">
          <span class="text-sm font-medium text-ink dark:text-[#EDEDF0]">{{ t('settings_enable_proxy') }}</span>
          <span class="relative inline-flex items-center flex-shrink-0">
            <input type="checkbox" v-model="config.proxyEnabled" class="sr-only peer" @change="onProxyToggle">
            <span class="w-11 h-6 bg-[#E8E8EC] dark:bg-[#2A2A32] rounded-full peer peer-checked:bg-brand transition-colors"></span>
            <span class="absolute left-0.5 top-0.5 w-5 h-5 bg-white rounded-full transition-transform peer-checked:translate-x-5"></span>
          </span>
        </label>
        <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('settings_enable_proxy_hint') }}</p>

        <!-- 代理地址：只在「代理dsh」开启时显示。
             dsh 版本安装与插件市场安装都是直连 npm 镜像源，不受这个开关影响。 -->
        <div v-if="config.proxyEnabled" class="mt-4">
          <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">{{ t('settings_proxy_addr') }}</label>
          <input v-model="config.proxyAddr" :placeholder="t('settings_proxy_addr')" class="g-input" autocomplete="off" @change="onPendingChange" />
          <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('settings_proxy_hint') }}</p>
        </div>

        <!-- 「加速dsh」：把选中的源以环境变量注入 dsh，dsh 派生的 pnpm / npm
             （插件安装、市场内安装、agent 在项目里执行的 npm 命令）随之走镜像。
             默认开启；它是 dsh 启动时下发的环境变量，改完需重启 dsh。 -->
        <label class="flex items-center justify-between gap-3 cursor-pointer select-none mt-4">
          <span class="text-sm font-medium text-ink dark:text-[#EDEDF0]">{{ t('settings_npm_env') }}</span>
          <span class="relative inline-flex items-center flex-shrink-0">
            <input type="checkbox" v-model="config.npmEnvEnabled" class="sr-only peer" @change="onNpmEnvToggle">
            <span class="w-11 h-6 bg-[#E8E8EC] dark:bg-[#2A2A32] rounded-full peer peer-checked:bg-brand transition-colors"></span>
            <span class="absolute left-0.5 top-0.5 w-5 h-5 bg-white rounded-full transition-transform peer-checked:translate-x-5"></span>
          </span>
        </label>
        <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('settings_npm_env_hint') }}</p>

        <!-- npm 镜像源：dsh 服务与两个受管插件（市场 / 增强插件）的安装、更新与版本检测
             都使用这里选中的源（只用所选源，失败会提示换源）。改完需点「保存配置」才落盘生效。
             它和代理无关，所以不放在 v-if="config.proxyEnabled" 里面。 -->
        <div class="mt-4">
          <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">{{ t('settings_npm_registry') }}</label>
          <select v-model="config.npmRegistry" class="g-input" @change="onPendingChange">
            <option v-for="opt in npmRegistryOptions" :key="opt.value" :value="opt.value">{{ t(opt.label) }}</option>
          </select>
          <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('settings_npm_registry_hint') }}</p>
        </div>
      </section>

      <!-- ⑤ 控制台设置：主题 / 语言 / 显示 DeepSeek 账号卡片（都只存浏览器 localStorage）。
           只在移动端（<md，左侧边栏被隐藏时）显示：桌面端的主题/语言入口在侧边栏底部，
           这里再摆一份是重复的；「显示 DeepSeek 账号卡片」本身也只对移动端有意义
           （桌面端恒显示该卡片，见 OverviewView）。断点与侧边栏的 `hidden md:flex`
           严格互补，别改用 useMobileLayout —— 那是「触屏/窄视口」判据，iPad 横屏会同时
           出现侧边栏和本卡片。 -->
      <section class="g-card g-card-hover p-5 flex flex-col md:hidden">
        <h2 class="font-display text-base font-semibold text-ink dark:text-white pb-3 mb-4 border-b border-line dark:border-[#2A2A32]">
          {{ t('console_title') }}
        </h2>

        <div class="flex flex-col gap-4">
          <div>
            <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">{{ t('console_theme') }}</label>
            <select v-model="themeMode" @change="onThemeChange" class="g-input">
              <option value="light">{{ t('theme_light') }}</option>
              <option value="dark">{{ t('theme_dark') }}</option>
              <option value="system">{{ t('theme_system') }}</option>
            </select>
          </div>
          <div>
            <label class="block text-sm text-ink-soft dark:text-[#A6A6AD] mb-1.5">{{ t('console_language') }}</label>
            <select v-model="localePref" @change="onLanguageChange" class="g-input">
              <option value="auto">{{ t('lang_auto') }}</option>
              <option value="zh">{{ t('lang_zh') }}</option>
              <option value="en">{{ t('lang_en') }}</option>
            </select>
            <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('lang_auto_hint') }}</p>
          </div>
          <!-- 概览页「DeepSeek 账号」卡片的显隐（只作用于移动端；桌面端恒显示）。
               与主题/语言同类：只写 localStorage、即时生效，不经过「保存配置」。 -->
          <div>
            <div class="flex items-center justify-between gap-3">
              <span class="text-sm text-ink-soft dark:text-[#A6A6AD]">{{ t('console_show_account_card') }}</span>
              <label class="relative inline-flex items-center cursor-pointer select-none flex-shrink-0">
                <input
                  v-model="showAccountCard"
                  type="checkbox"
                  class="sr-only peer"
                  :aria-label="t('console_show_account_card')"
                >
                <span class="w-11 h-6 bg-[#E8E8EC] dark:bg-[#2A2A32] rounded-full peer peer-checked:bg-brand transition-colors"></span>
                <span class="absolute left-0.5 top-0.5 w-5 h-5 bg-white rounded-full transition-transform peer-checked:translate-x-5"></span>
              </label>
            </div>
            <p class="text-xs text-ink-faint dark:text-[#8A8A92] mt-1.5">{{ t('console_show_account_card_hint') }}</p>
          </div>
        </div>
      </section>
    </div>

    <!-- 自定义环境变量弹窗：变量表由它自己落盘（变量值加密）；开关仍走设置页的「保存配置」 -->
    <DshEnvDialog v-model:visible="envDialogOpen" @saved="onDshEnvSaved" />

    <!-- 关于弹窗 -->
    <AboutDialog v-model:visible="aboutVisible" />
  </div>
</template>
