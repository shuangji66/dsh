// API client. The frontend is served over the unix admin socket under a baseurl
// prefix fronted by nginx. The backend injects a <base href> tag into index.html
// at runtime with the real baseurl, so we resolve API paths against
// document.baseURI (which reflects that baseurl) rather than the build-time
// relative BASE_URL — the prefix is NOT known at build time.
function runtimeBase(): string {
  if (typeof document !== 'undefined' && document.baseURI) {
    const p = new URL(document.baseURI).pathname
    return p.endsWith('/') ? p.slice(0, -1) : p
  }
  return import.meta.env.BASE_URL.replace(/\/$/, '') || ''
}

// sseUrl builds an absolute URL for a Server-Sent Events endpoint under the
// runtime base path (used by the overview visitor list and the log view).
export function sseUrl(path: string): string {
  return runtimeBase() + path
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  // 用 Headers 合并：直接 {...init} 时，调用方传进来的 headers 会整份顶掉默认的
  // Content-Type（POST 变成无 Content-Type，后端解析不到 JSON）。
  const headers = new Headers({ 'Content-Type': 'application/json' })
  if (init?.headers) new Headers(init.headers).forEach((v, k) => headers.set(k, v))
  const res = await fetch(runtimeBase() + path, { ...init, headers })
  const data = await res.json().catch(() => null)
  if (!res.ok) {
    throw apiErrorFrom(data, res.status)
  }
  return data as T
}

export interface RuntimeInfo {
  configFile: string
  adminSock: string
  adminBaseURL: string
  appName: string
  fnosAvailable: boolean
  // 控制台入口下的 dsh 反代路径（/app/Harness/dsh/）。App 的网关鉴权按入口注入，
  // 跨到另一个 dsh 网关入口会带不过去，所以「飞牛入口」用这一条。
  // 注意：这是控制台 entry 下的子路径，不是独立的 gatewayPrefix。
  consoleDshURL?: string
  // 当前访问环境下的飞牛入口地址（控制台访问源 + dsh 挂载 baseurl），
  // 后端拿不到访问地址时为空，前端退回浏览器自身地址自行换算。
  fnosEntryURL?: string
  proxyPort: number
  // 当前 node 版本自身的堆上限（MB，由 v8.getHeapStatistics().heap_size_limit 折算）。
  // 即「自动设置」时 dsh 实际拿到的上限：开关打开时输入框展示它，而不是持久化的手动值。
  // 后端探测不到时为 0（此时前端显示空）。
  nodeHeapLimitMB?: number
  // 主目录（资源页）：主目录固定为本应用的 shares 目录，不可切换。
  defaultHomeSemantic: string // 主目录的相对/语义路径，如 /var/apps/Harness/shares/Harness
  defaultHomeDir: string // 主目录的实际系统路径（dsh 的 HOME）
}

export interface AppConfig {
  dshPort: number
  // 反向代理监听端口（外部端口访问），默认 3079，随配置持久化。
  // 与 dshPort 不同：它由 harness 自己监听，保存后即时重绑生效，无需重启 dsh。
  proxyPort: number
  // 「代理dsh」：只影响 dsh 进程自身的出网（下发 http_proxy/https_proxy 等），默认关闭。
  // 控制台自身的版本检测、dsh 版本安装与插件安装都不走这个代理。
  proxyEnabled: boolean
  proxyAddr: string
  // 设置页「npm 镜像源」：dsh 服务与两个受管插件安装/更新/版本检测时使用的 registry。
  // 取值 aliyun / tencent / huawei / npmjs，默认 aliyun（阿里云）；只用所选源。
  npmRegistry: string
  // 「加速dsh」（默认开启）：把上面选中的源以 PNPM_CONFIG_REGISTRY /
  // NPM_CONFIG_REGISTRY 注入 dsh 进程，dsh 派生的 pnpm / npm 也走该源。
  // 保存后需重启 dsh 才生效（后端见 config.go 的 NpmEnvEnabled 与 dsh.go 的 buildEnv）。
  npmEnvEnabled: boolean
  authEnabled: boolean
  password?: string
  authTTLHours: number
  // node 堆内存上限（MB）。未设置时由后端按当前 node 版本自身的堆上限补齐
  // （见 runtime.nodeHeapLimitMB），不再写死 2048。
  dshMemLimit: number
  dshMemAuto: boolean
  // 「自定义环境变量」开关（默认关闭）：打开后把 dsh-env.json 里的变量注入 dsh 进程。
  // 变量值加密落盘（见后端 dsh_env.go）；保存配置后仍需重启 dsh 才生效。
  dshEnvEnabled: boolean
  // 当前生效的托管 Node.js 版本（由运行时页管理；设置页只原样回传，不编辑）。
  nodeVersion?: string
}

// 托管 Node.js 运行时（运行时页）
export interface NodeVersionEntry {
  version: string
  active: boolean
  sizeBytes?: number
}

export interface NodeInstallJob {
  version?: string
  action?: 'install' | 'update' | string
  phase?: string
  message?: string
  messageRef?: UIRef
  error?: string
  errorRef?: UIRef
  cancelled?: boolean
  running?: boolean
  progress?: number
  total?: number
  seq?: number
}

export interface OptionalToolStatus {
  tool: string
  supported: boolean
  required: boolean
  installed: boolean
  version: string
  sizeBytes?: number
  latest?: string
  updateAvailable: boolean
  checkError?: string
  checkErrorRef?: UIRef
  job?: NodeInstallJob
}

export interface ToolAuthStatus {
  tool: string
  installed: boolean
  loggedIn: boolean
  host?: string
  account?: string
  error?: string
}

export interface NodeRuntimeStatus {
  supported: boolean
  required: boolean
  series: string
  installed: boolean
  version: string
  path: string
  npmPath: string
  sizeBytes?: number
  versions: NodeVersionEntry[]
  latest?: string
  updateAvailable: boolean
  checkedAt?: string
  checkError?: string
  checkErrorRef?: UIRef
  job?: NodeInstallJob
  pnpmVersion?: string
  pnpmInstalled?: boolean
}

// MCP 管理页（profile patch 行 + credentials）
export interface McpKV {
  key: string
  value?: string
  secret?: boolean
  ref?: string
  configured?: boolean
}

export interface McpServer {
  id: string
  name: string
  origin: 'profile' | 'home' | 'servers' | 'external' | string
  transport: string
  command?: string
  args?: string[]
  env?: McpKV[]
  cwd?: string
  url?: string
  headers?: McpKV[]
  enabled: boolean
  editable: boolean
  removable: boolean
  toggleable: boolean
  readonlyReason?: string
  unrecognized?: boolean
  oauth?: boolean
  builtin?: boolean
}

export interface McpListResponse {
  ok: boolean
  available: boolean
  // dsh 的「连接器」界面插件是否启用（只影响 dsh 内 UI，不影响 MCP 运行）
  connectorsEnabled?: boolean
  revision: string
  servers: McpServer[]
}

export interface McpKVInput {
  key: string
  value: string
  secret?: boolean
  ref?: string
}

export interface McpSavePayload {
  revision: string
  id?: string
  name: string
  transport: string
  command?: string
  args?: string[]
  env?: McpKVInput[]
  cwd?: string
  url?: string
  headers?: McpKVInput[]
}

// 自定义运行时（模型经内置 MCP runtime_register 注册，运行时页查看/删除）
export interface CustomRuntimeBinLink {
  name: string
  path: string
}

export interface CustomRuntimeView {
  name: string
  version: string
  description: string
  source_type: string
  source_ref?: string
  bins: CustomRuntimeBinLink[]
  installed_at: string
  installed: boolean
  missing?: string[]
  commands: string[]
  size_bytes?: number
}

export interface BrowserRuntimeStatus {
  supported: boolean
  installed: boolean
  version: string
  kernelVersion?: string
  kernelBuild?: string
  available: boolean
  problem?: string
  sizeBytes?: number
  latest?: string
  updateAvailable: boolean
  checkError?: string
  checkErrorRef?: UIRef
  job?: NodeInstallJob
  root?: string
}

export interface DshStatus {
  running: boolean
  pid: number
  startedAt: string
  // 该 PID 进程已运行的秒数：后端按 /proc/<pid>/stat 的启动时刻算（装插件自重启换 PID
  // 后会归零），进程未运行或读不到时为 0。由 /api/dsh/stream 每秒推送。
  uptimeSeconds?: number
  dshPort: number
  proxyPort: number
  locked: boolean
  // 本代 dsh 的访问凭据是否已可用（后端 DshManager.SessionSettled + 进程在）。与 running
  // 是两件事：进程刚起来时控制台还没换到会话 cookie，带凭据的接口（账号状态等）必然失败。
  // 概览页的账号卡片据此区分「正在启动」与「真的读不到」，并在它由 false 变 true 时自动
  // 补拉账号快照（见 stores/account.ts）。旧版后端不带这个字段（按未就绪处理）。
  ready?: boolean
  cpuPercent?: number
  memoryMB?: number
}

export interface Visitor {
  id: string
  ip: string
  // 访问来源：port = 端口访问（带 harness 会话 cookie，可在列表里注销）；
  // gateway = 飞牛网关访问（飞牛 OS 已完成登录认证，没有 cookie、不支持注销）。
  // 后端总是下发该字段；旧版后端不带时按 port 处理。
  source?: 'port' | 'gateway'
  // 仅网关访问：飞牛 OS 用户名 / 是否管理员（X-Trim-Username、X-Trim-Isadmin）
  username?: string
  admin?: boolean
  lastAccess: string
  // 登录有效期至；网关访问没有登录有效期，后端下发零值时间。
  expiresAt: string
}

export interface PluginInfo {
  name: string
  version: string
  resolved?: string
  // 该插件是否声明了 dsh.bundle.patch（官方插件页里的「可启停项」）。为 false 的是普通
  // 依赖：不在 dsh.profile.bundles 里，控制台因此不渲染启停开关（后端也会拒绝）。
  bundle?: boolean
  // 该插件是否未在官方 dsh.profile.bundles 中启用（前端据此显示启停状态）
  disabled?: boolean
  // 该插件被启用后是否需要重启 dsh 服务才能生效（客户端插件/带原生依赖）
  needsRestart?: boolean
}

// 设置页 → 运行环境 → 自定义环境变量（值由后端加密落盘，接口收发明文）
export interface DshEnvVar {
  name: string
  value: string
}

export interface DshEnvPayload {
  ok: boolean
  path: string
  variables: DshEnvVar[]
  // 控制台保留的变量名/前缀（后端是唯一权威，前端只用它们做即时校验）
  reserved: string[]
  reservedPrefixes: string[]
  max: number
}

// 终端页：用户自定义快捷指令（持久化到后端文件）
export interface QuickCmd {
  id: string
  name: string
  content: string
  auto: boolean
}

// 终端活动会话摘要（后端 /api/sessions 返回，前端启动时据此恢复会话）
export interface SessionInfo {
  id: string
  created: string
  size: number
  exited: boolean
}

export interface SettingsPayload {
  config: AppConfig
  // 后端永不回传明文 password（见 handleGetSettings）；用这个标志判断「已设过密码」。
  hasPassword?: boolean
  locked: boolean
  runtime: RuntimeInfo
  status: DshStatus
}

// 更新检测结果（dsh 服务 / 插件市场 / 增强插件 各一份）
export interface UpdateStatus {
  kind: UpdateKind
  localVersion: string
  latestVersion: string
  hasUpdate: boolean
  checkedAt: string
  error?: string
  // 最新 release 的更新内容（正文，不含标题；可能为空串。插件来自 npm，恒为空）
  releaseNotes?: string
  // 流程阶段：''(空闲) / installing(安装中) / removing(卸载中)
  phase?: string
  // 最近一次操作是否被用户主动取消
  cancelled?: boolean
  // 当前阶段的说明/实时尾行（仅受管插件：`dsh plugin …` 的输出尾行与「正在重启 dsh」等）。
  message?: string
  // error/message 的界面文案引用（code + 参数）：前端优先按它走 i18n，见 uiText()。
  errorRef?: UIRef
  messageRef?: UIRef
  // 仅受管插件（市场 / 增强插件）：`dsh plugin --profile web list` 的检测诊断
  // （解释「为什么检测不到」）。字段名沿用 marketDir。
  marketDir?: string
  // 仅受管插件：这次**没查到**本机装的是哪一版（dsh 服务未就绪 / 没选中版本 / 命令报错）。
  // 为真时 localVersion 为空**不代表「未安装」**—— 界面上显示「—」而不是「未安装」。
  // 首帧（还没检测过）也是 true：没检测过 = 不知道。
  unavailable?: boolean
  // 仅受管插件：第几次插件操作（后端每次安装/更新/卸载自增，两个插件共用计数器）。
  // 前端「结果只提示一次」用它做去重键 —— 只按 phase+error 去重时，「装成功」之后
  // 「卸载成功」的结果会被吞掉。
  seq?: number
}

export type UpdateKind = 'dsh' | 'market' | 'advanced'

// 后台定时检测缓存的单插件更新结论（GET /api/plugins/updates）。只有有更新的才在表里。
export interface PluginUpdateEntry {
  latestVersion: string
  hasUpdate: boolean
}

// 插件更新检查（GET /api/plugins/update-check）。
export interface PluginUpdateCheck {
  ok: boolean
  name: string
  current: string
  latest?: string
  hasUpdate: boolean
}

// 插件详情文档（GET /api/plugins/detail）。
export interface PluginDetailPayload {
  ok: boolean
  // found：有正文；none：既没有 meta.detail 也没有 README
  status: 'found' | 'none'
  // locale：meta.detail 指定的文档；readme：兜底读到的 README
  origin?: 'locale' | 'readme'
  path?: string
  markdown?: string
}

// 插件页「安装插件」的后台任务状态（GET /api/plugins/install/status）。
//
// 安装是异步的：pnpm 下载/构建可能要几十秒到几分钟，同步请求会被平台网关掐断
// （见后端 plugin_install.go）。POST 只负责入队，进度与结果都从这份状态读。
export interface PluginInstallStatus {
  running: boolean
  // installing（进行中）/ done（成功）/ failed（失败）
  phase?: 'installing' | 'done' | 'failed'
  spec?: string
  // 装进来的包名与版本（Git 仓库/本地目录也能从 profile 清单里认出来；
  // 认不出时为空，界面仍提示「安装完成」）
  name?: string
  version?: string
  // 需要重启 dsh 服务新装的插件才会生效（bundle / 客户端插件 / 原生依赖）
  restart?: boolean
  message?: string
  messageRef?: UIRef
  error?: string
  errorRef?: UIRef
}

// 由控制台管理的 profile 插件（同一套弹窗与动作流程，见 ManagedPluginDialog.vue）。
export type ManagedPluginKind = 'market' | 'advanced'

// 市场诊断信息（GET /api/market/info）
export interface MarketInfo {
  ok: boolean
  // installed 为 false 时前端显示「未安装」并提供安装入口。
  installed: boolean
  version: string
  latest: string
  updatable: boolean
  reason: string
  error?: string
}

// --- dsh 服务多版本（见后端 server.go） ---

// 版本列表里的一行：镜像源上的一个版本（也可能是本地已装、镜像上已下架的那份）。
export interface DshVersionEntry {
  version: string
  // 命中的 npm dist-tag（latest / alpha / next …）
  tags?: string[]
  installed?: boolean
  active?: boolean
  // 低于控制台锚定最低版本的已装旧版（停止维护）：列表里排在最后，只给
  // 「删除」与「切到更新版本」，不允许切回这一版。
  deprecated?: boolean
}

// 一次 dsh 版本下载/安装的进行中状态（同一时刻只有一个）。
export interface DshInstallState {
  version: string
  // 当前镜像源的 **slug**（aliyun / tencent / huawei / npmjs）：界面文案由 tr() 按语言翻译。
  mirror?: string
  // ''(空闲) / downloading(下载中) / installing(处理依赖包) / verifying(校验) / done / error
  phase?: string
  // 已完成的包获取次数（依赖总量 npm 不预先给出，因此不显示百分比）
  fetched?: number
  message?: string
  error?: string
  cancelled?: boolean
  // 第几次安装（后端每次 Install 自增）：前端「结果只提示一次」的去重键，
  // 只按 version+phase 去重会把「同一版本装成功两次」的第二次吞掉。
  seq?: number
  // error/message 的界面文案引用（code + 参数），见 uiText()。
  errorRef?: UIRef
  messageRef?: UIRef
}

// dsh 版本快照（列表 + 选中 + 安装进度）
export interface ServerVersions {
  // 空串 = 未安装（控制台版本行显示「未安装」）
  selected: string
  installed: string[]
  versions: DshVersionEntry[]
  latest?: string
  tags?: Record<string, string>
  checkedAt: string
  error?: string
  install?: DshInstallState
}

// 某个版本的更新日志（dsh 服务 → 上游 GitHub Release；插件市场 → 自己的 GitHub Release）。
// 纯文本（后端已把 release 正文里的 HTML 压平），前端按纯文本展示，不解析 HTML。
export interface ReleaseNotesPayload {
  ok: boolean
  version: string
  // false 表示**这次没取到**（断网 / 限流），此时 note / noteEn 必为空 —— 界面说
  // 「暂时取不到，可重试」，而不是「该版本没有更新日志」（那是 available=true + 空正文）。
  available: boolean
  // note 是中文正文；noteEn 是英文正文。取不到英文段落时 noteEn 为空，界面回退到 note
  // （不在这里复制一份，避免同一份文本在两个字段里各存一遍）。
  note: string
  noteEn: string
}

// 更新检测 SSE 推送与 REST 接口的载荷（server 是 dsh 版本快照，见 server.go）
export interface UpdatePayload {
  dsh: UpdateStatus
  market: UpdateStatus
  advanced: UpdateStatus
  server?: ServerVersions
}

// /api/update/status 与 /api/update/check 的响应：多个 ok 字段 + 三份状态。
export interface UpdateStatusPayload {
  ok: boolean
  dsh: UpdateStatus
  market: UpdateStatus
  advanced: UpdateStatus
  server: ServerVersions
}

// dsh 数据备份条目（~/.dsh 备份）
export interface DshDataBackup {
  name: string
  size: number
  modified: string
  path: string
}

// dsh 数据恢复状态
export interface DshRestoreStatus {
  running: boolean
  done: boolean
  ok: boolean
  error?: string
  // error 的界面文案引用（code + 参数），见 uiText()。
  errorRef?: UIRef
}

// dsh 数据备份状态（后端异步打包，弹窗只是观察者）。
// 进度按**原始字节**统计：bytes/totalBytes 是待打包的 .dsh 原始大小，
// totalBytes=0 表示总量未知（此时不显示百分比，用不确定进度条）。
// size 只在结束时有效（压缩后的包大小）；seq 是本次备份的序号，用于对同一份终态快照去重。
export interface DshBackupStatus {
  seq: number
  running: boolean
  cancelling: boolean
  done: boolean
  ok: boolean
  cancelled: boolean
  error?: string
  name?: string
  path?: string
  size: number
  bytes: number
  totalBytes: number
  files: number
  totalFiles: number
  // error 的界面文案引用（code + 参数），见 uiText()。
  errorRef?: UIRef
}

// 新增一个带自定义 headers 的 request 函数
// UIRef 是后端返回的「界面文案引用」（code + 参数，见 backend/uimsg.go）：
// 前端按 code 查 i18n，取不到才回退到后端给的中文原文。
export interface UIRef {
  code?: string
  params?: Record<string, string>
}

// ApiError 是后端返回的错误，带上它的 code/params，供 uiErrText(e) 走 i18n。
export class ApiError extends Error {
  code?: string
  params?: Record<string, string>
  constructor(message: string, code?: string, params?: Record<string, string>) {
    super(message)
    this.name = 'ApiError'
    this.code = code
    this.params = params
  }
}

// apiErrorFrom 把响应体转成 ApiError（body 可能是 null / 非 JSON）。
function apiErrorFrom(data: unknown, status: number): ApiError {
  const b = (data ?? {}) as { error?: string; msg?: string; code?: string; params?: Record<string, string> }
  const msg = b.error || b.msg || `HTTP ${status}`
  return new ApiError(msg, b.code, b.params)
}

async function requestWithHeaders<T>(path: string, init?: RequestInit, headers?: Record<string, string>): Promise<T> {
  const merged = new Headers({ 'Content-Type': 'application/json' })
  if (headers) for (const [k, v] of Object.entries(headers)) merged.set(k, v)
  if (init?.headers) new Headers(init.headers).forEach((v, k) => merged.set(k, v))
  const res = await fetch(runtimeBase() + path, { ...init, headers: merged })
  const data = await res.json().catch(() => null)
  if (!res.ok) {
    throw apiErrorFrom(data, res.status)
  }
  return data as T
}

// --- DeepSeek 官方账号（控制台侧完成授权，见 backend/account.go） ---

export interface AccountWallet {
  currency: string
  balance: string
}

// 账号库里的一个账号（多账号：切换 = 把它那份 token 重新写进 dsh 的凭据记录）
export interface AccountEntryView {
  id: string
  contact?: string
  name?: string
  avatarUrl?: string
  active: boolean
  lastUsedAt?: string
}

export interface AccountStatusPayload {
  // available=false 表示问不到 dsh（未就绪/已停止），与「未登录」不是一回事
  available: boolean
  signedIn: boolean
  dshStatus?: string
  contact?: string
  name?: string
  avatarUrl?: string
  balance?: AccountWallet[]
  bonus?: AccountWallet[]
  accounts?: AccountEntryView[]
  message?: string
  messageRef?: UIRef
}

// 登录过程：waiting 时 authorizeUrl 有值（前端用它开标签页），其余阶段看 message/messageRef
export type AccountLoginPhase = 'idle' | 'waiting' | 'succeeded' | 'failed' | 'cancelled' | 'expired'

export interface AccountLoginState {
  phase: AccountLoginPhase
  authorizeUrl?: string
  redirectUri?: string
  expiresAt?: number
  contact?: string
  message?: string
  messageRef?: UIRef
}

export interface AccountClientMeta {
  version: string
  locale: string
  timezoneOffsetSeconds: number
}

// serverapi/index.ts
export const api = {
  settings: () => request<SettingsPayload>('/api/settings'),
  // clearPassword=true 是「显式清除口令」的唯一途径；password 留空按「未修改」处理
  // （后端 handleSaveSettings 的口径，避免一次无关保存把鉴权抹成空密码）。
  saveSettings: (config: AppConfig, clearPassword = false) =>
    request<{ ok: boolean; locked: boolean; config: AppConfig; hasPassword?: boolean }>('/api/settings', {
      method: 'POST',
      body: JSON.stringify({ config, clearPassword })
    }),
  // 设置页 → 运行环境 → 自定义环境变量：列表（明文，仅管理界面可见）与整表保存
  dshEnv: () => request<DshEnvPayload>('/api/dsh-env'),
  // 运行时页：托管 Node.js 状态 / 检查更新 / 安装 / 更新 / 取消 / 删除版本
  nodeRuntime: () => request<{ ok: boolean; node: NodeRuntimeStatus }>('/api/runtime/node'),
  checkNodeRuntime: () =>
    request<{ ok: boolean; node: NodeRuntimeStatus }>('/api/runtime/node/check', { method: 'POST' }),
  installNodeRuntime: () =>
    request<{ ok: boolean; started: boolean; node: NodeRuntimeStatus }>('/api/runtime/node/install', {
      method: 'POST'
    }),
  updateNodeRuntime: () =>
    request<{ ok: boolean; started: boolean; node: NodeRuntimeStatus }>('/api/runtime/node/update', {
      method: 'POST'
    }),
  cancelNodeRuntime: () =>
    request<{ ok: boolean; cancelled: boolean; node: NodeRuntimeStatus }>('/api/runtime/node/cancel', {
      method: 'POST'
    }),
  deleteNodeVersion: (version: string) =>
    request<{ ok: boolean; deleted: string; node: NodeRuntimeStatus }>('/api/runtime/node/delete', {
      method: 'POST',
      body: JSON.stringify({ version })
    }),
  // 可选托管运行时（gh / glab / python）：状态 / 检查更新 / 安装 / 更新 / 取消 / 卸载
  runtimeTools: () => request<{ ok: boolean; tools: OptionalToolStatus[] }>('/api/runtime/tools'),
  runtimeToolsAuth: () =>
    request<{ ok: boolean; auth: ToolAuthStatus[] }>('/api/runtime/tools/auth'),
  loginRuntimeTool: (tool: string, token: string, hostname?: string) =>
    request<{ ok: boolean; auth: ToolAuthStatus }>(
      `/api/runtime/tools/${encodeURIComponent(tool)}/login`,
      { method: 'POST', body: JSON.stringify({ token, hostname: hostname || '' }) }
    ),
  logoutRuntimeTool: (tool: string, hostname?: string) =>
    request<{ ok: boolean; auth: ToolAuthStatus }>(
      `/api/runtime/tools/${encodeURIComponent(tool)}/logout`,
      { method: 'POST', body: JSON.stringify({ hostname: hostname || '' }) }
    ),
  checkRuntimeTools: () =>
    request<{ ok: boolean; tools: OptionalToolStatus[] }>('/api/runtime/tools/check', { method: 'POST' }),
  installRuntimeTool: (tool: string) =>
    request<{ ok: boolean; started: boolean; tool: OptionalToolStatus }>(
      `/api/runtime/tools/${encodeURIComponent(tool)}/install`,
      { method: 'POST' }
    ),
  updateRuntimeTool: (tool: string) =>
    request<{ ok: boolean; started: boolean; tool: OptionalToolStatus }>(
      `/api/runtime/tools/${encodeURIComponent(tool)}/update`,
      { method: 'POST' }
    ),
  cancelRuntimeTool: (tool: string) =>
    request<{ ok: boolean; cancelled: boolean; tool: OptionalToolStatus }>(
      `/api/runtime/tools/${encodeURIComponent(tool)}/cancel`,
      { method: 'POST' }
    ),
  deleteRuntimeTool: (tool: string) =>
    request<{ ok: boolean; deleted: string; tool: OptionalToolStatus }>(
      `/api/runtime/tools/${encodeURIComponent(tool)}/delete`,
      { method: 'POST' }
    ),
  // MCP 服务器管理（新增 / 编辑 / 启停 / 删除）
  mcpList: () => request<McpListResponse>('/api/mcp'),
  mcpSave: (payload: McpSavePayload) =>
    request<McpListResponse>('/api/mcp/save', { method: 'POST', body: JSON.stringify(payload) }),
  mcpToggle: (id: string, enabled: boolean, revision: string) =>
    request<McpListResponse>('/api/mcp/toggle', {
      method: 'POST',
      body: JSON.stringify({ id, enabled, revision })
    }),
  mcpDelete: (id: string, revision: string) =>
    request<McpListResponse>('/api/mcp/delete', {
      method: 'POST',
      body: JSON.stringify({ id, revision })
    }),
  browserRuntime: () => request<{ ok: boolean; browser: BrowserRuntimeStatus }>('/api/runtime/browser'),
  checkBrowserRuntime: () =>
    request<{ ok: boolean; browser: BrowserRuntimeStatus }>('/api/runtime/browser/check', {
      method: 'POST'
    }),
  installBrowserRuntime: () =>
    request<{ ok: boolean; started: boolean; browser: BrowserRuntimeStatus }>('/api/runtime/browser/install', {
      method: 'POST'
    }),
  updateBrowserRuntime: () =>
    request<{ ok: boolean; started: boolean; browser: BrowserRuntimeStatus }>('/api/runtime/browser/update', {
      method: 'POST'
    }),
  cancelBrowserRuntime: () =>
    request<{ ok: boolean; cancelled: boolean; browser: BrowserRuntimeStatus }>('/api/runtime/browser/cancel', {
      method: 'POST'
    }),
  deleteBrowserRuntime: () =>
    request<{ ok: boolean; deleted: boolean; browser: BrowserRuntimeStatus }>('/api/runtime/browser/delete', {
      method: 'POST'
    }),
  customRuntimes: () =>
    request<{ ok: boolean; custom: CustomRuntimeView[]; binDir?: string }>('/api/runtime/custom'),
  deleteCustomRuntime: (name: string) =>
    request<{ ok: boolean; custom: CustomRuntimeView[] }>('/api/runtime/custom/delete', {
      method: 'POST',
      body: JSON.stringify({ name })
    }),
  saveDshEnv: (variables: DshEnvVar[]) =>
    request<{ ok: boolean; path: string; variables: DshEnvVar[] }>('/api/dsh-env', {
      method: 'POST',
      body: JSON.stringify({ variables })
    }),
  dshStart: () => request<DshStatus>('/api/dsh/start', { method: 'POST' }),
  dshStop: () => request<DshStatus>('/api/dsh/stop', { method: 'POST' }),
  dshRestart: () => request<DshStatus>('/api/dsh/restart', { method: 'POST' }),
  // 目录页：备份当前 HOME 的 ~/.dsh 到统一备份目录 dsh-data-<版本>-<时间戳>.tar.gz。
  // 后端异步执行（立刻返回 started），进度轮询 dshBackupStatus、取消走 dshBackupCancel；
  // 弹窗关闭/页面刷新都不会终止这次备份。
  dshBackup: () =>
    request<{ ok: boolean; started?: boolean; status?: DshBackupStatus; error?: string }>(
      '/api/dsh/backup',
      { method: 'POST' }
    ),
  // dsh 数据备份进度快照（弹窗渲染进度条、重新打开弹窗时追平进度都用它）
  dshBackupStatus: () => request<{ ok: boolean; status: DshBackupStatus }>('/api/dsh/backup/status'),
  // 取消 dsh 数据备份（不完整的备份文件会被删除）；没有备份在跑时是空操作
  dshBackupCancel: () =>
    request<{ ok: boolean; status: DshBackupStatus }>('/api/dsh/backup/cancel', { method: 'POST' }),
  // dsh 数据备份：列表 / 删除 / 恢复 / 恢复状态（对应目录页“恢复备份”）
  listDshDataBackups: () =>
    request<{ ok: boolean; backups: DshDataBackup[] }>('/api/dsh/data-backups'),
  deleteDshDataBackup: (name: string) =>
    request<{ ok: boolean; deleted: string }>('/api/dsh/data-backups', {
      method: 'DELETE',
      body: JSON.stringify({ name })
    }),
  dshDataRestore: (name: string) =>
    request<{ ok: boolean; started: boolean }>('/api/dsh/data-restore', {
      method: 'POST',
      body: JSON.stringify({ name })
    }),
  dshDataRestoreStatus: () =>
    request<{ ok: boolean; status: DshRestoreStatus }>('/api/dsh/data-restore/status'),
  // 统一备份目录实际路径（供转换语义路径）
  backupDir: () => request<{ ok: boolean; path: string }>('/api/dsh/backup-dir'),
  dshStatus: () => request<DshStatus>('/api/dsh/status'),
  // 是否有插件操作正在进行（市场面板的安装/更新 或 控制台的 dsh plugin 命令）。
  // 供「停止/重启 dsh」确认弹窗显示额外风险提示：这两个按钮刻意不硬挡，
  // 但停 dsh 会中断那次操作，并可能留下陈旧的 profile 写锁。
  dshBusy: () =>
    request<{ ok: boolean; busy: boolean; source?: 'market' | 'console'; detail?: string }>('/api/dsh/busy'),
  // 读取日志文件内容
  logs: () => request<{ ok: boolean; path: string; content: string; exists: boolean }>('/api/logs'),
  // 用户授权相关（已存在，确认导出）
  // 用户授权相关：通过请求头传递 uid
  fnosUserAccess: (uid: number) =>
    requestWithHeaders<{ ok: boolean; paths: string[]; msg: string; error?: string; code?: string; params?: Record<string, string> }>(
      '/api/fnos/user-access',
      undefined,
      { 'X-Trim-Userid': String(uid) }
    ),

  fnosDeleteUserAccess: (uid: number, path: string) =>
    requestWithHeaders<{ ok: boolean; msg: string }>(
      '/api/fnos/user-access',
      {
        method: 'DELETE',
        body: JSON.stringify({ path })
      },
      { 'X-Trim-Userid': String(uid) }
    ),
  // 路径转换：通过后端代理调用 fnOS 的 trim.file.convertPath
  convertPath: (paths: string[], language?: string) =>
    request<{ ok: boolean; result: Array<{ path: string; semanticPath: string }> }>(
      '/api/fnos/convert-path',
      {
        method: 'POST',
        body: JSON.stringify({ paths, language: language || navigator.language || 'zh-CN' })
      }
    ),
  fnosPlatformConfig: () =>
    request<{ ok: boolean; data: Record<string, unknown> }>('/api/fnos/platform-config'),
  // 概览页：访客列表
  visitors: () => request<{ ok: boolean; visitors: Visitor[] }>('/api/visitors'),
  // 概览页：注销访客（该访客需重新登录）
  deleteVisitor: (id: string) =>
    request<{ ok: boolean; deleted: boolean; msg: string; msgCode?: string }>('/api/visitors', {
      method: 'DELETE',
      body: JSON.stringify({ id })
    }),
  // 插件管理：列表 / 卸载 / 重置（dsh plugin --profile web）
  listPlugins: () => request<{ ok: boolean; plugins: PluginInfo[]; raw?: string }>('/api/plugins'),
  // 安装插件：spec 支持包名 / 包名@版本 / 仓库地址 / 本地绝对路径 / 完整的
  // `dsh plugin add …` 命令（解析与校验在后端）。只入队，结果经 pluginInstallStatus 轮询。
  installPlugin: (spec: string) =>
    request<{ ok: boolean; started?: boolean; spec?: string; name?: string }>('/api/plugins/install', {
      method: 'POST',
      body: JSON.stringify({ spec })
    }),
  pluginInstallStatus: () => request<{ ok: boolean } & PluginInstallStatus>('/api/plugins/install/status'),
  // 插件详情：按官方顺序读（locale 的 meta.detail 优先，README 兜底）；status=none 表示无内容。
  pluginDetail: (name: string, lang: string) =>
    request<PluginDetailPayload>(`/api/plugins/detail?name=${encodeURIComponent(name)}&lang=${encodeURIComponent(lang)}`),
  // 检查某个插件在所选镜像源上有没有更新（官方语义：非预发布、未废弃、与当前 dsh 兼容）
  pluginUpdateCheck: (name: string) =>
    request<PluginUpdateCheck>(`/api/plugins/update-check?name=${encodeURIComponent(name)}`),
  // 后台定时检测出的「插件页其它插件」更新（内存缓存，只读、不联网）
  pluginUpdates: () => request<{ ok: boolean; updates: Record<string, PluginUpdateEntry> }>('/api/plugins/updates'),
  removePlugin: (name: string) =>
    request<{ ok: boolean; removed: string; msg: string }>('/api/plugins/remove', {
      method: 'POST',
      body: JSON.stringify({ name })
    }),
  // 按官方 dsh 的包级开关启停：增删 dsh.profile.bundles（依赖保留）
  togglePlugin: (name: string, enabled: boolean) =>
    request<{ ok: boolean; name: string; enabled: boolean; changed?: boolean; restart?: boolean; refresh?: boolean; error?: string }>('/api/plugins/toggle', {
      method: 'POST',
      body: JSON.stringify({ name, enabled })
    }),
  resetPlugins: () =>
    request<{
      ok: boolean
      started?: boolean
      error?: string
      // 失败时的界面文案引用（code + 参数），见 backend/uimsg.go
      code?: string
      params?: Record<string, string>
      profileDeleted?: boolean
      profilesDir?: string
    }>('/api/plugins/reset', {
      method: 'POST'
    }),
  // 更新检测状态 / 手动检查 / SSE 推送（dsh 服务、插件市场、增强插件）
  updateStatus: () =>
    request<UpdateStatusPayload>('/api/update/status'),
  updateCheck: () =>
    request<UpdateStatusPayload>('/api/update/check', {
      method: 'POST'
    }),
  // 市场诊断：当前生效的那份 dshmarket 在哪、由谁提供、能否由控制台更新
  marketInfo: () => request<MarketInfo>('/api/market/info'),
  // dsh 服务多版本：列表（refresh=1 强制联网刷新） / 下载安装 / 取消 / 删除 / 切换
  dshVersions: (refresh = false) =>
    request<{ ok: boolean; server: ServerVersions; refreshed: boolean }>(
      '/api/dsh/versions' + (refresh ? '?refresh=1' : '')
    ),
  dshVersionInstall: (version: string) =>
    request<{ ok: boolean; started: boolean; version: string }>('/api/dsh/versions/install', {
      method: 'POST',
      body: JSON.stringify({ version })
    }),
  dshVersionCancel: () =>
    request<{ ok: boolean; cancelled: boolean }>('/api/dsh/versions/cancel', { method: 'POST' }),
  // 收起上一次安装的结果（成功提示已 toast / 弹窗已关闭）：避免切回概览页时重复提示。
  dshVersionAck: () => request<{ ok: boolean }>('/api/dsh/versions/ack', { method: 'POST' }),
  dshVersionDelete: (version: string) =>
    request<{ ok: boolean; deleted: string }>('/api/dsh/versions/delete', {
      method: 'POST',
      body: JSON.stringify({ version })
    }),
  dshVersionSwitch: (version: string) =>
    request<{ ok: boolean; switched: string }>('/api/dsh/versions/switch', {
      method: 'POST',
      body: JSON.stringify({ version })
    }),
  // 某个 dsh 版本的更新日志（上游 GitHub Release 正文，中英双语）。点开才查，
  // 后端按版本缓存整仓 release（见 backend/update.go 的 notesIndex）。
  // available=false 表示**这次没取到**（断网 / 限流），与「取到了但该版本没有日志」
  // （available=true + 两个正文都是空串）是两回事，界面要说不同的话。
  dshVersionNotes: (version: string) =>
    request<ReleaseNotesPayload>(`/api/dsh/versions/notes?version=${encodeURIComponent(version)}`),
  // 受管插件（插件市场 dshmarket / 增强插件 dsh-fnos-advanced）：
  // 安装 / 更新 / 卸载 / 收起结果提示。两个插件的后端动作完全同构。
  pluginInstall: (kind: ManagedPluginKind) =>
    request<{ ok: boolean; started: boolean; action: string }>(`/api/${kind}/install`, { method: 'POST' }),
  pluginUpdate: (kind: ManagedPluginKind) =>
    request<{ ok: boolean; started: boolean; action: string }>(`/api/${kind}/update`, { method: 'POST' }),
  pluginRemove: (kind: ManagedPluginKind) =>
    request<{ ok: boolean; started: boolean; action: string }>(`/api/${kind}/remove`, { method: 'POST' }),
  pluginDone: (kind: ManagedPluginKind) =>
    request<{ ok: boolean }>(`/api/${kind}/done`, { method: 'POST' }),
  // 终端页：快捷指令列表 / 整体保存
  listQuickCmds: () => request<{ ok: boolean; path: string; commands: QuickCmd[] }>('/api/quickcmds'),
  saveQuickCmds: (commands: QuickCmd[]) =>
    request<{ ok: boolean; path: string; commands: QuickCmd[] }>('/api/quickcmds', {
      method: 'POST',
      body: JSON.stringify({ commands })
    }),
  // 终端会话：列表 / 历史 / 关闭 / 清屏（临时镜像保存与恢复）
  sessions: () => request<{ ok: boolean; sessions: SessionInfo[] }>('/api/sessions'),
  sessionHistory: (id: string) =>
    request<{ ok: boolean; id: string; size: number; content: string }>(
      '/api/session/history?id=' + encodeURIComponent(id)
    ),
  closeSession: (id: string) =>
    request<{ ok: boolean; id: string }>('/api/session?id=' + encodeURIComponent(id), { method: 'DELETE' }),
  clearSessionHistory: (id: string) =>
    request<{ ok: boolean; id: string }>('/api/session/clear?id=' + encodeURIComponent(id), { method: 'POST' }),
  // DeepSeek 官方账号：状态 / 发起登录 / 轮询 / 用回调地址完成 / 取消 / 退出登录
  account: () => request<AccountStatusPayload>('/api/account'),
  accountLoginStart: (payload: { callbackOrigin: string } & AccountClientMeta) =>
    request<AccountLoginState>('/api/account/login/start', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  accountLoginStatus: () => request<AccountLoginState>('/api/account/login/status'),
  accountLoginComplete: (payload: { url?: string } & AccountClientMeta) =>
    request<AccountLoginState>('/api/account/login/complete', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  accountLoginCancel: () => request<AccountLoginState>('/api/account/login/cancel', { method: 'POST' }),
  // 退出登录 / 切换 / 移除都直接回**最新的状态快照**（列表、当前账号、余额一次到位），
  // 后端内部已等到 dsh 认账再返回（见 backend/account.go）。
  accountLogout: () => request<AccountStatusPayload>('/api/account/logout', { method: 'POST' }),
  accountSwitch: (id: string) =>
    request<AccountStatusPayload>('/api/account/switch', {
      method: 'POST',
      body: JSON.stringify({ id })
    }),
  accountRemove: (id: string) =>
    request<AccountStatusPayload>('/api/account/remove', {
      method: 'POST',
      body: JSON.stringify({ id })
    })
}
