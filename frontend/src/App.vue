<script setup lang="ts">
import { RouterView, useRoute } from 'vue-router'
import { computed, ref, watch, onMounted, onBeforeUnmount } from 'vue'
import { useTheme } from '@/composables/useTheme'
import { useI18n } from '@/composables/useI18n'
import { useKeyboardInset } from '@/composables/useKeyboardInset'
import Toast from '@/components/Toast.vue'
import { useRuntimeStore } from '@/stores/runtime'
import { useToastStore } from '@/stores/toast'
import router from './router'
import { icons } from '@/utils/icons'

const route = useRoute()
const { t, locale, localePref, setLocalePref } = useI18n()
const { themeMode, cycleTheme } = useTheme() // 初始化/跟随系统主题 + 侧边栏主题切换

// 软键盘遮挡量（--kb-inset）：底部导航栏与终端页据此抬到键盘之上，
// 否则固定底栏会停在键盘背后（见 composable 内的说明）。
useKeyboardInset()

// 侧边栏折叠状态。localStorage 在隐私模式 / 被禁用的 WebView 里连读都会抛错：
// 这里必须兜住，否则 setup 阶段直接抛异常，整个控制台白屏（主题与语言已各自兜过）。
function readSidebarCollapsed(): boolean {
  try {
    return localStorage.getItem('sidebar-collapsed') === 'true'
  } catch {
    return false
  }
}
const collapsed = ref(readSidebarCollapsed())
watch(collapsed, (val) => {
  try {
    localStorage.setItem('sidebar-collapsed', String(val))
  } catch {
    /* 隐私模式：本次会话内仍然生效 */
  }
})

const toggleCollapse = () => {
  collapsed.value = !collapsed.value
}

// 托管 Node.js 未安装时进入控制台就提示先安装（运行时页是安装入口）。
const runtimeStore = useRuntimeStore()
const toast = useToastStore()
function notifyMissingRuntime() {
  runtimeStore.load().then(() => {
    if (runtimeStore.node && !runtimeStore.node.installed) {
      toast.show(t('runtime_node_missing_toast'), 'error', 6000)
    }
  }).catch(() => {})
}

// 导航项：label 用 i18n 翻译。用 as const 固定 icon 为字面量联合类型，
// 模板里 icons[item.icon] 才能被 vue-tsc 正确推导（否则 icon 退化为 string）。
const allNav = [
  { name: 'overview', labelKey: 'nav_overview', icon: 'overview' },
  { name: 'settings', labelKey: 'nav_settings', icon: 'settings' },
  { name: 'runtime', labelKey: 'nav_runtime', icon: 'runtime' },
  { name: 'directory', labelKey: 'nav_directory', icon: 'folder' },
  { name: 'plugins', labelKey: 'nav_plugins', icon: 'plugin' },
  { name: 'mcp', labelKey: 'nav_mcp', icon: 'mcp' },
  { name: 'terminal', labelKey: 'nav_terminal', icon: 'terminal' },
  { name: 'logs', labelKey: 'nav_logs', icon: 'logs' }
] as const

// 终端功能可在编译期整体剔除（TERMINAL=0，见 vite.config.ts）：入口一并消失，
// 产物里也没有终端页/xterm。其余页面不在这次构建里时照旧。
const nav = allNav.filter((item) => item.name !== 'terminal' || __TERMINAL_ENABLED__)

// 当前子页面：优先 URL 查询参数，否则固定为概览页。
// 「打开时的默认页面」设置已移除：控制台打开就是概览，页面切换只走 ?view=。
const current = computed(() => {
  const q = typeof route.query.view === 'string' ? route.query.view : ''
  if (q && nav.some((n) => n.name === q)) return q
  return 'overview'
})

// 控制台 HTML 标题随子页面切换动态显示（只显示子页面标题，如“概览/设置”，无前缀）
watch(
  [current, () => locale.value],
  () => {
    const item = nav.find((n) => n.name === current.value)
    document.title = item ? t(item.labelKey) : ''
  },
  { immediate: true }
)

// 子页面统一在 / 路径下通过 ?view= 切换；用 replace 避免产生历史记录。
function navigate(name: string) {
  router.replace({ path: '/', query: { view: name } })
}

let appliedDefault = false
// URL 未指定子页面时补上 ?view=overview（让地址栏始终反映当前子页面）。
// 必须等 `router.isReady()` 再判断：初始导航（含子页面懒加载 chunk）解析完成之前
// `route.query` 还是 START_LOCATION 的空 Query —— 那时判断会把 `?view=logs`
// 这类直达链接（含 /logs、/terminal 旧路径的 302 目标）覆盖成概览。
// isReady() 在初始导航失败时会 reject（chunk 取不到等），那种情况下保持现状即可，别抛未处理拒绝。
function applyDefaultView() {
  if (appliedDefault) return
  appliedDefault = true
  if (!route.query.view) {
    router.replace({ path: '/', query: { view: 'overview' } })
  }
}

// ===== 图标：统一放在 utils/icons.ts（侧边栏与子页面标题栏共用同一套） =====

// 主题图标与提示文案随当前模式变化：light=太阳 / dark=月亮 / system=显示器
const themeIcon = computed(() =>
  themeMode.value === 'dark' ? icons.moon : themeMode.value === 'light' ? icons.sun : icons.monitor
)
// 用一张字面量表把 ThemeMode 映射到 i18n key：`'theme_' + mode` 会被 TS 推成 string，
// 在 t() 收窄为 I18nKey 之后无法通过类型检查。
const THEME_TITLE_KEYS = {
  light: 'theme_light',
  dark: 'theme_dark',
  system: 'theme_system'
} as const
const themeTitle = computed(() => t(THEME_TITLE_KEYS[themeMode.value]))

// 语言切换：与主题按钮同构，点击在 自动 → 中文 → English 之间循环
// （与设置页的语言下拉共享同一份偏好）。自动档下 locale 是判定结果，label 里一并显示。
const LANG_CYCLE = ['auto', 'zh', 'en'] as const
function cycleLanguage() {
  const i = LANG_CYCLE.indexOf(localePref.value)
  setLocalePref(LANG_CYCLE[(i + 1) % LANG_CYCLE.length])
}
// 语言提示文案：显式选择时就是语言名，自动档说明「跟随浏览器」并带上判定结果
const languageTitle = computed(() => {
  if (localePref.value !== 'auto') return t(locale.value === 'zh' ? 'lang_zh' : 'lang_en')
  return `${t('lang_auto')} · ${t(locale.value === 'zh' ? 'lang_zh' : 'lang_en')}`
})
// 悬停提示：自动档解释判定规则，显式选择时与标签一致
const languageTooltip = computed(() =>
  localePref.value === 'auto' ? t('lang_auto_hint') : languageTitle.value
)

// 阻止浏览器后退/滑动返回切换子页面
onMounted(() => {
  // 打开时一律先到概览页；带 ?view= 的直达链接由 current/applyDefaultView 保留。
  router.isReady().then(applyDefaultView, () => {})
  notifyMissingRuntime()

  // 用 replace 切换子页面，URL 始终保持在 / 路径下；兜底处理浏览器后退/手势，
  // 若触发 popstate 则把当前子页面重新压回，阻断切页
  const blockBack = () => {
    router.replace({ path: '/', query: { view: current.value } })
  }
  window.addEventListener('popstate', blockBack)
  onBeforeUnmount(() => {
    window.removeEventListener('popstate', blockBack)
  })

  // 全局禁止鼠标「按住拖动」触发原生拖拽：控制台是应用式 UI，拖动任何东西都不该冒出
  // 浏览器的半透明拖拽快照（最典型的是拖内联 SVG 图标 —— Chromium 把内联 <svg> 当图片
  // 一样可拖，而整个控制台到处是 v-html 注入的图标）。这里在**捕获阶段**拦掉 dragstart，
  // 比逐个元素写 draggable="false" 可靠：新加的元素自动生效。
  //
  // 只拦 dragstart，不碰 dragover/drop —— 从系统里拖文件进页面（将来若做拖放上传）不受影响；
  // 将来要加拖拽排序之类的功能，给对应元素标上 data-allow-drag 即可放行。
  const blockDrag = (ev: DragEvent) => {
    const target = ev.target as HTMLElement | null
    if (target && typeof target.closest === 'function' && target.closest('[data-allow-drag]')) return
    ev.preventDefault()
  }
  document.addEventListener('dragstart', blockDrag, true)
  onBeforeUnmount(() => {
    document.removeEventListener('dragstart', blockDrag, true)
  })
})
</script>

<template>
  <div class="min-h-screen bg-bg dark:bg-[#0B0B0F] text-ink dark:text-[#EDEDF0] transition-colors">
    <Toast />
    <!-- ===== 桌面端：左侧边栏 (md 及以上) =====
         浮动圆角面板（与页面留出边距），宽度在 w-16 / w-60 之间过渡折叠。
         折叠动效统一走「图标不动、文字用 max-w + opacity 收起」：
         直接 v-if 掉文字会让宽度骤变、文字闪现，这里改用可过渡的最大宽度。
         上边距刻意是 16px（mt-4，不是 my-3）：子页面外壳用 `pt-3 sm:pt-4`，
         桌面端顶栏卡片距视口顶 16px，侧栏只在 md+ 出现、读到的正是 pt-4 ——
         两边取同一个值，两块卡片的顶边才齐平（12px 会差 4px，肉眼一眼能看出）。 -->
    <aside
      class="hidden md:flex fixed inset-y-0 left-0 mt-4 mb-3 ml-3 bg-surface dark:bg-[#111115] border border-line dark:border-[#2A2A32] rounded-2xl shadow-card flex-col z-10 overflow-hidden transition-all duration-300"
      :class="collapsed ? 'w-16' : 'w-60'">

      <!-- 顶部：Logo + 标题（整行可点击折叠/展开），右侧箭头仅在展开时出现 -->
      <div class="flex items-center gap-1 px-2 h-14 shrink-0 border-b border-line dark:border-[#2A2A32]">
        <button
          @click="toggleCollapse"
          class="flex items-center min-w-0 flex-1 rounded-xl py-2 transition-all duration-300 hover:bg-black/5 dark:hover:bg-white/5 group"
          :class="collapsed ? 'justify-center px-1' : 'justify-start px-1.5'"
          :title="collapsed ? t('sidebar_expand') : t('sidebar_collapse')"
        >
          <!-- 「展开/折叠」按钮的图标：鲸鱼（icons.whale，自带配色，父级的 text-* 不影响它）。
               源 SVG 带 800px 固定尺寸，已去掉并改为由这里的 w-6 h-6（24px）控制 ——
               在 32px 的圆角方框里留出呼吸感，与导航图标（20px）比例协调。 -->
          <span
            class="w-8 h-8 rounded-xl bg-brand/10 flex items-center justify-center shrink-0 transition-transform duration-500 group-hover:scale-110"
          >
            <span class="w-6 h-6 inline-block" v-html="icons.whale"></span>
          </span>
          <span
            class="font-display text-sm font-semibold whitespace-nowrap overflow-hidden text-ink dark:text-white transition-all duration-300 ease-in-out"
            :class="collapsed ? 'opacity-0 max-w-0 ml-0' : 'opacity-100 max-w-[8rem] ml-2.5'"
          >Harness</span>
        </button>
        <button
          v-if="!collapsed"
          @click="toggleCollapse"
          class="w-7 h-7 shrink-0 rounded-lg flex items-center justify-center text-ink-soft dark:text-[#A6A6AD] hover:text-ink dark:hover:text-white hover:bg-black/5 dark:hover:bg-white/5 transition-all"
          :title="t('sidebar_collapse')"
          v-html="icons.chevronLeft"
        ></button>
      </div>

      <!-- 导航链接：展开时左对齐 + 悬停右移，折叠时图标居中 + 悬停放大 -->
      <nav class="flex-1 min-h-0 overflow-y-auto flex flex-col gap-1 p-2">
        <button v-for="item in nav" :key="item.name" @click="navigate(item.name)"
          class="w-full flex items-center rounded-xl text-sm font-medium transition-all duration-300 active:scale-95"
          :class="[
            current === item.name
              ? 'bg-brand text-white shadow-glow font-semibold'
              : 'text-ink-soft dark:text-[#A6A6AD] hover:bg-black/5 dark:hover:bg-white/5 hover:text-ink dark:hover:text-white',
            collapsed ? 'px-2.5 py-2 justify-center hover:scale-105' : 'px-3.5 py-2.5 justify-start hover:translate-x-1'
          ]" :title="t(item.labelKey)" :aria-label="t(item.labelKey)">
          <span class="w-5 h-5 flex-shrink-0 inline-block" v-html="icons[item.icon]"></span>
          <span
            class="whitespace-nowrap overflow-hidden transition-all duration-300 ease-in-out"
            :class="collapsed ? 'opacity-0 max-w-0 ml-0' : 'opacity-100 max-w-[8rem] ml-3'"
          >{{ t(item.labelKey) }}</span>
        </button>
      </nav>

      <!-- 底部：主题 / 语言（展开时左右并排，折叠时上下堆叠；文字同样用 max-w 过渡收起）。
           按钮上直接显示当前选择：浅色 / 深色 / 跟随系统，中文 / English（title 同值）。 -->
      <div class="border-t border-line dark:border-[#2A2A32] p-2 shrink-0">
        <div class="flex w-full transition-all duration-300"
          :class="collapsed ? 'flex-col items-center gap-1.5' : 'flex-row gap-2'">
          <button
            class="flex items-center justify-center rounded-xl bg-black/[0.03] dark:bg-white/[0.06] text-ink-soft dark:text-[#A6A6AD] hover:text-ink dark:hover:text-white hover:bg-black/5 dark:hover:bg-white/10 transition-all duration-300 active:scale-95 group overflow-hidden"
            :class="collapsed ? 'w-10 h-10' : 'flex-1 h-10 px-2.5'"
            :title="themeTitle"
            @click="cycleTheme">
            <span class="w-5 h-5 flex-shrink-0 inline-block transition-transform duration-300 group-hover:scale-110 group-hover:rotate-12" v-html="themeIcon"></span>
            <span
              class="text-xs font-medium whitespace-nowrap overflow-hidden transition-all duration-300 ease-in-out"
              :class="collapsed ? 'opacity-0 max-w-0 ml-0' : 'opacity-100 max-w-[5rem] ml-2'"
            >{{ themeTitle }}</span>
          </button>
          <button
            class="flex items-center justify-center rounded-xl bg-black/[0.03] dark:bg-white/[0.06] text-ink-soft dark:text-[#A6A6AD] hover:text-ink dark:hover:text-white hover:bg-black/5 dark:hover:bg-white/10 transition-all duration-300 active:scale-95 group overflow-hidden"
            :class="collapsed ? 'w-10 h-10' : 'flex-1 h-10 px-2.5'"
            :title="languageTooltip"
            @click="cycleLanguage">
            <span class="w-5 h-5 flex-shrink-0 inline-block transition-transform duration-300 group-hover:scale-110 group-hover:-rotate-12" v-html="icons.globe"></span>
            <span
              class="text-xs font-medium whitespace-nowrap overflow-hidden transition-all duration-300 ease-in-out"
              :class="collapsed ? 'opacity-0 max-w-0 ml-0' : 'opacity-100 max-w-[5rem] ml-2'"
            >{{ languageTitle }}</span>
          </button>
        </div>
      </div>
    </aside>

    <!-- ===== 移动端：底部导航栏 (小于 md) =====
         每项是「图标 + 下方标签」的竖排：标签 11px（text-[11px]），20px 图标 + 2px 间隙
         + 15px 行高 ≈ 37px，48px 按钮内仍有余量 —— 加标签**不需要**抬高底栏，也就不会
         牵动 main / 终端页那条 `100dvh - var(--bottom-nav-h)` 算式。图标与标签比桌面侧栏
         略小一档，让 8 项在 320px 窄屏上也能各占一格、不被省略号截断。
         box-sizing: border-box 下 padding-bottom 由安全区吃掉，内容仍居中在安全区之上；
         左右安全区（横屏刘海）一并留出，避免图标贴边或被遮挡。
         **宽度用 flex-auto**（不再固定 w-12）：按钮先按内容占位、余量再均分。8 项时
         最窄的 320px 机型每项只剩约 36px，因此标签压到 11px + `tracking-tight`（0.025em），
         图标同步缩到 20px，全名在中文下仍能放下；375px 上每项还能再分到 ~10px 的余量。
         万一某平台字体更宽，`min-w-0` + `truncate` 让超出的那一项以省略号收尾，全名
         仍在 `title` / `aria-label` 上。
         间距 gap-1（sm 以上 18px）：再压到 2px 以内八个标签会连成一串，反而更难读。
         bottom 恒为 0：底栏必须稳稳贴底 —— 拖动页面时地址栏伸缩会让视口高度变化，
         一旦拿视口量当偏移量，底栏就会上下乱窜。键盘弹起时整条底栏由 style.css 的
         html[data-kb] 规则隐去，终端页改为贴合键盘（功能键栏落在键盘顶边）。 -->
    <nav
      class="mobile-bottom-nav flex md:hidden fixed bottom-0 left-0 right-0 bg-surface dark:bg-[#111115] border-t border-line dark:border-[#2A2A32] items-center justify-center z-10 gap-1 sm:gap-[18px]"
      style="height: var(--bottom-nav-h); padding-left: calc(env(safe-area-inset-left) + 0.25rem); padding-right: calc(env(safe-area-inset-right) + 0.25rem); padding-bottom: env(safe-area-inset-bottom);">
      <button v-for="item in nav" :key="item.name" @click="navigate(item.name)"
        class="flex flex-auto min-w-0 h-12 flex-col items-center justify-center gap-0.5 rounded-lg transition-all duration-200 active:scale-90 cursor-pointer"
        :class="current === item.name ? 'text-brand scale-105' : 'text-ink-soft dark:text-[#A6A6AD] hover:bg-black/5 dark:hover:bg-white/5'"
        :title="t(item.labelKey)" :aria-label="t(item.labelKey)">
        <span class="w-5 h-5 inline-block shrink-0" v-html="icons[item.icon]"></span>
        <span class="w-full text-center text-[11px] leading-tight tracking-tight truncate">{{ t(item.labelKey) }}</span>
      </button>
    </nav>

    <!-- ===== 主内容区域（使用 KeepAlive 缓存终端组件） =====
         移动端（<md）这里是**页面唯一的滚动容器**：高度 = 可视视口高 − 底栏占用高度、
         `overflow-y: auto`。原因是滚动条归属滚动容器 —— 若仍让文档滚动，滚动条贯穿整个
         视口，滑到底时（overlay 滚动条同样）会压在 fixed 底栏上；把滚动收进底栏上沿后，
         滚动条自然止于底栏上方。配套约束：
           · `100dvh` 与 LogView / TerminalView 自算高度的式子保持一致（键盘弹起时
             --bottom-nav-h 归零，main 随之变成整屏）；
           · 底部预留只剩键盘遮挡高度（--kb-inset）—— 移动端内容不再压在底栏下面，
             不需要再为底栏留白；
           · [data-scroll-lock] 是给 useBodyScrollLock 的锚点：弹窗打开时要连它一起冻住
             （锁文档对元素级滚动容器无效）；桌面端 main 是 overflow: visible，会被跳过；
           · 桌面端（md 起）恢复文档滚动：h-auto + overflow-visible。
         左侧留白 = 侧边栏左边距(0.75rem) + 侧边栏宽度 + 间隙(0.75rem)：展开 16.5rem、
         折叠 5.5rem，与 aside 的 w-60 / w-16 严格对应，两侧必须同步改。 -->
    <main
      data-scroll-lock
      class="pl-0 h-[calc(100dvh_-_var(--bottom-nav-h))] overflow-y-auto pb-[var(--kb-inset,0px)] md:h-auto md:overflow-visible md:pb-0 transition-all duration-300"
      :class="collapsed ? 'md:pl-[5.5rem]' : 'md:pl-[16.5rem]'"
    >
      <KeepAlive>
        <RouterView />
      </KeepAlive>
    </main>
  </div>
</template>
