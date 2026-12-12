import { ref, type Ref } from 'vue'

export type Locale = 'zh' | 'en'
// 语言偏好：auto = 跟随浏览器/访问环境（默认），其余是用户显式选择。
// 注意 `locale` 始终是**解析后**的实际语言，`localePref` 才是用户选的那一档 ——
// 界面语言、后端接口的 lang 参数、<html lang> 都读 `locale`，别读 pref。
export type LocalePref = 'auto' | Locale

// 语言偏好只保存在本浏览器（localStorage），不随设置持久化到后端。
const LOCALE_KEY = 'console-language'

export function isLocale(v: string): v is Locale {
  return v === 'zh' || v === 'en'
}

function isLocalePref(v: string): v is LocalePref {
  return v === 'auto' || isLocale(v)
}

// 自动档的判定：浏览器（或 WebView / 系统）首选语言是中文就中文，其余一律英文。
// 只看首选语言（`navigator.languages[0]`）—— 列表里排第二的 zh 说明用户优先要英文。
// 拿不到 navigator（老 WebView / 被禁用）时按中文处理：本控制台面向中文用户，
// 「检测不出来」不等于「不是中文」，别把它当成英文环境的证据。
export function detectLocale(): Locale {
  const nav = typeof navigator === 'undefined' ? undefined : navigator
  const first = nav?.languages?.length ? nav.languages[0] : nav?.language
  const primary = (first || '').toLowerCase()
  if (!primary) return 'zh'
  return primary === 'zh' || primary.startsWith('zh-') ? 'zh' : 'en'
}

function resolveLocale(p: LocalePref): Locale {
  return p === 'auto' ? detectLocale() : p
}

function readStoredPref(): LocalePref {
  try {
    const v = localStorage.getItem(LOCALE_KEY)
    // 没存过（新装）或存了无法识别的值：走自动档。
    // 老版本存的是 'zh' / 'en'，含义不变，照旧当作显式选择。
    return isLocalePref(v || '') ? (v as LocalePref) : 'auto'
  } catch {
    // 隐私模式 / localStorage 被禁用：用自动档（仍能按 navigator 判定），不影响应用启动。
    return 'auto'
  }
}

// 语言偏好与当前语言（模块级共享，reactive）
const localePref = ref<LocalePref>(readStoredPref()) as Ref<LocalePref>
const locale = ref<Locale>(resolveLocale(localePref.value)) as Ref<Locale>

// <html lang> 跟随界面语言：读屏器、连字符与浏览器翻译都依赖它。
// 首屏由 index.html 的内联脚本先设，这里负责启动时对齐与切换时更新。
function applyDocumentLang(l: Locale) {
  if (typeof document !== 'undefined') {
    document.documentElement.lang = l === 'en' ? 'en' : 'zh-CN'
  }
}
applyDocumentLang(locale.value)

const zh = {
  // 导航
  nav_overview: '概览',
  nav_settings: '设置',
  nav_directory: '目录',
  nav_plugins: '插件',
  nav_terminal: '终端',
  nav_logs: '日志',
  nav_theme: '主题',
  // 通用兜底：接口失败但没有可翻译的 code 时用
  visitor_kicked_fallback: '已注销该访客',
  common_op_failed: '操作失败',
  err_reset_profiles_failed: 'profiles 目录删除失败',
  sidebar_expand: '展开',
  sidebar_collapse: '折叠',
  theme_light: '浅色',
  theme_dark: '深色',
  theme_system: '跟随系统',

  // 设置页
  settings_title: '设置',
  settings_save: '保存配置',
  // ② 类字段（改完必须点保存才落盘/生效）改动后的统一提示：toast + 标题栏常驻标记
  settings_need_save: '修改后需点击右上角「保存配置」才生效',
  settings_unsaved: '有未保存的修改',
  settings_enable_proxy: '代理dsh',
  settings_enable_proxy_hint: 'dsh 使用 git 等工具超时时可开启代理',
  settings_proxy_addr: '代理地址',
  settings_proxy_hint: '仅支持 http 代理',
  settings_npm_registry: 'pnpm/npm 镜像源',
  settings_npm_registry_hint: '加速 dsh 和插件的安装',
  settings_npm_env: '加速dsh',
  settings_npm_env_hint: '镜像源注入环境变量，会覆盖 .npmrc 里的 registry',
  settings_npm_registry_aliyun: '阿里云',
  settings_npm_registry_tencent: '腾讯云',
  settings_npm_registry_huawei: '华为云',
  settings_npm_registry_official: '官方源',
  settings_dsh_port: 'dsh 端口',
  settings_dsh_port_hint: '停止 dsh 服务后修改',
  settings_proxy_port: '反代监听端口',
  settings_proxy_port_hint: '飞牛入口已切换至网关访问，此设置为外部端口访问；未适配子路径的插件，可通过端口访问使用',
  // 可配置端口范围与 backend/config.go 的 minListenPort/maxListenPort（1025-65535）一致：
  // <1025 是特权端口，应用以自身 uid 运行绑不上；参数由调用方注入，避免两处写死数字。
  settings_port_invalid: '端口必须是 {min}-{max} 之间的整数',
  settings_port_same: '反代监听端口不能与 dsh 端口相同',
  settings_enable_auth: '启用登录鉴权',
  settings_auth_gateway_hint: '从飞牛网关访问会跳过登录鉴权；端口访问建议开启鉴权。',
  settings_password: '访问密码',
  settings_password_hint: '(≥8位，含字母/数字/标点)',
  settings_password_placeholder: '留空则鉴权不生效',
  settings_auth_ttl: '登录有效期',
  settings_auth_ttl_hour: '(小时)',
  settings_auth_ttl_hint: '默认 4 小时，超时需重新登录',
  settings_dsh_mem_limit: 'node堆内存上限',
  settings_dsh_mem_mb: '(MB)',
  settings_dsh_mem_hint: '仅在 node 堆内存不足时适当增大',
  settings_dsh_mem_warn: '堆内存上限较低，dsh 可能无法稳定运行',
  settings_dsh_mem_too_low: '堆内存上限过低，请增大分配',
  settings_dsh_mem_auto: '自动设置',
  settings_dsh_mem_auto_hint: '当前自动分配的堆内存上限，如 dsh 内存占用接近上限，建议手动增大上限避免频繁 GC',
  settings_show_password: '显示密码',
  settings_hide_password: '隐藏密码',
  // 设置页标题栏「关于」按钮 + 弹窗（按钮在「保存配置」左侧）
  about: '关于',
  about_title: 'Harness 控制台',
  about_github: 'Github 仓库',
  about_credits: '鸣谢',
  about_features: '特性',
  // 关于弹窗特性介绍（按类别分组，条目为简短词组）
  about_group_runtime: '运行与维护',
  about_group_access: '访问与安全',
  about_group_tools: '扩展与工具',
  about_feature_lifecycle: '生命周期管理',
  about_feature_monitor: 'CPU / 内存实时监控',
  about_feature_update: 'dsh 多版本管理与插件更新',
  about_feature_auth: '登录鉴权与会话管理',
  about_feature_account: 'DeepSeek 官方账号登录与多账号切换',
  about_feature_secrets: '账号库与快捷指令加密存储',
  about_feature_proxy: 'HTTP 代理支持',
  about_feature_dirs: '目录授权与文件管理器',
  about_feature_backup: 'dsh 数据备份与恢复',
  about_feature_plugins: '插件管理与插件市场',
  about_feature_terminal: 'Web 终端与快捷指令',
  about_feature_logs: '实时日志与导出',
  about_feature_console: '主题 / 语言',
  about_credits_pre: '感谢 DeepSeek-V4、DeepSeek Harness 与 ',
  about_credits_suf: ' 提供的技术支持',
  // 设置页卡片标题（五个卡片：加速设置 / 端口 / 运行环境 / 登录鉴权 / 控制台设置）
  settings_card_proxy: '加速设置',
  settings_card_port: '端口',
  settings_card_node: '运行环境',
  settings_card_auth: '登录鉴权',
  // 运行环境卡片：自定义环境变量（开关 + 齿轮打开弹窗）
  settings_dsh_env: '自定义环境变量',
  settings_dsh_env_hint: '为 dsh 进程注入额外环境变量',
  settings_dsh_env_edit: '编辑环境变量',
  // 自定义环境变量弹窗
  dsh_env_title: '自定义环境变量',
  dsh_env_name: '变量名',
  dsh_env_value: '变量值',
  dsh_env_add: '新增变量',
  dsh_env_delete: '删除变量',
  dsh_env_empty: '还没有自定义环境变量',
  dsh_env_loading: '加载中…',
  dsh_env_load_failed: '加载自定义环境变量失败',
  dsh_env_save_failed: '保存自定义环境变量失败',
  dsh_env_retry: '重试',
  dsh_env_name_required: '请填写变量名',
  dsh_env_name_invalid: '变量名只能包含字母、数字、下划线，且不能以数字开头',
  dsh_env_name_reserved: '「{name}」是保留变量名，不能自定义',
  dsh_env_duplicate: '变量名「{name}」重复',
  dsh_env_too_many: '最多只能添加 {max} 个变量',
  dsh_env_value_too_long: '变量值过长（最多 {max} 字节）',
  dsh_env_value_invalid: '变量值包含非法字符',
  dsh_env_saving: '保存中…',
  dsh_env_save: '保存',
  dsh_env_cancel: '取消',
  dsh_env_saved_plain: '自定义环境变量已保存',
  dsh_env_saved_enable: '已保存；开启「自定义环境变量」并点「保存配置」后，重启 dsh 生效',
  dsh_env_saved_apply: '已保存；点「保存配置」并重启 dsh 后生效',
  // 控制台设置
  console_title: '控制台设置',
  console_theme: '主题',
  console_language: '语言',
  // 移动端概览页「DeepSeek 账号」卡片的显隐（只存本浏览器，不影响登录状态）
  console_show_account_card: '显示 DeepSeek 账号卡片',
  console_show_account_card_hint: '关闭后仅隐藏移动端概览页的这张卡片，不影响登录状态与账号数据；偏好只保存在本浏览器',
  lang_zh: '中文',
  lang_en: 'English',
  // 自动档：跟随浏览器/访问环境语言（中文环境中文，其余英文）。新装默认这一档。
  lang_auto: '自动',
  lang_auto_hint: '跟随浏览器语言：中文环境显示中文，其余显示英文',
  saved: '配置已保存',
  saved_proxy_restart: '配置已保存，代理设置已变更，请重启 dsh 服务使配置生效',
  saved_mem_restart: '配置已保存，堆内存上限已变更，请重启 dsh 服务使配置生效',
  saved_env_restart: '配置已保存，自定义环境变量已变更，请重启 dsh 服务使配置生效',
  saved_env_proxy_restart: '配置已保存，自定义环境变量与代理设置已变更，请重启 dsh 服务使配置生效',
  saved_npm_env_restart: '配置已保存，dsh 的 npm 镜像环境变量已变更，请重启 dsh 服务使配置生效',
  settings_toggle_saved: '切换成功',
  // 密码强度校验（与后端 auth.go 的 safePunctStr 保持一致）
  pwd_too_short: '密码长度不足 8 位',
  pwd_missing_letter: '密码缺少字母',
  pwd_missing_digit: '密码缺少数字',
  pwd_missing_punct: '密码缺少标点（仅允许 . , - _ : / @ % ^ = + ~）',
  pwd_danger_punct: '含危险标点 "{ch}"（仅允许 . , - _ : / @ % ^ = + ~）',

  // 概览页
  overview_title: '概览',
  dsh_start: '启动',
  dsh_stop: '停止',
  dsh_restart: '重启',
  cpu_usage: 'CPU 使用率',
  mem_usage: '内存占用',
  dsh_pid: '进程 PID',
  dsh_uptime: '运行时间',
  // 运行时间格式：只取最大的两个单位（见 OverviewView 的 fmtUptime）
  uptime_s: '{s} 秒',
  uptime_m_s: '{m} 分 {s} 秒',
  uptime_h_m: '{h} 小时 {m} 分',
  uptime_d_h: '{d} 天 {h} 小时',
  // 概览页卡片标题（dsh 信息与启停 / 三个版本）
  overview_dsh_desc: '进程状态与资源占用',
  // 概览页顶栏右侧「标签页进入」按钮（打开当前访问环境下的飞牛入口）
  dsh_enter: '标签页进入',
  dsh_enter_retry: '重试',
  dsh_enter_blocked: '网关没有放行 dsh，请重试；仍失败可改用端口模式',
  overview_versions: '部署版本',
  overview_versions_hint: '点击版本号查看更新详情',
  login_list: '登录列表',
  login_list_desc: '端口访问注销后需重新登录；网关访问记录可手动删除',
  visitor_gateway: '网关访问',
  visitor_port: '端口访问',
  visitor_ip: '来源 IP',
  logout: '注销',
  logging_out: '注销中…',
  visitor_delete_record: '删除',
  deleting_record: '删除中…',
  last_access: '最近访问',
  expires_at: '登录有效期至',
  no_visitors: '暂无登录记录',
  loading: '加载中…',
  dsh_started: 'dsh 已启动',
  dsh_stopped: 'dsh 已停止',
  dsh_restarted: 'dsh 已重启',
  // 停止/重启前的二次确认
  confirm_stop_title: '停止 dsh 服务',
  confirm_restart_title: '重启 dsh 服务',
  confirm_stop_msg: '确定要停止 dsh 服务吗？',
  // 停止/重启弹窗在「有插件操作在跑」时的额外风险提示（不硬挡，只说明代价）
  lifecycle_busy_market: '注意：插件市场正在处理 {detail}。现在停止/重启 dsh 会中断这次插件操作，并可能留下陈旧的写锁，导致之后插件列表与插件安装失败（通常 30 秒内自愈）。建议等它结束，或先在市场里取消。',
  lifecycle_busy_console: '注意：控制台正在执行插件命令（{detail}）。现在停止/重启 dsh 会中断它，并可能留下陈旧的写锁，导致之后插件列表与插件安装失败（通常 30 秒内自愈）。建议等它结束再操作。',
  lifecycle_busy_unknown_target: '插件安装/更新',
  confirm_restart_msg: '确定要重启 dsh 服务吗？',
  confirm_ok: '确定',
  confirm_cancel: '取消',
  // 弹窗右上角 X 的悬停提示 / 无障碍标签（见 components/DialogCloseButton.vue）
  dialog_close: '关闭',
  // 按需加载的弹窗 chunk 取不到（升级后旧资源被替换、网关缓存了旧 index.html 等）
  dialog_load_failed: '弹窗资源加载失败，请重试；仍不行就刷新页面',
  confirm_delete: '删除',

  // 资源页
  directory_title: '资源',
  directory_add: '添加',
  directory_loading: '加载中…',
  directory_empty: '暂无已授权的目录',
  directory_empty_desc: '点击添加按钮授权你的飞牛目录。',
  // 目录接口失败（HTTP 200 + ok:false，见 stores/directories.ts）
  directory_load_failed: '加载授权目录失败',
  directory_convert_failed: '路径转换失败',
  directory_remove_failed: '移除授权目录失败',
  directory_open: '打开',
  directory_remove: '移除',
  confirm_directory_remove_title: '移除授权目录',
  confirm_directory_remove_msg: '确定要移除授权的目录「{path}」吗？移除后将无法通过该应用访问此目录。',
  directory_auth_success: '授权成功',
  directory_auth_cancel: '已取消授权',
  directory_auth_updated: '授权目录已更新',
  directory_appid_missing: '无法获取应用标识，请稍后重试',
  directory_pick_title: '选择授权目录',
  directory_pick_ok: '确认授权',
  directory_open_window: '已打开授权窗口，完成选择后将自动刷新',
  directory_open_failed: '打开文件管理器失败: {msg}',
  directory_host_bridge_lost: '与飞牛桌面的连接已失效，请关闭本应用窗口后重新打开（刷新页面无效）',
  // 主目录固定卡片（主目录不可切换，见后端 effectiveHome）
  directory_home_label: '主目录',
  // 备份当前主目录 ~/.dsh
  directory_backup: '备份',
  confirm_backup_title: '备份主目录配置',
  confirm_backup_msg: '备份当前主目录下的 .dsh 目录（含 KEY、对话记录、配置、插件），是否继续？',
  directory_backup_success: '备份成功：{name}',
  directory_backup_failed: '备份失败',
  // 备份进度 / 取消（后端异步打包，弹窗只是观察者）
  backup_start: '开始备份',
  backup_running: '备份中…',
  backup_progress_size: '已打包 {done} / {total}',
  backup_progress_files: '{done}/{total} 个文件',
  backup_cancel_btn: '取消备份',
  backup_cancelling: '正在取消…',
  backup_cancel_failed: '取消失败',
  backup_cancelled: '已取消备份，不完整的备份文件已删除',
  backup_keep_hint: '关闭弹窗不会终止备份，可再次打开查看进度。',
  backup_retry: '重试',
  // 恢复备份
  directory_restore: '恢复备份',
  confirm_restore_title: '恢复 dsh 数据备份',
  confirm_restore_msg: '确定要从备份「{name}」恢复吗？将停止 dsh 服务、删除当前 ~/.dsh 目录并从备份还原。',
  restore_select: '选择备份',
  restore_to: '恢复到',
  restore_running: '恢复中…',
  restore_success: '恢复成功，dsh 服务已重启',
  restore_failed: '恢复失败',
  restore_empty: '暂无可用备份',
  restore_delete_confirm_title: '删除备份',
  restore_delete_confirm_msg: '确定要删除备份「{name}」吗？此操作不可恢复。',
  restore_delete: '删除',
  restore_deleted: '已删除备份',
  restore_date: '备份时间',
  restore_size: '大小',
  // 备份目录
  directory_backup_dir: '备份目录',
  directory_backup_dir_open: '打开备份目录',

  // 插件管理
  plugin_title: '插件管理',
  plugin_refresh: '刷新',
  plugin_reset: '重置',
  plugin_loading: '加载中…',
  plugin_empty: '暂无插件',
  // 插件页顶栏下的分类筛选与实时搜索（搜索匹配卡片上显示的插件名）
  plugin_filter_all: '全部',
  plugin_filter_group: '按状态筛选插件',
  plugin_filter_updatable: '可更新',
  plugin_search_placeholder: '搜索插件名',
  plugin_search_empty: '没有符合条件的插件',
  plugin_uninstall: '卸载',
  // 插件名点击复制（版本号刻意不可复制）
  plugin_copy_name: '点击复制插件名称',
  plugin_name_copied: '已复制插件名称',
  plugin_removing: '卸载中…',
  plugin_removed: '已卸载 {name}',
  plugin_remove_failed: '卸载失败',
  // 安装插件（顶栏「安装」按钮 + 弹窗）：规格的解析与校验在后端（见 plugin_install.go），
  // 前端只负责把输入原样提交、按后台任务状态显示进度/结果。
  plugin_install: '安装',
  plugin_install_title: '安装插件',
  plugin_install_label: '插件规格',
  plugin_install_placeholder: '例如 dsh-better-sidebar@0.32.1',
  plugin_install_forms: '支持的写法（示例）',
  plugin_install_submit: '安装',
  plugin_install_running: '正在安装…',
  plugin_install_background: '安装会在后台继续，可以先关掉这个弹窗。',
  plugin_install_close: '关闭',
  plugin_install_done: '已安装插件 {name}',
  plugin_install_done_restart: '安装完成，需重启 dsh 服务才能生效',
  plugin_install_done_generic: '安装完成',
  plugin_install_failed: '安装失败',
  // 插件卡片右上角的信息按钮 + 详情弹窗（meta.detail 优先、README 兜底）
  plugin_detail_open: '查看 {name} 的详情',
  plugin_detail_empty: '无内容',
  plugin_detail_failed: '读取插件详情失败',
  // 卡片上的「检查更新」按钮与「安装（升级）」黄按钮
  plugin_check_update: '检查 {name} 的更新',
  plugin_update_none: '已是最新版本（{version}）',
  plugin_update_check_failed: '检查更新失败',
  // 黄色按钮是「更新到新版本」，不是安装新插件（顶栏的安装才叫安装）
  plugin_update: '更新',
  plugin_update_aria: '把 {name} 更新到 {version}',
  plugin_updating: '更新中…',
  // 启停开关（官方 dsh.profile.bundles bundle 层机制）
  plugin_enable: '启用',
  plugin_disable: '停用',
  plugin_status_enabled: '已启用',
  plugin_plain_dependency: '普通依赖（不可启停）',
  plugin_status_disabled: '已停用',
  plugin_toggling: '切换中…',
  plugin_toggle_failed: '切换失败',
  // 切换成功后提示刷新 dsh 页面
  plugin_toggle_refresh: '已{action}插件 {name}，请刷新 dsh 页面使其生效',
  // 切换后需重启 dsh 服务才能生效（客户端插件/带原生依赖）
  plugin_toggle_restart: '插件 {name} 已启用，需重启 dsh 服务才能生效',
  // 切换后需重启 dsh 服务才能生效（客户端插件/带原生依赖）——内联提示条
  plugin_restart_prompt: '插件 {name} 已启用，需重启 dsh 服务才能生效',
  plugin_restart_apply: '重启生效',
  plugin_restarting: '重启中…',
  confirm_plugin_restart_title: '重启 dsh 服务',
  confirm_plugin_restart_msg: '确定要重启 dsh 服务以使插件 {name} 生效吗？',
  plugin_reset_started: '已开始重置，正在重启服务并修补 node-pty…',
  plugin_reset_failed: '重置失败',
  confirm_plugin_uninstall_title: '卸载插件',
  confirm_plugin_uninstall_msg: '确定要卸载插件「{name}」吗？',
  confirm_plugin_reset_title: '重置全部插件',
  confirm_plugin_reset_msg: '确定要重置吗？将删除插件目录（保留KEY、插件配置和对话消息）。',

  // 日志页
  logs_title: '日志',
  log_auto_scroll_on: '自动滚动：开',
  log_auto_scroll_off: '自动滚动：关',
  log_pause_scroll: '暂停自动滚动',
  log_resume_scroll: '恢复自动滚动',
  log_empty: '暂无日志内容',
  // SSE 连不上、一份快照都没收到：区分「没有日志」与「拉不到日志」
  log_stream_failed: '无法连接日志流，暂时拉取不到日志内容（将自动重连）',
  log_truncated: '…（日志过长，仅显示末尾）',
  log_no_file: '（日志文件不可用，请检查数据目录 HARNESS_DATA_DIR 是否可写）',
  log_export: '导出',
  log_export_failed: '导出失败',
  log_not_configured: '日志文件未配置，无法导出',

  // 终端页
  terminal_title: '终端',
  term_reconnect: '重连',
  term_clear: '清空',
  term_copy: '复制',
  term_paste: '粘贴',
  term_copied: '已复制到剪贴板',
  term_no_selection: '没有选中内容',
  term_select_hint: '请直接框选文本复制',
  term_not_connected: '终端未连接',
  term_reconnected: '已重新连接',
  term_conn_closed: '连接已关闭。点击重连按钮或刷新页面重连。',
  term_ws_error: 'WebSocket 错误。',
  term_conn_detached: '会话已在其他设备打开',
  term_conn_detached_hint: '该会话已在其他设备打开，点击「重连」可在此设备继续。',
  // 终端页底部辅助键条的翻页按钮提示
  keypad_prev_page: '上一页',
  keypad_next_page: '下一页',
  // 终端快捷指令
  term_quick_cmds: '快捷指令',
  qc_title: '快捷指令',
  qc_empty: '暂无快捷指令，点击右上角 + 创建。',
  qc_move_up: '上移',
  qc_move_down: '下移',
  qc_auto_tag: 'Auto',
  qc_add_title: '新增快捷指令',
  qc_edit_title: '编辑快捷指令',
  qc_name: '命令名称',
  qc_name_placeholder: '例如：查看磁盘占用',
  qc_content: '命令内容',
  qc_content_placeholder: '例如：du -sh * | sort -h',
  qc_auto: '自动执行',
  qc_save: '保存',
  qc_cancel: '取消',
  qc_name_required: '请输入命令名称',
  qc_content_required: '请输入命令内容',
  qc_saved: '快捷指令已保存',
  qc_save_failed: '保存快捷指令失败',
  qc_deleted: '已删除',
  qc_load_failed: '加载快捷指令失败',
  qc_retry: '重试',
  // 后端读写失败时回 code + 英文诊断原文（detail），见 backend/quickcmds.go
  err_quickcmds_load_failed: '加载快捷指令失败：{detail}',
  err_quickcmds_save_failed: '保存快捷指令失败：{detail}',
  // 自定义环境变量（设置页「运行环境」）
  err_dsh_env_name_required: '变量名不能为空',
  err_dsh_env_name_invalid: '变量名 {name} 不合法：只能包含字母、数字、下划线，且不能以数字开头',
  err_dsh_env_name_reserved: '变量名 {name} 为保留变量，不能自定义',
  err_dsh_env_duplicate: '变量名 {name} 重复',
  err_dsh_env_too_many: '自定义环境变量最多 {max} 个',
  err_dsh_env_value_too_long: '变量 {name} 的值过长（最多 {max} 字节）',
  err_dsh_env_value_invalid: '变量 {name} 的值包含非法字符',
  err_dsh_env_load_failed: '加载自定义环境变量失败：{detail}',
  err_dsh_env_save_failed: '保存自定义环境变量失败：{detail}',
  err_dsh_env_variables_missing: '请求缺少 variables 字段（清空变量表请传空数组）',
  qc_delete_confirm_title: '删除快捷指令',
  qc_delete_confirm_msg: '确定要删除快捷指令「{name}」吗？',
  qc_not_connected: '终端未连接，无法执行',

  // 版本与更新
  update_dsh_ver: 'dsh 服务版本',
  update_market_ver: '插件市场版本',
  update_advanced_ver: '增强插件版本',
  update_check: '检查更新',
  update_local_ver: '本地版本',
  update_latest_ver: '仓库最新版本',
  update_no_new: '暂无更新',
  update_release_notes: '更新内容',
  // 点版本号打开的「更新日志」弹窗（只有 dsh 版本列表用，见 ReleaseNotesDialog.vue）。
  // 两个「没有内容」的提示刻意分开：前者是**这次没取到**（断网 / 限流，可重试），
  // 后者是拉到了但该版本确实没有 release 正文。空文案里要写明**覆盖范围**：日志只拉最近
  // 10 个版本（见后端 dshNotesReleases），更早的版本本来就查不到，别让用户以为上游没写。
  release_notes_title: '更新日志',
  release_notes_loading: '正在获取更新日志…',
  release_notes_unavailable: '暂时取不到该版本的更新日志（网络不可达或 GitHub 接口限流）。关闭本弹窗后可以再点一次重试。',
  release_notes_empty: '该版本没有更新日志（更新日志只覆盖最近 10 个版本）。',
  update_error_unknown: '未知错误',

  // 通用：某个组件没有版本号（未安装）
  not_installed: '未安装',

  // dsh 服务版本列表（下载 / 删除 / 切换）
  dsh_ver_dialog_title: 'dsh 服务版本',
  dsh_ver_dialog_desc: '每个版本隔离安装，下载任意版本后切换使用',
  dsh_ver_hide_alpha: '隐藏alpha',
  dsh_ver_hide_alpha_hint: '隐藏未安装的 alpha 版本（已安装和正在使用的照旧显示）',
  dsh_ver_hide_alpha_empty: '当前列表里的版本都是 alpha，已按设置隐藏',
  dsh_ver_refresh: '刷新',
  dsh_ver_refreshing: '刷新中…',
  dsh_ver_loading: '正在获取版本列表…',
  dsh_ver_empty: '没有可用版本',
  dsh_ver_active: '使用中',
  dsh_ver_installed: '已安装',
  dsh_ver_download: '下载',
  dsh_ver_delete: '删除',
  dsh_ver_switch: '切换',
  dsh_ver_cancel: '取消',
  dsh_ver_phase_downloading: '正在从 {mirror} 下载…',
  dsh_ver_phase_installing: '正在处理依赖包…',
  dsh_ver_phase_verifying: '正在校验安装并应用兼容补丁…',
  dsh_ver_fetched: '已获取 {n} 个包',
  dsh_ver_no_pause: '下载与安装不支持暂停，可以取消（会清除安装目录与下载缓存）。',
  dsh_ver_toast_done: '“{v}”下载成功，点「切换」即可使用',
  dsh_ver_cancelled: '已取消下载，安装目录与下载缓存已清除',
  dsh_ver_deleted: '已删除 dsh {v}',
  dsh_ver_switched: '已切换到 dsh {v}，服务正在重启…',
  dsh_ver_cancel_confirm_title: '取消下载',
  dsh_ver_cancel_confirm_msg: '确定要取消本次下载吗？已下载的安装目录与 npm 下载缓存都会被清除，之后需要重新下载。',
  dsh_ver_cancel_confirm_ok: '取消下载',
  dsh_ver_delete_confirm_title: '删除该版本',
  dsh_ver_delete_confirm_msg: '确定要删除 dsh {v} 吗？删除后需要重新下载才能再使用该版本。',
  dsh_ver_delete_confirm_ok: '删除',
  dsh_ver_switch_confirm_title: '切换 dsh 版本',
  dsh_ver_switch_confirm_msg: '确定要切换到 dsh {v} 吗？切换会停止 dsh 服务并以该版本重新启动，期间服务短暂中断。',
  dsh_ver_switch_confirm_ok: '切换并重启',
  dsh_ver_deprecated: '停止维护',
  dsh_ver_switch_to_latest: '切换到 {v}',
  dsh_ver_switch_from_deprecated_msg: '当前使用的 dsh {cur} 已停止维护，切换后无法再切回。确定切换到 dsh {v} 吗？切换会停止 dsh 服务并以该版本重新启动，期间服务短暂中断。',

  // 受管插件（插件市场 dshmarket / 增强插件 dsh-fnos-advanced）：都是普通 profile
  // 插件，未安装时由控制台装上。两个插件共用一份弹窗与一套文案，{name} 按插件注入。
  plugin_dialog_market_name: '插件市场',
  plugin_dialog_advanced_name: '增强插件',
  plugin_dialog_installing: '正在安装{name}…',
  plugin_dialog_removing: '正在卸载{name}…',
  plugin_dialog_busy_hint: '安装/卸载由 dsh 的插件命令完成，完成后会自动重启 dsh 服务使变更生效（期间服务短暂中断）。',
  plugin_dialog_market_desc: '尚未安装插件市场。安装后即可在市场里浏览、安装与管理插件。',
  plugin_dialog_advanced_desc: '尚未安装增强插件。安装后即可在工作区目录选择器里直接选择飞牛目录，并在飞牛桌面 / App 中打开工作区目录。',
  // 已安装后告诉用户去哪儿配置授权入口（设置页在插件页的已安装列表里）
  plugin_dialog_advanced_after_install: '在插件>已安装插件>dsh-fnos-advanced配置授权入口',
  // dsh 未就绪时查不到「装没装」：不能说成「未安装」，等 dsh 起来后后端会自动重查。
  plugin_dialog_detect_unavailable: '暂时查不到{name}版本：dsh 服务还没就绪（启动中或已停止）。dsh 起来后会自动重新检测。',
  plugin_dialog_install_target: '将安装最新版本：{v}',
  // 「检查更新」按钮在被弹窗遮住的版本行上，弹窗内点不到 —— 文案要指向能做的事。
  plugin_dialog_latest_unknown: '暂时取不到最新版本号。可先关闭本弹窗，在概览页点「检查更新」重试。',
  plugin_dialog_toast_done: '{action}完成',
  plugin_dialog_toast_done_generic: '{name}操作完成',
  plugin_dialog_install_btn: '安装',
  plugin_dialog_update_btn: '更新',
  plugin_dialog_remove_btn: '卸载',
  plugin_dialog_remove_confirm_title: '卸载{name}',
  plugin_dialog_market_remove_confirm_msg: '确定要卸载插件市场吗？卸载后市场界面与已装插件不受影响，但需要重新安装才能再管理插件。',
  plugin_dialog_advanced_remove_confirm_msg: '确定要卸载增强插件吗？卸载后「选择飞牛目录」按钮与工作区「打开目录」入口将不再出现，需要重新安装才能恢复。',
  plugin_dialog_remove_confirm_ok: '卸载',
  // --- 后端返回的用户文案（code + 参数，见 backend/uimsg.go）---
  err_config_format: '配置格式错误',
  err_password_weak: '密码不符合要求：{detail}',
  err_ttl_min: '登录有效期必须大于 0 小时',
  err_ttl_max: '登录有效期不能超过 720 小时（30 天）',
  err_mem_too_big: 'dsh 内存限制不能超过 65536 MB（64GB）',
  err_npm_registry_invalid: '未知的 npm 镜像源: {registry}',
  err_mem_zero: 'dsh 内存限制必须大于 0 MB',
  err_mem_too_low: 'node 堆内存上限过低，请增大分配（至少 {min} MB）',
  err_port_proxy_range: '反代端口必须在 {min}-{max} 之间',
  err_port_dsh_range: 'dsh 端口必须在 {min}-{max} 之间',
  err_port_same: '反代端口不能与 dsh 端口相同',
  err_save_failed: '保存失败: {detail}',
  err_log_not_configured: '日志文件未配置',
  err_log_read_failed: '读取日志失败: {detail}',
  err_log_missing: '日志文件不存在',
  err_dsh_running: 'dsh 已在运行',
  err_no_dsh_version: '未安装 dsh 服务：请先在控制台「概览」页的版本列表里下载一个版本，再点「切换」',
  err_dsh_start_failed: '启动失败: {detail}',
  err_dsh_stop_failed: '停止失败: {detail}',
  err_plugin_list_failed: '执行插件列表失败: {detail}',
  err_need_plugin_name: '缺少插件名',
  err_plugin_name_invalid: '插件名不合法（仅允许 npm 包名）',
  err_plugin_profile_failed: '读写 profile 失败: {detail}',
  err_plugin_profile_busy: '插件操作正在进行（profile 清单正在被读写），请等它结束后再启停',
  err_plugin_not_bundle: '该插件未声明 dsh.bundle，无法按官方插件层启停',
  err_plugin_incompatible: '插件 {pkg} 与当前 dsh {runtime} 不兼容（{requirement}），启用后 dsh 可能崩溃或直接跳过它；请升级插件，或在 dsh 的插件管理里显式放行该版本',
  err_plugin_remove_failed: '卸载失败: {detail}',
  // 安装插件（plugin_install.go 的规格校验与后台任务）
  err_plugin_spec_empty: '请输入要安装的插件（包名、包名@版本、仓库地址、本地目录或安装命令）',
  err_plugin_spec_too_long: '安装规格过长（最多 {max} 个字符）',
  err_plugin_spec_invalid: '安装规格只能是一行（请去掉换行后重试）',
  err_plugin_spec_option: '安装规格不能以 - 开头（会被当成命令选项）',
  err_plugin_spec_relative: '本地目录必须是绝对路径（控制台无法判断相对路径指向哪里）',
  err_plugin_spec_url: 'URL 必须指向 Git 仓库或 .tgz 安装包',
  err_plugin_spec_name: '无法识别的安装规格：既不是 npm 包名（可带 @版本）、仓库地址，也不是绝对路径',
  err_plugin_path_missing: '本地路径不存在：{path}',
  err_plugin_path_not_dir: '本地路径既不是目录，也不是 .tgz 安装包：{path}',
  err_plugin_cmd_profile: '控制台只管理 web profile，不能安装到 {profile}',
  err_plugin_cmd_profile_missing: '安装命令里的 --profile 缺少 profile 名称',
  err_plugin_cmd_only_add: '只支持 `dsh plugin add <规格>` 形式的安装命令',
  err_plugin_cmd_only_add_got: '只支持 `dsh plugin add <规格>` 形式的安装命令（收到 {cmd}）',
  err_plugin_cmd_option: '安装命令里不支持选项 {option}；镜像源请在设置页选择',
  err_plugin_cmd_target: '一次只能安装一个插件（收到 {count} 个）',
  err_plugin_install_running: '已有插件正在安装，请等它结束后再试',
  err_plugin_install_busy: '有插件操作正在进行，请等它结束后再安装',
  err_plugin_install_failed: '安装失败（镜像源：{mirror}）：{detail}；可在设置页切换 npm 镜像源后重试',
  err_plugin_detail_failed: '读取插件详情失败：{detail}',
  err_plugin_update_check_failed: '检查更新失败（镜像源：{mirror}）：{detail}',
  err_plugin_update_not_registry: '该插件不是从 npm 镜像源安装的（{spec}），无法检查版本更新',
  err_need_id: '缺少 id',
  err_uid_missing: '无法获取当前用户 UID',
  err_need_path: '缺少 path',
  err_bad_request: '请求格式错误: {detail}',
  err_path_convert_failed: '路径转换失败: {detail}',
  err_kind_invalid: 'kind 必须为 harness、dsh 或 market',
  err_need_version: '缺少 version',
  err_backup_list_failed: '读取备份列表失败: {detail}',
  err_need_name: '缺少 name',
  err_plugin_busy: '正在执行其它更新/插件操作，请等它结束后再重试',
  err_plugin_cmd_running: '控制台正在执行插件命令（dsh plugin …）。需要停止 dsh 的操作会中断它并留下陈旧的 profile 写锁（之后插件列表/安装都会失败）；请稍等它结束再重试',
  err_market_op_running: '插件市场{detail}。需要停止 dsh 的操作会中断它并留下陈旧的 profile 写锁（之后插件列表/安装都会失败）；请等它完成或先在市场里取消，再重试',
  err_dsh_manager_unavailable: 'dsh 管理器不可用',
  err_plugin_detect_failed: '检测插件 {pkg} 失败（dsh plugin --profile {profile} list）: {detail}',
  err_plugin_op_failed: '插件 {pkg} 操作失败（镜像源：{mirror}）: {detail}；可在设置页切换 npm 镜像源后重试',
  err_plugin_cmd_failed: 'dsh {cmd} 失败: {detail}',
  err_plugin_latest_failed: '获取 {pkg} 最新版本失败（镜像源：{mirror}）: {detail}',
  err_plugin_restart_failed: '重启 dsh 服务失败（插件变更已落盘，重启控制台后生效）: {detail}',
  err_plugin_restart_exited: 'dsh 服务重启后立即退出（可能是新插件与当前 dsh 版本不兼容），请查看控制台日志',
  err_plugin_restart_timeout: 'dsh 服务重启后 30 秒内没有就绪，请查看控制台日志',
  err_version_install_running: '已有 dsh 版本正在安装（{version}），请等它结束或先取消',
  err_version_op_busy: '正在执行其它 dsh 版本操作，请稍后再试',
  err_version_invalid: '非法的版本号: {version}',
  err_version_installed: 'dsh {version} 已安装，无需重复下载',
  err_version_below_min: 'dsh {version} 低于控制台支持的最低版本 {min}',
  err_version_deprecated: 'dsh {version} 已停止维护（低于控制台支持的最低版本 {min}），不能切换',
  err_version_not_installed: 'dsh {version} 尚未安装，请先下载',
  err_version_current: 'dsh {version} 已经是当前版本',
  err_version_in_use: 'dsh {version} 是当前正在使用的版本，请先切换到其它版本再删除',
  err_version_missing: 'dsh {version} 未安装',
  err_version_delete_failed: '删除 dsh {version} 失败: {detail}',
  err_install_prepare_failed: '准备安装目录失败: {detail}',
  err_verify_no_binary: '安装目录里没有可执行的 dsh（{path}）',
  err_verify_exec_failed: '执行 dsh -V 失败: {detail}',
  err_verify_version_mismatch: '安装后的版本号是 {got}，与请求的 {want} 不一致',
  err_install_mirror_failed: '从 {mirror} 安装 dsh {version} 失败（请检查网络，或在设置页切换 npm 镜像源后重试）: {detail}',
  err_data_op_busy: '正在执行其它更新/备份/恢复操作，请等它结束后再重试',
  err_backup_running: '已有备份任务正在进行',
  err_backup_busy: '正在执行其它更新/恢复操作，请等它结束后再备份',
  err_restore_busy_backup: '正在备份 dsh 数据，请先取消备份或等它结束后再恢复',
  err_restore_busy: '正在执行其它更新/备份操作，请等它结束后再恢复 dsh 数据',
  err_backup_no_home: '无法获取当前主目录',
  err_backup_no_dsh_dir: '.dsh 目录不存在',
  err_backup_bad_name: '非法的备份文件名: {name}',
  err_backup_in_flight: '这份备份正在写入中，请等它结束或先取消这次备份',
  err_restore_remove_failed: '删除 ~/.dsh 目录失败: {detail}',
  err_restore_extract_failed: '解压备份失败: {detail}',
  err_backup_bad_path: '非法的备份路径: {path}',
  err_backup_missing: '备份文件不存在: {detail}',
  msg_plugin_from_mirror: '正在从 {mirror} 处理 {pkg}',
  msg_plugin_install_started: '正在安装 {pkg}',
  msg_plugin_install_done: '已安装 {pkg}',
  msg_plugin_installing: '正在安装 {pkg}@{version}',
  msg_plugin_restarting: '正在重启 dsh 服务以使插件变更生效（{pkg}）',
  msg_install_from_mirror: '正在从 {mirror} 下载 {pkg}@{version}',
  msg_install_done: 'dsh {version} 安装完成',
  msg_visitor_gateway_removed: '已删除该网关访问记录（该用户再次访问时会重新出现）',
  msg_visitor_not_found: '该访客不存在',
  msg_visitor_kicked: '已注销该访客',
  msg_verifying: '正在校验安装并应用兼容补丁',

  // DeepSeek 官方账号（概览页独立卡片 + 添加账号弹窗，见 components/account/ 与 backend/account.go）
  account_title: 'DeepSeek 账号',
  account_card_desc: '登录官方账号，快捷调用官方 API；可添加多个账号一键切换。',
  account_desc: '登录官方账号即可快捷调用官方 API；可添加多个账号一键切换。按下面的步骤在浏览器里完成授权。',
  // 回调这一步最容易做错（地址打不开是正常的，见 backend/account.go 的平台硬规则），
  // 因此单独一句、在添加账号弹窗里高亮显示（AddAccountDialog.vue）。
  account_desc_callback: '授权后浏览器会停在一条打不开的 127.0.0.1 地址上 —— 代表授权成功，把那条地址粘到下面即可。',
  account_step_authorize: '打开授权链接',
  account_step_authorize_hint: '用要添加的账号在新标签页里完成授权。',
  account_step_callback: '粘贴回调链接',
  account_step_callback_hint: '把浏览器地址栏里的整条链接复制下来，粘到下面。',
  account_login_starting: '正在获取授权链接…',
  account_retry: '重试',
  account_add_dialog_title: '添加 DeepSeek 账号',
  account_signed_in: '已登录',
  account_signed_out: '未登录',
  account_signed_out_desc: '登录 DeepSeek 官方账号后，即可在这里管理多个账号。',
  account_unavailable: '读不到 dsh 服务的账号状态（dsh 未就绪或已停止）',
  // dsh 正在启动 / 重启（切换版本、更新插件市场之后）：账号状态读不到是预期过渡态，
  // 就绪后由 stores/account.ts 自动补拉，卡片据此显示正文色提示而不是红色报错。
  account_dsh_starting: 'dsh 正在启动，就绪后会自动刷新账号状态',
  account_balance: '余额',
  account_bonus: '赠送金',
  account_login: '登录',
  account_login_copy_link: '复制授权链接',
  account_login_open_link: '跳转登录',
  account_link_copied: '授权链接已复制',
  account_callback_placeholder: 'http://127.0.0.1:3079/oauth/callback?code=…&state=…',
  account_login_tip: '要在别的浏览器或设备上授权，就复制授权链接过去打开。',
  account_login_submit: '完成登录',
  account_login_submitting: '正在完成登录…',
  account_login_need_url: '请先粘贴回调链接',
  account_login_done: 'DeepSeek 账号已登录',
  account_login_failed: '账号登录失败',
  account_cancel: '取消',
  account_logout: '退出登录',
  account_logout_done: '已退出 DeepSeek 账号',
  account_logout_failed: '退出登录失败',
  account_logout_confirm_title: '退出 DeepSeek 账号',
  account_logout_confirm_body: '退出后 dsh 不再使用这个账号（账号仍保留在列表里，可以随时切回；要彻底删除请点它旁边的「移除」）。确定退出吗？',
  err_account_login_expired: '授权超时（10 分钟），请重新发起登录',
  err_account_login_not_pending: '当前没有等待授权的登录（可能已过期或已完成），请重新点「登录」',
  err_account_callback_invalid: '回调链接无效或不匹配本次登录（state 校验失败），请重新发起登录',
  err_account_init_failed: '无法向 DeepSeek 平台发起授权：{detail}',
  err_account_exchange_failed: '换取账号凭据失败（平台拒绝：{detail}）',
  err_account_store_failed: '写入账号凭据失败：{detail}',
  err_account_vault_failed: '账号库读写失败：{detail}',
  err_account_dsh_unavailable: 'dsh 服务尚未就绪或已停止，无法查询账号状态',
  account_list_title: '账号列表',
  account_in_use: '使用中',
  account_switch: '切换',
  account_switch_done: '已切换到 {contact}',
  account_switch_login_done: '已登录 {contact}',
  account_switch_failed: '切换账号失败',
  account_remove: '移除',
  account_removed: '已移除账号 {contact}',
  account_remove_failed: '移除账号失败',
  account_remove_confirm_title: '移除账号',
  account_remove_confirm_body: '将从本机删除 {contact} 的凭据，并请平台作废它的登录令牌；以后要用得重新登录。确定移除吗？',
  account_add: '添加账号',
  account_unknown: '未命名账号',
  err_account_not_found: '账号库里没有这个账号',
  msg_account_login_cancelled: '已取消登录',
  msg_account_login_done: '已登录 DeepSeek 账号 {contact}',
}

// en 以 zh 的键集合为类型：漏译（少键）或多出无效键都会在 vue-tsc 阶段报错，
// 不再静默回退中文（旧行为让「英文界面里冒出一句中文」很难被发现）。
const en: Record<keyof typeof zh, string> = {
  nav_overview: 'Overview',
  nav_settings: 'Settings',
  nav_directory: 'Directories',
  nav_plugins: 'Plugins',
  nav_terminal: 'Terminal',
  nav_logs: 'Logs',
  nav_theme: 'Theme',
  // Generic fallback when a request fails without a translatable code
  visitor_kicked_fallback: 'Signed that visitor out',
  common_op_failed: 'The operation failed',
  err_reset_profiles_failed: 'Failed to remove the profiles directory',
  sidebar_expand: 'Expand',
  sidebar_collapse: 'Collapse',
  theme_light: 'Light',
  theme_dark: 'Dark',
  theme_system: 'System',

  settings_title: 'Settings',
  settings_save: 'Save',
  // Fields that only persist after clicking Save: unified prompt (toast + header marker)
  settings_need_save: 'Click "Save" at the top right for this change to take effect',
  settings_unsaved: 'Unsaved changes',
  settings_enable_proxy: 'Proxy dsh',
  settings_enable_proxy_hint: 'Enable this when dsh times out using git and other tools',
  settings_proxy_addr: 'Proxy address',
  settings_proxy_hint: 'http proxies only',
  settings_npm_registry: 'pnpm/npm registry',
  settings_npm_registry_hint: 'Speeds up dsh and plugin installs',
  settings_npm_env: 'Speed up dsh',
  settings_npm_env_hint: 'Injects the registry as environment variables; overrides the registry in .npmrc',
  settings_npm_registry_aliyun: 'Aliyun',
  settings_npm_registry_tencent: 'Tencent Cloud',
  settings_npm_registry_huawei: 'Huawei Cloud',
  settings_npm_registry_official: 'Official',
  settings_dsh_port: 'dsh port',
  settings_dsh_port_hint: 'Change after stopping the dsh service',
  settings_proxy_port: 'Reverse proxy port',
  settings_proxy_port_hint: 'The fnOS entry now goes through the gateway, so this setting is for external port access; plugins not adapted to sub-path access can be used through port access',
  // Same port range as minListenPort/maxListenPort in backend/config.go (1025-65535):
  // <1025 are privileged ports this app (running as its own uid) cannot bind.
  settings_port_invalid: 'The port must be an integer between {min} and {max}',
  settings_port_same: 'The reverse proxy port cannot be the same as the dsh port',
  settings_enable_auth: 'Enable login auth',
  settings_auth_gateway_hint: 'Access through the fnOS gateway skips the login check. Keep auth enabled for port access.',
  settings_password: 'Access password',
  settings_password_hint: '(≥8 chars, letters/numbers/punctuation)',
  settings_password_placeholder: 'Leave empty to disable auth',
  settings_auth_ttl: 'Login validity',
  settings_auth_ttl_hour: '(hours)',
  settings_auth_ttl_hint: 'Default 4 hours; re-login required on timeout',
  settings_dsh_mem_limit: 'Node heap limit',
  settings_dsh_mem_mb: '(MB)',
  settings_dsh_mem_hint: 'Increase only when node runs out of heap memory',
  settings_dsh_mem_warn: 'Heap limit is low — dsh may become unstable',
  settings_dsh_mem_too_low: 'Heap limit is too low — increase it',
  settings_dsh_mem_auto: 'Auto',
  settings_dsh_mem_auto_hint: 'Currently allocated automatically. If dsh memory usage approaches this limit, raise it manually to avoid frequent GC',
  settings_show_password: 'Show password',
  settings_hide_password: 'Hide password',
  // About button in the settings page header + its dialog (button sits left of Save)
  about: 'About',
  about_title: 'Harness Console',
  about_github: 'GitHub Repository',
  about_credits: 'Acknowledgements',
  about_features: 'Features',
  // About dialog feature list (grouped, short phrases)
  about_group_runtime: 'Runtime & maintenance',
  about_group_access: 'Access & security',
  about_group_tools: 'Extensions & tools',
  about_feature_lifecycle: 'Lifecycle management',
  about_feature_monitor: 'Realtime CPU / memory monitor',
  about_feature_update: 'dsh version and plugin updates',
  about_feature_auth: 'Auth & session management',
  about_feature_account: 'DeepSeek account sign-in & multi-account switching',
  about_feature_secrets: 'Account vault & quick commands encrypted at rest',
  about_feature_proxy: 'HTTP proxy support',
  about_feature_dirs: 'Directory auth & file manager',
  about_feature_backup: 'dsh data backup & restore',
  about_feature_plugins: 'Plugin manager & plugin market',
  about_feature_terminal: 'Web terminal & quick commands',
  about_feature_logs: 'Realtime logs & export',
  about_feature_console: 'Theme / language',
  about_credits_pre: 'Thanks to DeepSeek-V4, DeepSeek Harness and ',
  about_credits_suf: ' for their technical support',
  // Settings page card titles (acceleration / ports / runtime environment / auth / console)
  settings_card_proxy: 'Acceleration',
  settings_card_port: 'Ports',
  settings_card_node: 'Runtime environment',
  settings_card_auth: 'Login authentication',
  // Runtime environment card: custom environment variables (toggle + gear dialog)
  settings_dsh_env: 'Custom environment variables',
  settings_dsh_env_hint: 'Inject extra environment variables into dsh',
  settings_dsh_env_edit: 'Edit environment variables',
  // Custom environment variables dialog
  dsh_env_title: 'Custom environment variables',
  dsh_env_name: 'Name',
  dsh_env_value: 'Value',
  dsh_env_add: 'Add variable',
  dsh_env_delete: 'Delete variable',
  dsh_env_empty: 'No custom environment variables yet',
  dsh_env_loading: 'Loading…',
  dsh_env_load_failed: 'Failed to load custom environment variables',
  dsh_env_save_failed: 'Failed to save custom environment variables',
  dsh_env_retry: 'Retry',
  dsh_env_name_required: 'Enter a variable name',
  dsh_env_name_invalid: 'Names may contain only letters, digits and underscores, and must not start with a digit',
  dsh_env_name_reserved: '"{name}" is reserved and cannot be customized',
  dsh_env_duplicate: 'Duplicate variable name "{name}"',
  dsh_env_too_many: 'At most {max} variables are allowed',
  dsh_env_value_too_long: 'The value is too long (at most {max} bytes)',
  dsh_env_value_invalid: 'The value contains an invalid character',
  dsh_env_saving: 'Saving…',
  dsh_env_save: 'Save',
  dsh_env_cancel: 'Cancel',
  dsh_env_saved_plain: 'Custom environment variables saved',
  dsh_env_saved_enable: 'Saved. Enable "Custom environment variables", click Save, and restart dsh to apply.',
  dsh_env_saved_apply: 'Saved. Click Save on the settings page and restart dsh to apply.',
  console_title: 'Console Settings',
  console_theme: 'Theme',
  console_language: 'Language',
  // Show/hide the mobile overview's DeepSeek account card (this browser only; sign-in state unaffected)
  console_show_account_card: 'Show DeepSeek account card',
  console_show_account_card_hint: 'Hides this card on the mobile overview only — sign-in state and account data are unaffected; saved in this browser',
  lang_zh: '中文',
  lang_en: 'English',
  // Auto: follow the browser/visitor language (Chinese → 中文, anything else → English). Default for new installs.
  lang_auto: 'Auto',
  lang_auto_hint: 'Follows the browser language: 中文 in a Chinese environment, English otherwise',
  saved: 'Settings saved',
  saved_proxy_restart: 'Saved. Proxy changed — restart dsh to apply.',
  saved_mem_restart: 'Saved. Heap limit changed — restart dsh to apply.',
  saved_env_restart: 'Saved. Custom environment variables changed — restart dsh to apply.',
  saved_env_proxy_restart: 'Saved. Custom environment variables and proxy changed — restart dsh to apply.',
  saved_npm_env_restart: 'Saved. dsh npm registry environment changed — restart dsh to apply.',
  settings_toggle_saved: 'Switched successfully',
  // Password strength validation (consistent with backend auth.go safePunctStr)
  pwd_too_short: 'Password must be at least 8 characters',
  pwd_missing_letter: 'Password must include letters',
  pwd_missing_digit: 'Password must include numbers',
  pwd_missing_punct: 'Password must include punctuation (only . , - _ : / @ % ^ = + ~ allowed)',
  pwd_danger_punct: 'Dangerous punctuation "{ch}" (only . , - _ : / @ % ^ = + ~ allowed)',

  overview_title: 'Overview',
  dsh_start: 'Start',
  dsh_stop: 'Stop',
  dsh_restart: 'Restart',
  cpu_usage: 'CPU usage',
  mem_usage: 'Memory',
  dsh_pid: 'Process PID',
  dsh_uptime: 'Uptime',
  // Uptime format: only the two largest units (see fmtUptime in OverviewView)
  uptime_s: '{s}s',
  uptime_m_s: '{m}m {s}s',
  uptime_h_m: '{h}h {m}m',
  uptime_d_h: '{d}d {h}h',
  // Overview page card titles (dsh info & lifecycle / versions)
  overview_dsh_desc: 'Process state and resource usage',
  // "Open in tab" button at the right of the overview page header (opens the fnOS entry for this environment)
  dsh_enter: 'Open in tab',
  dsh_enter_retry: 'Retry',
  dsh_enter_blocked: 'The gateway did not authorize dsh. Retry, or use port mode if it persists.',
  overview_versions: 'Deployed versions',
  overview_versions_hint: 'Click a version to see update details',
  login_list: 'Login list',
  login_list_desc: 'Port access requires signing in again after logging out; gateway records can be deleted',
  visitor_gateway: 'Gateway access',
  visitor_port: 'Port access',
  visitor_ip: 'Source IP',
  logout: 'Log out',
  logging_out: 'Logging out…',
  visitor_delete_record: 'Delete',
  deleting_record: 'Deleting…',
  last_access: 'Last access',
  expires_at: 'Login expires at',
  no_visitors: 'No login records',
  loading: 'Loading…',
  dsh_started: 'dsh started',
  dsh_stopped: 'dsh stopped',
  dsh_restarted: 'dsh restarted',
  // Lifecycle confirmation before stop/restart
  confirm_stop_title: 'Stop dsh service',
  confirm_restart_title: 'Restart dsh service',
  confirm_stop_msg: 'Are you sure you want to stop the dsh service?',
  // Extra warning in the stop/restart dialog when a plugin operation is running
  lifecycle_busy_market: 'Heads up: the plugin market is working on {detail}. Stopping or restarting dsh now interrupts that operation and may leave a stale lock, which makes the plugin list and plugin installs fail (usually self-heals within 30s). Wait for it to finish, or cancel it in the market first.',
  lifecycle_busy_console: 'Heads up: the console is running a plugin command ({detail}). Stopping or restarting dsh now interrupts it and may leave a stale lock, which makes the plugin list and plugin installs fail (usually self-heals within 30s). Please wait for it to finish.',
  lifecycle_busy_unknown_target: 'a plugin install/update',
  confirm_restart_msg: 'Are you sure you want to restart the dsh service?',
  confirm_ok: 'Confirm',
  confirm_cancel: 'Cancel',
  dialog_close: 'Close',
  dialog_load_failed: 'Could not load the dialog. Try again, or reload the page if it keeps failing.',
  confirm_delete: 'Delete',

  // 资源页
  directory_title: 'Resources',
  directory_add: 'Add',
  directory_loading: 'Loading…',
  directory_empty: 'No authorized directories',
  directory_empty_desc: 'Click Add to authorize your fnOS directory.',
  // Directory API failure (HTTP 200 + ok:false, see stores/directories.ts)
  directory_load_failed: 'Failed to load authorized directories',
  directory_convert_failed: 'Failed to convert path',
  directory_remove_failed: 'Failed to remove authorized directory',
  directory_open: 'Open',
  directory_remove: 'Remove',
  confirm_directory_remove_title: 'Remove authorized directory',
  confirm_directory_remove_msg: 'Are you sure you want to remove authorized directory "{path}"? This app will no longer access it.',
  directory_auth_success: 'Authorization succeeded',
  directory_auth_cancel: 'Authorization canceled',
  directory_auth_updated: 'Authorized directories updated',
  directory_appid_missing: 'Unable to get app ID, please try again',
  directory_pick_title: 'Select directory to authorize',
  directory_pick_ok: 'Confirm authorization',
  directory_open_window: 'Authorization window opened, refreshing after selection',
  directory_open_failed: 'Failed to open file manager: {msg}',
  directory_host_bridge_lost: 'Connection to the fnOS desktop was lost. Close and reopen this app window (reloading the page does not help).',
  // Home pinned card (the home directory cannot be switched, see effectiveHome)
  directory_home_label: 'Home',
  // Back up the current home's ~/.dsh
  directory_backup: 'Backup',
  confirm_backup_title: 'Back up home config',
  confirm_backup_msg: 'Back up the .dsh directory under the current home (includes KEY, chat history, config and plugins). Continue?',
  directory_backup_success: 'Backup succeeded: {name}',
  directory_backup_failed: 'Backup failed',
  // Backup progress / cancel (the backend packs asynchronously; the dialog only observes)
  backup_start: 'Start backup',
  backup_running: 'Backing up…',
  backup_progress_size: '{done} / {total} packed',
  backup_progress_files: '{done}/{total} files',
  backup_cancel_btn: 'Cancel backup',
  backup_cancelling: 'Cancelling…',
  backup_cancel_failed: 'Failed to cancel backup',
  backup_cancelled: 'Backup cancelled; the incomplete backup file was deleted',
  backup_keep_hint: 'Closing this dialog does not stop the backup. Reopen it to check the progress.',
  backup_retry: 'Retry',
  // Restore backup
  directory_restore: 'Restore',
  confirm_restore_title: 'Restore dsh data backup',
  confirm_restore_msg: 'Restore from backup "{name}"? This will stop the dsh service, delete the current ~/.dsh directory and restore from the backup.',
  restore_select: 'Select backup',
  restore_to: 'Restore to',
  restore_running: 'Restoring…',
  restore_success: 'Restore succeeded, dsh service restarted',
  restore_failed: 'Restore failed',
  restore_empty: 'No backups available',
  restore_delete_confirm_title: 'Delete Backup',
  restore_delete_confirm_msg: 'Delete backup "{name}"? This cannot be undone.',
  restore_delete: 'Delete',
  restore_deleted: 'Backup deleted',
  restore_date: 'Backup date',
  restore_size: 'Size',
  // Backup directory
  directory_backup_dir: 'Backup directory',
  directory_backup_dir_open: 'Open backup directory',

  // 插件管理
  plugin_title: 'Plugins',
  plugin_refresh: 'Refresh',
  plugin_reset: 'Reset',
  plugin_loading: 'Loading…',
  plugin_empty: 'No plugins',
  // Category filter + live search below the plugins page header
  plugin_filter_all: 'All',
  plugin_filter_group: 'Filter plugins by status',
  plugin_filter_updatable: 'Updatable',
  plugin_search_placeholder: 'Search plugin name',
  plugin_search_empty: 'No matching plugins',
  plugin_uninstall: 'Uninstall',
  plugin_copy_name: 'Click to copy the plugin name',
  plugin_name_copied: 'Plugin name copied',
  plugin_removing: 'Uninstalling…',
  plugin_removed: 'Removed {name}',
  plugin_remove_failed: 'Remove failed',
  // Install plugin (header button + dialog): the spec is parsed and validated by the
  // backend (plugin_install.go); the UI only submits it and follows the background task.
  plugin_install: 'Install',
  plugin_install_title: 'Install Plugin',
  plugin_install_label: 'Plugin spec',
  plugin_install_placeholder: 'e.g. dsh-better-sidebar@0.32.1',
  plugin_install_forms: 'Accepted forms (examples)',
  plugin_install_submit: 'Install',
  plugin_install_running: 'Installing…',
  plugin_install_background: 'The install continues in the background — you can close this dialog.',
  plugin_install_close: 'Close',
  plugin_install_done: 'Plugin {name} installed',
  plugin_install_done_restart: 'Install finished; restart the dsh service to apply',
  plugin_install_done_generic: 'Install finished',
  plugin_install_failed: 'Install failed',
  // Info button on each plugin card + detail dialog (meta.detail first, README fallback)
  plugin_detail_open: 'View details of {name}',
  plugin_detail_empty: 'No content',
  plugin_detail_failed: 'Could not read the plugin details',
  // "Check update" button and the yellow "Install" (upgrade) button on a card
  plugin_check_update: 'Check for updates to {name}',
  plugin_update_none: 'Already up to date ({version})',
  plugin_update_check_failed: 'Could not check for updates',
  // The yellow button updates to the new version; it is not the "install a new plugin" action
  plugin_update: 'Update',
  plugin_update_aria: 'Update {name} to {version}',
  plugin_updating: 'Updating…',
  // Enable/disable toggle (official dsh.profile.bundles bundle selection)
  plugin_enable: 'Enable',
  plugin_disable: 'Disable',
  plugin_status_enabled: 'Enabled',
  plugin_plain_dependency: 'Plain dependency (no toggle)',
  plugin_status_disabled: 'Disabled',
  plugin_toggling: 'Toggling…',
  plugin_toggle_failed: 'Toggle failed',
  // Toast shown after a toggle prompting the user to refresh the dsh page
  plugin_toggle_refresh: 'Plugin {name} {action}; refresh the dsh page to apply',
  // Toast shown after enabling a plugin that needs a dsh service restart to take effect
  plugin_toggle_restart: 'Plugin {name} enabled; restart the dsh service to apply',
  // Inline banner + "Restart to apply" button (same condition as plugin_toggle_restart)
  plugin_restart_prompt: 'Plugin {name} enabled; restart the dsh service to apply',
  plugin_restart_apply: 'Restart to apply',
  plugin_restarting: 'Restarting…',
  confirm_plugin_restart_title: 'Restart dsh service',
  confirm_plugin_restart_msg: 'Restart the dsh service so plugin {name} takes effect?',
  plugin_reset_started: 'Reset started — restarting service and patching node-pty…',
  plugin_reset_failed: 'Reset failed',
  confirm_plugin_uninstall_title: 'Uninstall Plugin',
  confirm_plugin_uninstall_msg: 'Are you sure you want to uninstall plugin "{name}"?',
  confirm_plugin_reset_title: 'Reset All Plugins',
  confirm_plugin_reset_msg: 'Reset? This deletes the plugins directory (preserving KEY, plugin config and chat messages).',

  logs_title: 'Logs',
  log_auto_scroll_on: 'Auto-scroll: on',
  log_auto_scroll_off: 'Auto-scroll: off',
  log_pause_scroll: 'Pause auto-scroll',
  log_resume_scroll: 'Resume auto-scroll',
  log_empty: 'No log content',
  // SSE never connected and no snapshot arrived: distinguishes "no logs" from "cannot fetch logs"
  log_stream_failed: 'Cannot connect to the log stream — log content is unavailable (will retry automatically)',
  log_truncated: '… (log too long, showing the tail only)',
  log_no_file: '(Log file unavailable — check that the data dir (HARNESS_DATA_DIR) is writable)',
  log_export: 'Export',
  log_export_failed: 'Export failed',
  log_not_configured: 'Log file not configured, cannot export',

  terminal_title: 'Terminal',
  term_reconnect: 'Reconnect',
  term_clear: 'Clear',
  term_copy: 'Copy',
  term_paste: 'Paste',
  term_copied: 'Copied to clipboard',
  term_no_selection: 'Nothing selected',
  term_select_hint: 'Select text to copy',
  term_not_connected: 'Terminal not connected',
  term_reconnected: 'Reconnected',
  term_conn_closed: 'Connection closed. Click reconnect or refresh the page.',
  term_ws_error: 'WebSocket error.',
  term_conn_detached: 'Session opened on another device',
  term_conn_detached_hint: 'This session is now open on another device. Click Reconnect to continue here.',
  // Keypad page-switch button hints
  keypad_prev_page: 'Previous page',
  keypad_next_page: 'Next page',
  // Terminal quick commands
  term_quick_cmds: 'Commands',
  qc_title: 'Quick Commands',
  qc_empty: 'No quick commands yet. Click the + in the top right to create one.',
  qc_move_up: 'Move up',
  qc_move_down: 'Move down',
  qc_auto_tag: 'Auto',
  qc_add_title: 'Add Quick Command',
  qc_edit_title: 'Edit Quick Command',
  qc_name: 'Name',
  qc_name_placeholder: 'e.g. Check disk usage',
  qc_content: 'Command',
  qc_content_placeholder: 'e.g. du -sh * | sort -h',
  qc_auto: 'Auto-run',
  qc_save: 'Save',
  qc_cancel: 'Cancel',
  qc_name_required: 'Name is required',
  qc_content_required: 'Command content is required',
  qc_saved: 'Quick command saved',
  qc_save_failed: 'Failed to save quick command',
  qc_deleted: 'Deleted',
  qc_load_failed: 'Failed to load quick commands',
  qc_retry: 'Retry',
  err_quickcmds_load_failed: 'Failed to load quick commands: {detail}',
  err_quickcmds_save_failed: 'Failed to save quick commands: {detail}',
  // Custom environment variables (Settings → Runtime environment)
  err_dsh_env_name_required: 'The variable name is required',
  err_dsh_env_name_invalid: 'Variable name {name} is invalid: use only letters, digits and underscores, and do not start with a digit',
  err_dsh_env_name_reserved: 'Variable name {name} is reserved and cannot be customized',
  err_dsh_env_duplicate: 'Duplicate variable name {name}',
  err_dsh_env_too_many: 'At most {max} custom environment variables are allowed',
  err_dsh_env_value_too_long: 'The value of {name} is too long (at most {max} bytes)',
  err_dsh_env_value_invalid: 'The value of {name} contains an invalid character',
  err_dsh_env_load_failed: 'Failed to load custom environment variables: {detail}',
  err_dsh_env_save_failed: 'Failed to save custom environment variables: {detail}',
  err_dsh_env_variables_missing: 'The request is missing the variables field (send an empty array to clear the table)',
  qc_delete_confirm_title: 'Delete Quick Command',
  qc_delete_confirm_msg: 'Delete quick command "{name}"?',
  qc_not_connected: 'Terminal not connected, cannot run',

  // Versions and updates
  update_dsh_ver: 'dsh service version',
  update_market_ver: 'Plugin market version',
  update_advanced_ver: 'Enhanced plugin version',
  update_check: 'Check',
  update_local_ver: 'Local version',
  update_latest_ver: 'Latest version',
  update_no_new: 'No update available',
  update_release_notes: 'Release notes',
  // The "release notes" dialog opened by clicking a version number (dsh version list only,
  // see ReleaseNotesDialog.vue). The two "no content" messages are deliberately distinct:
  // fetch failed now (retryable) vs. nothing published for that version. The empty message
  // must state the coverage — notes are only fetched for the 10 most recent releases
  // (backend dshNotesReleases), so older versions can never show anything.
  release_notes_title: 'Release notes',
  release_notes_loading: 'Loading release notes…',
  release_notes_unavailable: 'Could not fetch the release notes for this version (network unreachable or GitHub API rate limited). Close this dialog and click again to retry.',
  release_notes_empty: 'No release notes for this version (notes only cover the 10 most recent releases).',
  update_error_unknown: 'Unknown error',

  // Shared: a component that has no version installed
  not_installed: 'Not installed',

  // dsh service versions (download / delete / switch)
  dsh_ver_dialog_title: 'dsh service versions',
  dsh_ver_dialog_desc: 'Each version is installed in isolation — download any version and switch to it',
  dsh_ver_hide_alpha: 'Hide alpha',
  dsh_ver_hide_alpha_hint: 'Hide alpha versions you have not installed (installed and in-use ones stay visible)',
  dsh_ver_hide_alpha_empty: 'Every version in this list is alpha; hidden by your setting',
  dsh_ver_refresh: 'Refresh',
  dsh_ver_refreshing: 'Refreshing…',
  dsh_ver_loading: 'Loading version list…',
  dsh_ver_empty: 'No versions available',
  dsh_ver_active: 'In use',
  dsh_ver_installed: 'Installed',
  dsh_ver_download: 'Download',
  dsh_ver_delete: 'Delete',
  dsh_ver_switch: 'Switch',
  dsh_ver_cancel: 'Cancel',
  dsh_ver_phase_downloading: 'Downloading from {mirror}…',
  dsh_ver_phase_installing: 'Processing dependency packages…',
  dsh_ver_phase_verifying: 'Verifying the install and applying the compatibility patch…',
  dsh_ver_fetched: '{n} packages fetched',
  dsh_ver_no_pause: 'Downloads and installs cannot be paused; cancelling removes the install directory and the download cache.',
  dsh_ver_toast_done: '"{v}" downloaded — click "Switch" to use it',
  dsh_ver_cancelled: 'Download cancelled; install directory and download cache removed',
  dsh_ver_deleted: 'dsh {v} deleted',
  dsh_ver_switched: 'Switched to dsh {v}, restarting the service…',
  dsh_ver_cancel_confirm_title: 'Cancel download',
  dsh_ver_cancel_confirm_msg: 'Cancel this download? The partially installed directory and the npm download cache are both removed, so you will need to download again.',
  dsh_ver_cancel_confirm_ok: 'Cancel download',
  dsh_ver_delete_confirm_title: 'Delete this version',
  dsh_ver_delete_confirm_msg: 'Delete dsh {v}? You will need to download it again before you can use it.',
  dsh_ver_delete_confirm_ok: 'Delete',
  dsh_ver_switch_confirm_title: 'Switch dsh version',
  dsh_ver_switch_confirm_msg: 'Switch to dsh {v}? The dsh service is stopped and restarted with that version, so the service is briefly interrupted.',
  dsh_ver_switch_confirm_ok: 'Switch and restart',
  dsh_ver_deprecated: 'Unsupported',
  dsh_ver_switch_to_latest: 'Switch to {v}',
  dsh_ver_switch_from_deprecated_msg: 'The dsh {cur} in use is no longer supported, and you cannot switch back to it. Switch to dsh {v}? This stops the dsh service and restarts it with that version, so expect a short interruption.',

  // Managed plugins (plugin market dshmarket / enhanced plugin dsh-fnos-advanced): plain
  // profile plugins, installed by the console when missing. Both share one dialog and one
  // set of strings; {name} is injected per plugin.
  plugin_dialog_market_name: 'Plugin market',
  plugin_dialog_advanced_name: 'Enhanced plugin',
  plugin_dialog_installing: 'Installing {name}…',
  plugin_dialog_removing: 'Removing {name}…',
  plugin_dialog_busy_hint: "Install and removal run through the dsh plugin command; dsh restarts afterwards so the change takes effect (a short service interruption).",
  plugin_dialog_market_desc: 'The plugin market is not installed yet. Install it to browse, install and manage plugins from the market.',
  plugin_dialog_advanced_desc: 'The enhanced plugin is not installed yet. Install it to pick fnOS directories directly from the workspace directory picker and open workspace folders in fnOS Desktop / App.',
  plugin_dialog_advanced_after_install:
    'Configure the authorization entry under Plugins > Installed plugins > dsh-fnos-advanced',
  // The dsh service is not ready, so whether the plugin is installed is unknown — not "not installed".
  plugin_dialog_detect_unavailable: 'The version of {name} is not known right now: the dsh service is not ready yet (starting or stopped). It is re-checked automatically once dsh is up.',
  plugin_dialog_install_target: 'The latest version will be installed: {v}',
  plugin_dialog_latest_unknown:
    'The latest version is not known right now. Close this dialog and press "Check" on the overview page to retry.',
  plugin_dialog_toast_done: '{action} finished',
  plugin_dialog_toast_done_generic: '{name} operation finished',
  plugin_dialog_install_btn: 'Install',
  plugin_dialog_update_btn: 'Update',
  plugin_dialog_remove_btn: 'Uninstall',
  plugin_dialog_remove_confirm_title: 'Uninstall {name}',
  plugin_dialog_market_remove_confirm_msg: 'Uninstall the plugin market? Installed plugins are unaffected, but you will need to install the market again to manage them.',
  plugin_dialog_advanced_remove_confirm_msg: 'Uninstall the enhanced plugin? The "Choose fnOS directory" button and the workspace "Open folder" entry will disappear until it is installed again.',
  plugin_dialog_remove_confirm_ok: 'Uninstall',
  // --- User-facing texts returned by the backend (code + params, see backend/uimsg.go) ---
  err_config_format: 'Invalid configuration format',
  err_password_weak: 'Password does not meet the requirements: {detail}',
  err_ttl_min: 'Login validity must be greater than 0 hours',
  err_ttl_max: 'Login validity cannot exceed 720 hours (30 days)',
  err_mem_too_big: 'The dsh memory limit cannot exceed 65536 MB (64 GB)',
  err_npm_registry_invalid: 'Unknown npm registry: {registry}',
  err_mem_zero: 'The dsh memory limit must be greater than 0 MB',
  err_mem_too_low: 'The node heap limit is too low, raise it (at least {min} MB)',
  err_port_proxy_range: 'The proxy port must be between {min} and {max}',
  err_port_dsh_range: 'The dsh port must be between {min} and {max}',
  err_port_same: 'The proxy port cannot be the same as the dsh port',
  err_save_failed: 'Save failed: {detail}',
  err_log_not_configured: 'No log file configured',
  err_log_read_failed: 'Failed to read the log: {detail}',
  err_log_missing: 'The log file does not exist',
  err_dsh_running: 'dsh is already running',
  err_no_dsh_version: 'The dsh service is not installed: download a version from the version list on the overview page, then press Switch',
  err_dsh_start_failed: 'Failed to start: {detail}',
  err_dsh_stop_failed: 'Failed to stop: {detail}',
  err_plugin_list_failed: 'Failed to list plugins: {detail}',
  err_need_plugin_name: 'Missing plugin name',
  err_plugin_name_invalid: 'Invalid plugin name (npm package names only)',
  err_plugin_profile_failed: 'Failed to read or write the profile: {detail}',
  err_plugin_profile_busy: 'A plugin operation is in progress (the profile manifest is being read or written). Retry after it finishes.',
  err_plugin_not_bundle: 'This plugin does not declare dsh.bundle, so it cannot be toggled as an official plugin layer.',
  err_plugin_incompatible: 'Plugin {pkg} is incompatible with dsh {runtime} ({requirement}). Enabling it may crash dsh or make it skip the plugin. Update the plugin, or grant the exact-version exemption in dsh\'s plugin manager.',
  err_plugin_remove_failed: 'Uninstall failed: {detail}',
  // Install plugin (spec validation and the background task in plugin_install.go)
  err_plugin_spec_empty: 'Enter the plugin to install (package name, name@version, repository URL, local directory, or an install command)',
  err_plugin_spec_too_long: 'The install spec is too long (at most {max} characters)',
  err_plugin_spec_invalid: 'The install spec must be a single line (remove the line breaks and retry)',
  err_plugin_spec_option: 'The install spec must not start with - (it would be read as a command option)',
  err_plugin_spec_relative: 'A local directory must be an absolute path (the console cannot know what a relative path refers to)',
  err_plugin_spec_url: 'The URL must point at a Git repository or a .tgz package',
  err_plugin_spec_name: 'Unrecognized install spec: not an npm package (optionally with @version), a repository URL, or an absolute path',
  err_plugin_path_missing: 'The local path does not exist: {path}',
  err_plugin_path_not_dir: 'The local path is neither a directory nor a .tgz package: {path}',
  err_plugin_cmd_profile: 'The console manages the web profile only; cannot install into {profile}',
  err_plugin_cmd_profile_missing: 'The --profile flag in the install command has no profile name',
  err_plugin_cmd_only_add: 'Only `dsh plugin add <spec>` install commands are supported',
  err_plugin_cmd_only_add_got: 'Only `dsh plugin add <spec>` install commands are supported (got {cmd})',
  err_plugin_cmd_option: 'The install command cannot carry options such as {option}; choose the npm registry in Settings',
  err_plugin_cmd_target: 'Install one plugin at a time (got {count})',
  err_plugin_install_running: 'Another plugin install is already running; wait for it to finish',
  err_plugin_install_busy: 'A plugin operation is in progress; wait for it to finish before installing',
  err_plugin_install_failed: 'Install failed (registry: {mirror}): {detail}; switch the npm registry in Settings and retry',
  err_plugin_detail_failed: 'Could not read the plugin details: {detail}',
  err_plugin_update_check_failed: 'Could not check for updates (registry: {mirror}): {detail}',
  err_plugin_update_not_registry: 'This plugin was not installed from an npm registry ({spec}), so version updates cannot be checked',
  err_need_id: 'Missing id',
  err_uid_missing: 'Cannot determine the current user UID',
  err_need_path: 'Missing path',
  err_bad_request: 'Malformed request: {detail}',
  err_path_convert_failed: 'Path conversion failed: {detail}',
  err_kind_invalid: 'kind must be harness, dsh or market',
  err_need_version: 'Missing version',
  err_backup_list_failed: 'Failed to read the backup list: {detail}',
  err_need_name: 'Missing name',
  err_plugin_busy: 'Another update or plugin operation is running; wait for it to finish and retry',
  err_plugin_cmd_running: 'The console is running a dsh plugin command. Anything that stops dsh would interrupt it and leave a stale profile lock (plugin listing/installing fails afterwards); wait for it to finish and retry',
  err_market_op_running: 'The plugin market is {detail}. Anything that stops dsh would interrupt it and leave a stale profile lock (plugin listing/installing fails afterwards); wait for it or cancel it in the market first',
  err_dsh_manager_unavailable: 'The dsh manager is unavailable',
  err_plugin_detect_failed: 'Failed to detect plugin {pkg} (dsh plugin --profile {profile} list): {detail}',
  err_plugin_op_failed: 'Plugin {pkg} operation failed (registry: {mirror}): {detail}; switch the npm registry in Settings and retry',
  err_plugin_cmd_failed: 'dsh {cmd} failed: {detail}',
  err_plugin_latest_failed: 'Failed to fetch the latest version of {pkg} (registry: {mirror}): {detail}',
  err_plugin_restart_failed: 'Failed to restart dsh (plugin changes are on disk; restart the console to apply): {detail}',
  err_plugin_restart_exited: 'dsh exited right after restart (the new plugin may be incompatible with the current dsh version); check the console logs',
  err_plugin_restart_timeout: 'dsh did not become ready within 30 seconds after restart; check the console logs',
  err_version_install_running: 'dsh {version} is already being installed; wait for it to finish or cancel it first',
  err_version_op_busy: 'Another dsh version operation is running; try again in a moment',
  err_version_invalid: 'Invalid version: {version}',
  err_version_installed: 'dsh {version} is already installed',
  err_version_below_min: 'dsh {version} is below the oldest version the console supports ({min})',
  err_version_deprecated: 'dsh {version} is no longer supported (below the oldest version the console supports, {min}), so it cannot be switched to',
  err_version_not_installed: 'dsh {version} is not installed yet; download it first',
  err_version_current: 'dsh {version} is already the current version',
  err_version_in_use: 'dsh {version} is in use; switch to another version before deleting it',
  err_version_missing: 'dsh {version} is not installed',
  err_version_delete_failed: 'Failed to delete dsh {version}: {detail}',
  err_install_prepare_failed: 'Failed to prepare the install directory: {detail}',
  err_verify_no_binary: 'No runnable dsh binary in the install directory ({path})',
  err_verify_exec_failed: 'dsh -V failed: {detail}',
  err_verify_version_mismatch: 'Installed version is {got} but {want} was requested',
  err_install_mirror_failed: 'Failed to install dsh {version} from {mirror} (check the network, or switch the npm registry in Settings and retry): {detail}',
  err_data_op_busy: 'Another update, backup or restore operation is running; wait for it to finish and retry',
  err_backup_running: 'A backup is already running',
  err_backup_busy: 'Another update or restore operation is running; back up after it finishes',
  err_restore_busy_backup: 'dsh data is being backed up; cancel the backup or wait for it to finish before restoring',
  err_restore_busy: 'Another update or backup operation is running; restore after it finishes',
  err_backup_no_home: 'Cannot determine the current home directory',
  err_backup_no_dsh_dir: 'The .dsh directory does not exist',
  err_backup_bad_name: 'Invalid backup file name: {name}',
  err_backup_in_flight: 'This backup is still being written; wait for it to finish or cancel it first',
  err_restore_remove_failed: 'Failed to remove the ~/.dsh directory: {detail}',
  err_restore_extract_failed: 'Failed to extract the backup: {detail}',
  err_backup_bad_path: 'Invalid backup path: {path}',
  err_backup_missing: 'The backup file does not exist: {detail}',
  msg_plugin_from_mirror: 'Working on {pkg} via {mirror}',
  msg_plugin_install_started: 'Installing {pkg}',
  msg_plugin_install_done: 'Installed {pkg}',
  msg_plugin_installing: 'Installing {pkg}@{version}',
  msg_plugin_restarting: 'Restarting the dsh service so the plugin change takes effect ({pkg})',
  msg_install_from_mirror: 'Downloading {pkg}@{version} from {mirror}',
  msg_install_done: 'dsh {version} installed',
  msg_verifying: 'Verifying the installation and applying compatibility patches',
  msg_visitor_gateway_removed: 'Gateway record deleted (it will reappear if the user visits again)',
  msg_visitor_not_found: 'That visitor does not exist',
  msg_visitor_kicked: 'Signed that visitor out',

  account_title: 'DeepSeek account',
  account_card_desc: 'Sign in to an official account to use the official API; add several accounts and switch between them with one click.',
  account_desc: 'Sign in to an official account to use the official API; add several accounts and switch between them with one click. Follow the steps below to authorize in your browser.',
  account_desc_callback: 'After authorizing, your browser stops on an unreachable 127.0.0.1 address — that means the authorization succeeded; paste that address below.',
  account_step_authorize: 'Open the authorization link',
  account_step_authorize_hint: 'Authorize with the account you want to add in a new tab.',
  account_step_callback: 'Paste the callback link',
  account_step_callback_hint: 'Copy the whole link from the browser address bar and paste it below.',
  account_login_starting: 'Getting the authorization link…',
  account_retry: 'Retry',
  account_add_dialog_title: 'Add DeepSeek account',
  account_signed_in: 'Signed in',
  account_signed_out: 'Not signed in',
  account_signed_out_desc: 'Sign in to a DeepSeek official account to manage several accounts here.',
  account_unavailable: 'Cannot read the account state from dsh (not ready or stopped)',
  account_dsh_starting: 'dsh is starting; the account state will refresh automatically once it is ready',
  account_balance: 'Balance',
  account_bonus: 'Bonus',
  account_login: 'Sign in',
  account_login_copy_link: 'Copy authorization link',
  account_login_open_link: 'Open authorization page',
  account_link_copied: 'Authorization link copied',
  account_callback_placeholder: 'http://127.0.0.1:3079/oauth/callback?code=…&state=…',
  account_login_tip: 'To authorize on another browser or device, copy the authorization link and open it there.',
  account_login_submit: 'Finish sign-in',
  account_login_submitting: 'Finishing sign-in…',
  account_login_need_url: 'Paste the callback link first',
  account_login_done: 'Signed in to the DeepSeek account',
  account_login_failed: 'Account sign-in failed',
  account_cancel: 'Cancel',
  account_logout: 'Sign out',
  account_logout_done: 'Signed out of the DeepSeek account',
  account_logout_failed: 'Sign-out failed',
  account_logout_confirm_title: 'Sign out of the DeepSeek account',
  account_logout_confirm_body: 'dsh stops using this account (it stays in the list so you can switch back; use "Remove" to delete it for good). Sign out?',
  err_account_login_expired: 'Authorization timed out (10 minutes). Start the sign-in again.',
  err_account_login_not_pending: 'There is no sign-in waiting for authorization (it may have expired or completed). Click "Sign in" again.',
  err_account_callback_invalid: 'The callback link is invalid or does not match this sign-in (state check failed). Start the sign-in again.',
  err_account_init_failed: 'Could not start authorization with the DeepSeek platform: {detail}',
  err_account_exchange_failed: 'Could not exchange the authorization code for credentials (platform rejected: {detail})',
  err_account_store_failed: 'Could not write the account credentials: {detail}',
  err_account_vault_failed: 'Failed to read or write the account vault: {detail}',
  err_account_dsh_unavailable: 'The dsh service is not ready or stopped, so the account state is unavailable',
  account_list_title: 'Accounts',
  account_in_use: 'In use',
  account_switch: 'Switch',
  account_switch_done: 'Switched to {contact}',
  account_switch_login_done: 'Signed in as {contact}',
  account_switch_failed: 'Switching account failed',
  account_remove: 'Remove',
  account_removed: 'Removed {contact}',
  account_remove_failed: 'Removing the account failed',
  account_remove_confirm_title: 'Remove account',
  account_remove_confirm_body: 'This deletes {contact} credentials on this device and asks the platform to revoke its token; you will have to sign in again to use it. Remove it?',
  account_add: 'Add account',
  account_unknown: 'Unnamed account',
  err_account_not_found: 'No such account in the account vault',
  msg_account_login_cancelled: 'Sign-in cancelled',
  msg_account_login_done: 'Signed in to DeepSeek account {contact}',
}

const dict: Record<Locale, Record<string, string>> = { zh, en }

/** 前端界面文案的合法 key（由中文词典推导）。 */
export type I18nKey = keyof typeof zh

// setLocalePref 是唯一的写入口：偏好与解析后的语言必须一起更新（auto 要重新判定），
// 并落 localStorage 供下次启动与 index.html 的首屏脚本读取。
export function setLocalePref(p: LocalePref) {
  localePref.value = p
  locale.value = resolveLocale(p)
  applyDocumentLang(locale.value)
  try {
    localStorage.setItem(LOCALE_KEY, p)
  } catch {
    /* 隐私模式：本次会话内仍生效 */
  }
}

// 显式选语言（等价于 setLocalePref('zh'|'en')）：会退出自动档，这是用户点选后的预期。
export function setLocale(l: Locale) {
  setLocalePref(l)
}

// tr 是本模块的翻译实现：useI18n().t 与下面的 uiText / uiErrText 共用。
// 取不到 key 时返回 key 本身（调用方据此判断「这条没有译文」）。
// npm 镜像源的 slug（后端只下发这个，见 backend/server.go 的 npmMirror）：参数值正好是
// 其中一种时替换成当前语言的显示名，否则原样替换（detail / version / 包名等）。
// 这样 `err_plugin_op_failed`、`msg_install_from_mirror` 这些文案里的「镜像源：aliyun」
// 在中文界面显示「阿里云」、英文界面显示「Aliyun」，后端不必猜界面语言。
const MIRROR_REGISTRY_SLUGS = new Set(['aliyun', 'tencent', 'huawei', 'npmjs'])
function localizeParam(value: string | number): string {
  const text = String(value)
  if (!MIRROR_REGISTRY_SLUGS.has(text)) return text
  const key = `settings_npm_registry_${text}`
  const translated = tr(key)
  return translated === key ? text : translated // 字典没收录时退回 slug，不显示 key
}

function tr(key: string, params?: Record<string, string | number>): string {
  let s = dict[locale.value][key]
  if (s === undefined) s = dict.zh[key]
  if (s === undefined) s = key
  if (params) {
    for (const k of Object.keys(params)) {
      s = s.replace(new RegExp(`\\{${k}\\}`, 'g'), localizeParam(params[k]))
    }
  }
  return s
}

// 对外的 t 只接受字典里真实存在的 key：拼错、改名漏改都会在 vue-tsc 阶段暴露。
// 后端下发的动态 code 走下面的 uiText/uiErrText（它们内部用 tr，允许未知 code 回退原文）。
function t(key: I18nKey, params?: Record<string, string | number>): string {
  return tr(key, params)
}

export function useI18n() {
  return { locale, localePref, t, setLocale, setLocalePref }
}

// --- 后端返回文案的本地化 ---
//
// 后端返回的是「原文 + code + 参数」（见 backend/uimsg.go）：有 code 且字典命中就用当前
// 语言的译文，否则回退到后端给的中文原文。这样 toast / 进度行 / 弹窗诊断都随语言切换，
// 而旧版前端遇到新 code 也只是显示原文，不会白屏或显示 key。

// UIRefLike 是后端文案引用的结构（与 serverapi 的 UIRef 一致，这里只做结构约束，
// 避免 composable 反向依赖 serverapi）。
export interface UIRefLike {
  code?: string
  params?: Record<string, string>
}

// uiText 渲染一条「原文 + 引用」：优先译文，其次原文，最后 fallback。
export function uiText(text?: string, ref?: UIRefLike, fallback = ''): string {
  if (ref?.code) {
    const s = tr(ref.code, ref.params)
    if (s !== ref.code) return s
  }
  return text || fallback
}

// uiErrText 渲染一个抛出的错误（通常是 serverapi 的 ApiError）。
export function uiErrText(e: unknown, fallback = ''): string {
  const err = e as { code?: string; params?: Record<string, string>; message?: string } | null
  return uiText(err?.message, err ?? undefined, fallback)
}
