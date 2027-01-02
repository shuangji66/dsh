# AGENTS.md — 给 AI 代理与开发者的协作指引

本文档面向在本仓库内修改代码的开发者与 AI 代理（agent），记录**关键约定、易踩的坑
与必须遵守的规则**，以降低误改风险、保持一致风格。

---

## 1. 项目本质

- 本仓库是 **DeepSeek Harness 控制台**：Go 后端 + Vue 3 前端。
- 它**守护并管理** `dsh web` 进程，不是 dsh 本体。
- 部署目标为 **fnOS / TRIM 平台**（路径习惯如 `/var/apps/Harness`、`/vol1/@appshare/Harness`）。
- 最终产物是**单个自包含 Go 二进制**：前端 `dist` 经 `//go:embed` 打入 `backend/embed`。

---

## 2. 构建约定（重要）

- 前端用 **相对 base**（`base: './'`）构建，**禁止**把 baseurl 硬编码进产物。
  真实 baseurl 由后端在运行时注入 `<base href>`（见 `admin.go` 的 `rewriteIndexBase`）
  并改写 `./assets/...` 前缀。
- 前端资源路径应基于 `document.baseURI` 解析（见 `frontend/src/serverapi/index.ts`
  的 `runtimeBase()`），不要依赖构建时的相对 `BASE_URL`。
- `Makefile` 与 `build.sh` 走同一条构建流水线（前端 `dist` → `backend/embed` →
  `go clean -cache` → 构建 Go 二进制）；注意 `build.sh` 的 dev 构建也带 `-s -w`，
  与 `make` 的非 stripped 默认不同。**Go 缓存默认放项目本地**（`.gocache` / `.gopath`，
  可用环境变量覆盖）。
- **构建恒含终端功能**：不再有无终端构建变体（`TERMINAL=0` / `-tags noterminal` /
  `VITE_TERMINAL=0` / `build-noterminal.sh` 均已移除）。**新增终端相关接口请加在
  `terminal_routes.go` 的 `terminalRoute` 里**（不要塞回 `admin.go` 的主 switch）。
- 每次前端改动后若需生效，必须**重新构建**（`make` / `./build.sh`）并验证实际 URL，
  仅改源码不重新构建不会让已嵌入的二进制更新。
- `build.sh` 里的 `ROOT/.../dsh/backend` 是**平台部署脚本的遗留路径习惯**，开发时
  本仓库结构是顶层 `backend/` 与 `frontend/`；保持二者行为一致即可，不要被前者误导。

---

## 3. 架构要点与模块职责

**后端（Go，`backend/`）**

- `main.go` — 入口。顺序：解析环境 → 建日志 → 写 PID → 查 socket 占用 → 读配置 →
  校验密码 → 起 Admin socket → **起反代**（早于 dsh：先监听、先鉴权，未就绪给等待页）
  → 起 dsh（非 `HARNESS_AUTOSTART=0`；**先查有没有选中的 dsh 版本**，没有就进
  `not-installed` 而不是报「启动失败」）→ 换 Cookie → 校正 node-pty → 标记就绪 → 等信号退出。
- `logging.go` — **唯一的日志出口**：`logInfo` / `logWarn` / `logError` 三个等级
  （`[INFO]` 白 / `[WARN]` 黄 / `[ERROR]` 红），行格式
  `[Harness] <时间> [LEVEL] message`；终端（stdout 是 TTY）额外用 ANSI 着色，日志文件
  保持纯文本，由控制台日志页按 `[LEVEL]` 着色。连续重复的同一行只记一次、序列结束时补
  汇总行（`flushLog` 在退出前补出）。dsh 子进程的 stdout/stderr 经 `dshLogWriter`
  **原样透传**（不加前缀、不做抑制），终端固定黄色。更新类日志按**目标分开打标签**：
  `[dsh]`（dsh 服务）/ `[market]`（插件市场）/ `[advanced]`（增强插件
  dsh-fnos-advanced），见 `updateLogTag` —— 新增加更新步骤时不要再用通用的
  `[update]`，否则升级日志又会混在一起。
- `boot.go` — 启动阶段状态机
  （`starting/auth/deps/ready/failed/disabled/not-installed/stopped/auth-failed`）
  + `proxyState`。反代据此决定等待页显示什么、能否放行；阶段由 `main.go` 推进。
  `not-installed` 表示「本机没有选中的 dsh 版本」，等待页据此提示去概览页下载 + 切换
  （`userActionPhase` 是「需要用户动手」的唯一判定入口，新增阶段时一起改）。
  **这个阶段会在「已选中且装着版本」时自动作废**（`proxy.go` 的 `state()`）：启动阶段只有
  `main.go` 能写，而控制台起来之后用户在概览页装好版本并点了「切换」是常态 —— 不作废的话
  等待页会一直说「尚未安装 dsh 服务，请先下载一个版本」，与事实相反（切换后启动失败时更糟：
  真正的原因只在日志里）。
- `config.go` — `AppConfig`（前端可改，含反代端口 `ProxyPort`）与 `RuntimeEnv`（环境变量）。
  `AppConfig.DshVersion` 是**当前选中的 dsh 版本**（`${TRIM_PKGVAR}/server/` 下的目录名，
  空 = 未安装）：由概览页的版本列表写入，设置页不暴露；这是全应用唯一的 dsh 版本来源。
  **反代端口是持久化配置项**（`proxyPort`，默认 `3079`），不再读 `PROXY_PORT`；
  **「端口访问」开关 `proxyPortEnabled` 默认关闭**（`proxyPortEnabled: false`）：关闭时
  不监听任何 TCP 端口，只经控制台入口下的 `/dsh` 子路径挂载提供 dsh 界面；打开时
  `startProxy` 只绑定 IPv4 通配 `0.0.0.0`（`net.Listen("tcp4", …)`，绝不用 `"tcp"` +
  `":port"` —— 那会得到 `[::]` 双栈并把入口暴露到公网 IPv6，平台审核会拒）。保存时由
  `applyProxyListen` 即时同步监听（旧前端未提交该字段按「未修改」沿用旧值）。
  **手动设置的 node 堆内存上限**（`dshMemLimit`，`dshMemAuto` 关闭时）低于
  `minDshMemLimitMB`（500）会让整次保存被拒（`handleSaveSettings`）；前端同阈值
  （`stores/settings.ts` 的 `MEM_LIMIT_MIN_MB`）红字提示并在 `save()` 里拦截，
  <800 只黄字提醒、不拦。自动设置不受该限制。
- `dsh_env.go` — 设置页「运行环境 → 自定义环境变量」：数据目录下的 `dsh-env.json`
  **变量名明文、变量值逐条 AES-256-GCM 密文**（与 quickcmds / 账号库同一把主密钥），
  接口收发明文、只在落盘这一层加密（变量名不加密：它是给人排查的标签）。
  保存接口校验变量名（POSIX 标识符）并拒绝保留名单/前缀（`PATH`/`HOME`/`SHELL`/`DSH_HOME`/
  `NODE_OPTIONS`/代理名/`TRIM_APPNAME`/`TRIM_PKGVAR`/`TRIM_APPDEST`/`HARNESS_DATA_DIR`/
  `HARNESS_MASTER_KEY`/`DSH_SUBPROCESS_*` 等；前缀表在 `dshEnvReservedPrefixes`）；
  `DshManager.buildEnv` 只在
  `AppConfig.DshEnvEnabled` 打开时解密注入，且托管变量在其后用 `set()` 覆盖。开关由设置页
  的「保存配置」落盘，变量表由弹窗自己的接口落盘；两者都要**重启 dsh** 才生效。
  **保存接口把「没带 `variables` 字段」与「传空数组」分开**：前者 400、后者才是清空整表
  （`saveDshEnv` 对空表直接删文件，不能给一个 `{}` 就删掉用户的变量）。写盘用唯一临时文件
  + rename，崩溃残留的 `dsh-env.json.*.tmp` 由启动时的 `sweepDshEnvTemps` 清掉（运行期不清：
  会误删另一个并发保存正在写的那个）。
- `admin.go` — Admin mux（Unix socket）：`buildHandler()` 里一个大的 `switch` 分发
  所有 `/api/*` 路由；`spaHandler` 提供内嵌前端。
- `dsh.go` — `DshManager`：进程生命周期；`effectivePID`/`findDshPid` 处理**装插件自重启**
  后 PID 变化（扫 `/proc/<pid>/cmdline` 匹配 `dsh web ... --port <port>`）；
  `tokenScanner` 从 dsh 日志捕获 `?token=`；`ExchangeToken` 换 `dsh-auth-*` Cookie；
  `SessionSettled`/`markSessionSettled` 记录「本代凭据是否已换取完成」（反代放行门禁）；
  `Status()` 里的 `ready` 就是「running 且 SessionSettled」——**与 running 不是一回事**
  （进程刚起来时控制台还没换到会话 cookie）。概览页的账号卡片据此把「读不到账号状态」
  显示成「正在启动」，并在 `ready` 由 false 变 true 时自动补拉快照
  （`stores/account.ts` 的 `recoverAfterDshReady`）—— 切换 dsh 版本 / 更新插件市场都会
  重启 dsh，别再让用户手动点「重试」。
- `proxy.go` — 反向代理，转发时**携带 dsh 会话 Cookie**；`ServeHTTP` 里顺序是
  「剥挂载前缀 → 鉴权路由 → WebSocket → 计算状态 → 登录鉴权 → 账号回调 →
  `/_ready` → 等待页/转发」，放行判定只在 `reverseProxy.state()` 一处；
  等待页（`waitingPageHTML`）轮询 `/_ready` 并自动跳转。
  反代有**两种挂载**：TCP `proxyPort`（配置项，默认 `3079`，仅在 `proxyPortEnabled`
  打开时监听，且仅 IPv4）是根挂载（历史行为）；
  控制台 admin socket 上的 `<AdminBaseURL>/dsh`（默认 `/app/Harness/dsh`）是子路径挂载
  （`AdminMux.dshUI`）——平台网关只看到控制台这一个入口前缀
  （`gatewayPrefix=/app/Harness`、socket `app.sock`），dsh 不再单独注册网关入口，
  从结构上消除了「跨入口第一请求 invalid token」。子路径这条线由反代**剥离前缀**后
  转发给 dsh（dsh 只认 `/`、`/api`、`/plugins`；其 0.1.7-alpha.1 起前端全走文档
  相对路径，靠 `<base href="./">` 自动拼出 `<prefix>/api`）。挂载换算集中在
  `proxyMount`（`strip`/`join`/`dir`/`joinURI`）。
  已知边界：若 `ui/config` 里保留第二个可见 entry（如 `Harness.dsh`），飞牛 App 会用
  独立原生 WebView 打开它（UA 与请求栈都和控制台入口不同），短 token 不会被 portal
  的 `/app/token` 续期；几小时后首次导航会在 `trim_http_cgi` 处得到
  `200 + 13 字节 "invalid token"` —— 请求到不了 `app.sock`，控制台无法拦截。飞牛 App 内
  不提供「标签页进入」入口；飞牛 Web 桌面端的「标签页进入」在新标签页打开控制台入口下的
  `/dsh/`，复用同一入口的 token。
- `terminal.go` — WebSocket + `creack/pty` 的交互式 bash。前端连 `/terminal`（`?id=` 为空
  则新建，非空则挂载既有会话：回放历史文件 + `\x1b]ready\x07` 后进入实时流），浏览器断开
  **只解挂载不杀会话**（会话继续运行并写历史临时文件）。**一个会话同时只有一个操作端
  （单挂载点）**：`Session.attach` 换主并返回被顶掉的旧连接，handler 用 `kickDetached`
  通知旧端（`\x1b]detached\x07` + close 4001）；被顶掉端的输入 / 尺寸请求在服务端丢弃
  （`writeInput` / `resize` 走 `isOwner`，非操作端返回 `errNotOwner`，上层静默忽略）。
  前端「清空」走 `POST /api/session/clear`，语义是**丢弃当前行之前的全部历史**，不是把
  文件清零：历史文件是重连时唯一的回放源，而 shell 正停在的那一行（提示符，可能还带着
  敲了一半的命令）在 PTY 侧并没有消失。整份清零会让「清空 → 重连」得到一个空白终端
  （bash 以为提示符还在屏幕上、不会重打，必须手动回车一次才「有消息」）。实现见
  `Session.truncateToCurrentLineLocked`：保留最后一个 `\n` 之后的内容（只认 `\n` ——
  `\r` 是回行首重画、不是换行），当前行为空或长过 `clearKeepLineBytes`（8 KiB，进度条 /
  全屏 TUI）时整份清空。回归测试见 `backend/terminal_history_test.go`。
- `update.go` — **版本检测（dsh 服务 / 插件市场 / 增强插件）+ dsh 数据备份/恢复**。
  **控制台自身没有自我更新**（见规则 14）：没有 GitHub tag 探测、没有发布资产下载、
  没有 `.sha256` 校验、没有「下载 → 替换二进制 → exec」链路，也没有
  `AppConfig.ProxyUpdate`（设置页「代理harness更新」）—— 相关 API
  （`/api/update/download|install|discard|cancel|pause`）与前端更新弹窗已整体移除。
  `harnessVersion` 仍由 `-ldflags -X` 注入，只用于官方账号登录的客户端元数据上报。
  三条检测链路的版本号都来自 npm 镜像源（`server.go` / `market.go`），`UpdateStatus`
  里只有 `hasUpdate`（没有 storeUpdate / 下载进度字段）；`updateLogTag` 仍有
  `[dsh]` / `[market]` / `[advanced]` 三个标签。
  **dsh 数据备份是异步的**（`BackupDshData` + `dshBackup` 跟踪器）：接口只做校验后立刻
  返回，打包在 goroutine 里跑，进度走 `GET /api/dsh/backup/status`、取消走
  `POST /api/dsh/backup/cancel`（取消删除不完整的备份文件）—— **别把 handler 改回同步**，
  前端「关掉弹窗不终止备份、重开弹窗同步进度」全靠这条边界。打包只有一份实现
  `tgzDirAsProgress`（`tgzDirAs` 是它的 `prog=nil` 包装），与「更新/恢复/重置插件」用
  同一把 `applying` 双向互斥（`beginExclusiveDshDataOp` 是短操作的取用入口）。
  三条配套约束：
  1. **产物分两步落盘**：先写 `<名称>.part`、成功后 `os.Rename` 成 `<名称>`（见
     `backupPartSuffix`）。恢复是「先删 `~/.dsh` 再解压」，半成品若与完成包同名，一次
     进程被杀就能让用户用半个包恢复、把数据删了却解不出内容。`.part` 不会被备份列表
     列出（`isBackupFile` 只认 `-<14位时间戳>.tar.gz`），启动时与每次开始备份前由
     `sweepPartialBackups` 清掉。**别再改回直写最终文件名。**
  2. **预扫描（`scanDirSize`）在 goroutine 里做**，接口返回前只跑存在性与互斥检查；
    总量先为 0（前端按「总量未知」渲染），扫完由 `dshBackup.setTotals` 补上。
  3. `DeleteDshDataBackup` 拒绝删除**正在写的那一份**（否则备份仍报成功、盘上却查无此包）。
  **dsh 服务更新与插件市场更新都不再走这里**（没有可下载的压缩包）。
- `server.go` — **dsh 服务的多版本管理**：`${TRIM_PKGVAR}/server/<版本>/` 下的
  `npm install --prefix` 安装产物；镜像源取自设置页选中的 `npmRegistry`（默认阿里云，
  可选腾讯云 / 华为云 / 官方源；取用入口 `selectedNpmMirror()`，**只用所选源、不自动换源**），
  版本列表按 `dshMinVersion`（**0.3.0-rc.1**）过滤，下载/删除/切换与
  「未安装」状态都在这里。**版本号会变成目录名与 npm 参数**，一律先过
  `validVersionArg`（与市场版本共用；`newestVersion` 取「版本号最高的一版」，见 market.go）。
  **「有更新」的红点只看版本号大小**（列表里最高的一版比选中的高就亮），不区分 `dist-tags`
  —— 基准是列表最高版本（`newestOf`），标签只作为列表里的标注展示，见 `refreshDshStatus`。
  启动与 CLI 用选中版本的**绝对路径**（`DshManager.dshBinPath`）。
  **终端的 `dsh` 走稳定入口** `${数据目录}/server/.bin/dsh`（符号链接，`syncDshShim`
  在启动时对齐、`Switch` 时原子替换）：终端 PATH 只在会话创建时构造一次，不能依赖
  `<版本>/node_modules/.bin` 这种随版本变化、且旧版本删除后就不存在的路径。`.bin`
  以点开头，`validVersionArg` 会拒绝它，因此不会被 `installedVersions` 当成一个版本。
  **低于 `dshMinVersion` 的已装旧版**走一条窄路：`filterDshVersions` 照旧把它们滤掉、
  `Install` 照旧拒绝，但 `snapshot()` 会把本地装着的老版本以 `Deprecated` 补到列表**最底部**，
  `Switch` 一律拒绝切过去（含从新版切回，错误码 `err_version_deprecated`），前端在那一行只给
  「删除」和「切到已安装的最新版」。**别把这条拒绝或那段沉底排序去掉**：控制台不再维护 0.3.0
  之前的客户端，但也不该让用户面对一个看不见、又删不掉的目录。回归测试见 `server_test.go`
  的 `TestSnapshotPutsDeprecatedInstalledVersionsAtBottom` 与 `TestSwitchRejectsDeprecatedVersion`。
- `market.go` — **受管插件：插件市场（dshmarket）与增强插件（dsh-fnos-advanced）**：
  两者都是普通的 profile 插件（不是 dsh 包自带的 bundle），检测靠
  `dsh plugin --profile web list`，安装/更新/卸载靠
  `dsh plugin --profile web add|remove`，镜像源与 `server.go` 同一套（`selectedNpmMirror()`）；
  没有备份/回滚。
  实现用 `managedPlugin{kind,pkg,notesRepo,notesTag}` 参数化（`marketPlugin` /
  `advancedPlugin`），检测、安装、卸载、镜像源选择与状态写入**只有一份** —— 新增受管插件
  时补一个 `managedPlugin`、一个 `UpdateStatus` 槽位与初始化，别再复制一套 `dsh plugin …`
  执行逻辑。这里还放着所有「停 dsh 前」共用的忙守卫（`replaceBusyGuard` /
  `stopDshForReplacement`）。
  **「查不到」不等于「未安装」**：那条检测命令在 dsh 就绪前必然失败，失败时置
  `UpdateStatus.Unavailable`（前端版本行显示「—」、市场弹窗不给安装入口），**保留**上一次
  已知的版本号，并且只有命令成功退出才写 `LocalVersion`（空 = 真没装 →「未安装」）。
  本地检测结果**只能**经 `applyPluginLocalResult` 写进状态（别在各处再写一遍
  `st.LocalVersion = snap.Version`，那会把「查不了」写成「未安装」）；检测失败的结果
  不进缓存。既然「查不到」是常态，每个「dsh 就绪」的时刻都要经
  `RefreshMarketAfterDshStart()` 补查一次（启动流水线收尾 / 概览页启动·重启 dsh /
  切换 dsh 版本），否则「—」会挂到下一次小时级检测。回归测试见
  `backend/market_unavailable_test.go`。
- `profile.go` — **插件启停（官方 bundle 层）**：按
  `@deepseek-ai/dsh-plugin-manager` 的 `setBundleEnabled` 语义直接改 profile 清单的
  `dsh.profile.bundles`（停用=从列表移除、启用=追加到末尾，**依赖保留**；不写
  `cordis.patch.yml`，也不碰插件市场的 `.dsh-market/state.json`）。清单读-改-写保留键顺序、
  原子 rename、0600（与官方 `saveManifest` 一致）。
  **启用前过官方的兼容性栅栏**：`engines.dsh` / `@deepseek-ai/dsh*` peer 范围不满足当前
  选中版本时拒绝（`semver.go` 复刻 node-semver 的 `includePrerelease` 语义），
  profile 的 `compatibility.json`（官方 `dsh plugin allow-version` 写的放行记录）里的
  `name@version` + 当前版本可以放行；只停在 bundle 选择，**没有**官方的
  `management-required`（管理 bundle 保护 —— 插件页只列 profile 依赖，列不到管理 bundle）。
  **写清单前必须过忙守卫**（`AdminMux.pluginProfileWriteBusy`：控制台正在跑的
  `dsh plugin …` 或仍被活进程持有的 profile 写锁）：启停是整份 package.json 的
  read-modify-write，pnpm 安装/卸载也在写同一个文件，不挡就会静默丢掉一端的改动（409）。
  `PluginInfo.Bundle` 表示「声明了 dsh.bundle.patch、可启停」，普通依赖不给开关。
  回归测试见 `backend/profile_test.go` / `admin_plugin_name_test.go` / `semver_test.go`。
- `plugin_install.go` — **插件页的「安装插件」**（`POST /api/plugins/install` +
  `GET /api/plugins/install/status`）：把用户输入归一化成 pnpm 认得的安装规格 —— 包名 /
  包名@版本 / Git 仓库地址 / 本地绝对路径（目录或 .tgz）/ 完整的
  `dsh plugin [--profile web] add <规格>` 命令；随后仍走
  `dsh plugin --profile web add <规格> --registry=<所选源>`（必须经 `RunPluginCommand`）。
  **异步执行 + 轮询**：pnpm 安装可能跑几十秒到几分钟，同步请求会被平台网关掐断（与 dsh
  数据备份同一条边界，见 `update.go`）。安装结束后认出包名/版本：registry 规格直接用规格里
  的包名，Git 仓库 / 本地路径 / tarball 按 profile `dependencies` 的前后差异认（多于一个
  新增项时不猜）；bundle 或带客户端部分/原生依赖的包标 `restart`，前端复用「重启生效」提示条
  —— **不自动重启 dsh**（会掐掉用户正在跑的会话）。任务与市场/更新/备份共用
  `applying` 锁（`TryLock`，拿不到回 409），并先过 `pluginProfileWriteBusy`。
  镜像源只能用设置页选中的那一个：命令里的 `--registry` 等选项一律拒绝，不静默丢弃。
  回归测试见 `backend/plugin_install_test.go`。
- `plugin_detail.go` — 插件卡片的信息按钮（`GET /api/plugins/detail?name=&lang=`）：按官方
  `readBundleDetail` 的顺序读**已安装包**的详情文档 —— `locale/<语言>.json` 的 `meta.detail`
  优先（语言链 zh-CN → zh → en，locale 文件名同时认 zh-CN.json / zh-cn.json），包根 README
  兜底（README.md / readme.md / Readme.md / README.markdown / README，再按目录列举大小写
  不敏感匹配）。**声明了 meta.detail 却读不到是错误、不回落 README**；路径必须是包内相对
  路径（无 scheme/反斜杠/`..`，以 .md/.markdown 结尾），文档上限 1 MiB，正文去掉 BOM 与
  YAML front matter。前端 `usePluginDetail.ts` 只在打开弹窗时请求（列表不预取）+ 模块级
  临时缓存（key 含语言；失败不缓存），弹窗是只读的 `PluginDetailDialog.vue`（无内容时显示
  「无内容」；原始 HTML 用 `MarkdownText` 的 `drop-html` **整块隐藏**，不显示成标签源码）。
  回归测试见 `backend/plugin_detail_test.go`。
- `plugin_update.go` — 插件卡片的「检查更新」（`GET /api/plugins/update-check?name=`）：
  按官方插件中心的更新语义挑候选 —— 比已装版本新、非预发布、未废弃、与当前 dsh 版本
  兼容；已装的是 bundle 时候选也必须声明 `dsh.bundle`；取满足条件的最高版本。只对 profile
  里记录为 registry 范围/标签的依赖生效（`file:`/`link:`/git/scp 形式直接 400
  `err_plugin_update_not_registry`），否则镜像源上的同名包可能是另一个东西。版本元数据用
  镜像源 packument 一次取全（`fetchMirrorPackument`，与市场同一套「只用所选源」规则）。
  **市场/增强插件之外的插件也走每小时后台检测**（`checkScheduled`，见 update.go）：
  控制台启动那一次刻意不查（冷启动不对镜像源发一串请求），手动「检查更新」也不查；
  定时这一轮把插件列表里其余插件按**最多 3 个并发**查一遍，结果只进内存缓存
  （`GET /api/plugins/updates`，只读、不联网、不起 `dsh plugin list`），插件页每 5 分钟
  轮询一次。装/卸/重置插件会清掉对应缓存，**切换 dsh 版本也会清空**（候选的兼容性是按
  当时选中的版本算的，见 `ServerManager.Switch`）。**日志只在确实有更新时记一行**（按
  name+latest 去重，不会每小时重复刷）；单个插件检查失败只在本轮汇总记一条 WARN。
  前端在启停状态右侧加图标按钮（检查中转圈），有更新时版本号旁显示「→ 新版本」、卸载
  左侧出现黄色「更新」；「安装」复用安装任务（`name@version`），成功后由
  `applyInstallResult` 清掉该卡片的更新标记并重拉列表。顶栏下的「可更新」分组按同一份
  合并结果（手动 > 后台）计数与过滤，数量为 0 时按既有规则隐藏，选中它时归零会自动回到
  「全部」。**手动检查的结果存在模块级 `usePluginUpdateChecks`（切子页面不丢；刷新页面才丢，
  后台结果另有后端缓存兜底）**，合并规则在纯函数 `utils/pluginUpdates.ts`：手动优先，但
  检查时的 `current` 与列表里的已装版本不符即视为过期、回退后台结论（否则页面之外换过版本后
  会给出降级箭头并真的装回旧版）。回归测试见 `backend/plugin_update_test.go` /
  `frontend/src/utils/pluginFilter.test.ts` / `frontend/src/utils/pluginUpdates.test.ts` /
  `frontend/src/composables/usePluginUpdateChecks.test.ts`。
- `release-notes` — **两条链路取日志的路子刻意不同，别混**：
  1. **dsh 版本列表**（`update.go` 的 `notesIndex` + `/api/dsh/versions/notes`）：取上游
     `deepseek-ai/deepseek-harness` 的 GitHub Release 正文（tag `dsh-v<版本>`，见
     `dshReleaseTag`）。它是「点某个版本号看那一版」的列表，因此**按版本号索引**：把
     **最近 `dshNotesReleases`（10）个 release 一次拉全**并按版本号建表，之后每次点击都命中
     缓存。不是「一个版本查一次 API」（未认证的 GitHub API 只有 60 次/小时，连点几下就撞
     限流），也**不是把整个仓库的 release 都拉回来**（只覆盖最近 10 个版本，够用：版本列表
     本身也只列最近这些版本）。`Lookup` 的 `loaded` 标志才是「命中不了就是没有」的依据
     （只按 map 命中判会把未知版本反复重查），拉取失败**不置 loaded、也不写缓存**，所以重试
     仍能拿到内容。
  2. **受管插件**（`market.go` 的 `refreshPluginStatus`，市场与增强插件同一套）：
     只取「要装的那一版」（镜像源上的最新版）的正文，按 tag
     `v<版本>` / `dsh-fnos-advanced-v<版本>`（`marketReleaseTag` / `advancedReleaseTag`）
     **单次请求**，写进 `UpdateStatus.ReleaseNotes` 随状态一起推送；**没有索引、没有单独的
     接口、也没有「点版本号才显示」**（前端把它内联在更新弹窗里）。
     只在确实有更新时才拉（没更新时弹窗不显示日志块）。
  **`available=false` 与「空正文」是两回事**（仅 dsh 那条有 available 字段）：前者是**这次
  没取到**（断网/限流，前端让用户重试），后者是拉到了、但该版本确实没有 release 正文 ——
  混成一句会让用户白等或白点。dsh 的正文是**中英双语**（`<h3 id="cn-…">` / `<h3 id="en-…">`
  两段），`splitBilingualNotes` 按**锚点 id** 切分（不按标题文字：那是会变的展示文本），
  英文段落缺失时留空、由前端按界面语言回退中文；dsh 正文统一用 `stripHTMLToText` 压成纯文本
  （前端 `whitespace-pre-wrap` 直出，不解析 HTML），而受管插件那份是**原样 Markdown**
  （前端 `MarkdownText` 渲染）。回归测试见 `backend/release_notes_test.go`。
- `install.go` — 固定 `node-pty` 版本并清理旧 patch（等待 pnpm 与
  `$HOME/.dsh/profiles/web` 就绪；只有发现旧 patch 时才 `pnpm install`）。
- `account.go` — **DeepSeek 官方账号：登录/退出都在控制台侧完成**。平台只认 loopback 回调
  （见「常见的坑」），dsh 自带入口在本部署不可用，所以控制台自己跑：
  `auth_init`（自持 PKCE+state）→ 浏览器授权 → 回收 code（loopback 来源自动落到
  `/oauth/callback`，否则用户在弹窗里粘回地址）→ `auth_exchange` → 按 dsh 的格式写
  `<dsh home>/.dsh/.credentials.yaml`（`deepseek-account-platform/default` 的 grant +
  `device`）→ 用 dsh 的 `account/getState|getProfile|getBalance` 核验与展示。
  写入是**行级手术**（flow 风格一条记录，删旧插新，其它字节不变）+ 临时文件 rename + 0600，
  写完核验、只有 dsh 明确说 `signed-out` 才回滚；dsh 的 credentials-local 监听该文件，
  写入即生效（不用重启）。**但「立刻生效」只对模型侧成立**：`account/getState` 读的是
  provider 内存里的文档，改文件后要过一拍（chokidar 去抖 ~100ms）才更新 —— 所以
  **写入后与退出登录（删记录）后都必须轮询等它认账**（`accountWaitDshState` /
  `accountVerifyStored` / `accountWaitSignedOut`，5s / 250ms），否则登录会被误判成失败
  并回滚、退出登录会让界面停在「已登录」；前端的退出/切换/移除都再用一次短轮询确认快照
  （`waitFor`，最多 5×400ms），不等用户手动刷新。
  回调路径同时挂在 admin 线（`buildHandler`）与反代线
  （`reverseProxy.account`，放在就绪门禁之前）—— **路径必须是 `/oauth/callback`**（平台
  在授权那一步只认它，见「常见的坑」），且反代线自留它会遮蔽 dsh 自己的账号回调路由
  （本部署里那条路走不通）。前端入口是概览页独立的「DeepSeek 账号」卡片：
  `components/account/AccountCard.vue`（大头像 / 联系方式 / 余额 + 多账号列表的切换 /
  移除 / 退出登录；**余额无论多少都显示**（读不到时是「—」，不伪造成 0.00），且按金额
  着色（≥10 元绿 / 3–10 元黄 / <3 元与欠款红）；**赠送金为 0 时不显示**，显示时恒绿）、
  `components/account/AddAccountDialog.vue`（两步登录流程：
  打开授权链接 → 粘贴回调链接）、`components/account/AccountAvatar.vue`（头像兜底渲染）；
  状态与轮询都在 `stores/account.ts`（卡片与弹窗共用同一份，弹窗关掉后仍会轮询到授权
  完成）。弹窗里**不自动开标签页** —— 跳转是用户点的按钮。
  多账号在 `accountvault.go`：dsh 只认一条凭据记录，所以「多账号」= 控制台自己的账号库
  （`$HARNESS_DATA_DIR/dsh-accounts.json`，0600）存多份 token，切换时把对应那份写进那条记录
  并等 dsh 认账（失败回滚）；**当前生效的账号是推导的**（拿凭据 token 与库条目比对），库里没有
  而 dsh 正在用的会在查询状态时自动导入；退出登录只让 dsh 不再用它（账号留在库里），移除才作废
  平台 token。凭据记录键名/格式与 `0.2.0-rc.2` 一致（同 `credentialKey(...)`），写入对老版本
  同样成立（更早没有该插件的版本只当普通记录存着）。回归测试见 `backend/account_test.go`。
  **库文件整份是密文**（AES-256-GCM，与快捷指令同一把主密钥，磁盘形态 `{"version":2,"vault":{…}}`；
  dsh 那份 `.credentials.yaml` 则必须明文，别混）：`loadAccountVault(path, crypt)` **解不开一律报错、
  绝不返回空库** —— 状态查询里的自愈导入是这条只读路径上唯一的写，拿空库去写就把原始密文抹了；
  主密钥不可用时读写都拒绝（`saveAccountVault` 由 `encrypt` 挡住，没有写明文的分支）。
  旧版明文库（version 1）**不迁移**（该版本未对外发布）：明确报错提示删掉重登，也绝不被覆盖。
  **库的每次变更都必须走 `accountVaultMutate`**（锁内重读 → 改 → 落盘）：切换要等 dsh 认账、
  移除要请平台作废 token，中间隔着最长几秒，直接「load 一份快照、改完 save 回去」会把这期间
  别人的改动（新加的账号、刚移除的账号）静默覆盖（与 `quickCmdsMu` 同一个坑，回归测试
  `TestAccountVaultMutateNoLostUpdate`）。`saveAccountVault` 只该由它调用；锁内不许重入、
  也不许做平台请求/等 dsh 这类慢操作。「移除」在库写失败时**如实报错**（账号还在库里，
  凭据已删），不假报成功。
  库路径走 `accountVaultPath(m.renv)`（与 quickCmdsPath 同构：renv 优先、dataPath 兜底）；
  凭据文件走 `$DSH_HOME`（`RuntimeEnv.DshHome`，见 config.go），不再假定 `$HOME/.dsh`
  —— dsh 自己认 `DSH_HOME`，位置写错会让登录「写入成功但 dsh 不认」。
  回归测试见 `backend/accountvault_crypt_test.go`。
- `auth.go` / `visitors.go` / `sse.go` — 登录鉴权、访客跟踪（SSE 推送）、事件流。
- `quickcmds.go` — 终端快捷指令持久化（数据目录下的 `quickcmds.json`，**命令内容加密落盘**）。
  - 磁盘格式**版本 2**：`content` 是密文信封 `{"v":1,"ct":"…"}`，`id` / `name` / `auto` 仍是
    明文（用户往快捷指令里放的常是 `mysql -uroot -p<密码>`、带 token 的 curl，拿到磁盘快照/
    备份的人不该顺手读到；名称是给人看的标签，加密它反而让文件没法排查）。**加密只在落盘这
    一层**：接口收发的始终是明文 `content`，前端不需要知道这件事。
  - 密钥在 `secret.go`：AES-256-GCM，主密钥取 `HARNESS_MASTER_KEY`（外部注入，32 字节
    base64/hex）或数据目录下的 `master.key`（自动生成 0600）；快捷指令、`dsh-env.json` 与
    账号库共用。**主密钥不可用时进程照常启动，但写路径一律拒绝**（绝不退化成写明文），
    见 `AdminMux.crypt` 可为 nil 的语义。
  - **旧明文文件会被主动迁移**（读时就地加密重写 + 启动时再迁一次
    `migrateQuickCmdsAtStartup`）：前端只在打开弹窗时才加载列表，光靠读时迁移兜不住「用户
    几个月没点过它」。迁移不了（空内容/加密失败）就换成**加密后的**占位文案并关掉 `auto`；
    连占位都写不出（或主密钥不可用）时**报错且一个字节都不写**。
  - AAD 绑定 `harness:v1:quickcmd:<指令 id>:<作用域>`：同一张表里两条指令的密文互换位置会
    直接解密失败；`id` 非法（含冒号/空格）或表内重复时由 `reassignQuickCmdID` 重发（**内容
    跟着新 id 重新加密**，否则 AAD 立刻对不上）。
  - **`quickCmdsMu` 必须覆盖整段「读 → 迁移 → 重写」**，不只是单次写：迁移那份过期快照会把
    刚保存的表整表盖回去（前端已乐观更新，用户看到的是「命令莫名消失」）。纪律是**不许重入**。
  - 名称 trim、**命令内容原样保留**（只判「全是空白 = 空」）：内容里的前导/行尾空白与换行都是
    命令的一部分，trim 掉会让「加密前后逐字节不变」这条承诺失去意义。前端
    `QuickCmdEditDialog` 也只 trim 名称，两边口径必须一致。
  - 回归测试见 `backend/quickcmds_crypt_test.go` / `backend/secret_test.go`（密文落盘、明文
    迁移、占位替换、解密失败必须报错、丢失更新、id 重发）。
- `fnos.go` — fnOS open-gateway 客户端（`/var/run/trim_open_gateway_apiscope.socket`）。

**前端（Vue 3，`frontend/`）**

- **强制 Composition API + `<script setup>` + TypeScript**（Vue 3，SSR 下用 Volar / vue-tsc）。
- 子页面统一经 `/` 下的 `?view=xxx` 查询参数切换（`router/index.ts`），避免真实历史
  记录；旧 `/directory` 等路径做 302 重定向。**打开控制台固定进概览页**：没有
  「打开时的默认页面」设置（`useConsolePrefs` 已删除），`App.vue` 的 `applyDefaultView`
  只在 URL 未带 `?view=` 时补上 `view=overview`；它**必须等 `router.isReady()` 再读
  `route.query`** —— 初始导航（含懒加载子页面 chunk）解析完成前 query 还是空的，那时
  判断会把 `?view=logs` 这类直达链接（含旧路径 302 的目标）覆盖成概览。
- 状态用 **Pinia**（`stores/`）；主题 / i18n / 偏好用 `composables/`。
- 终端视图被 `<KeepAlive>` 缓存，切换标签不销毁会话。
- `views/TerminalView.vue` + `components/KeypadBar.vue` — Web 终端页：xterm + `/terminal`
  WebSocket；**单挂载点**（被其他设备接管时进 `detached`：写提示行 + toast，
  **不自动重连**，点「重连」= 显式夺回，见 `DETACHED_PAYLOAD` / `WS_CLOSE_DETACHED`）；
  移动端底部辅助键条 `KeypadBar`（两页：功能键/方向键/常用符号 + 常见标点；Shift 是
  **上档锁定**，见其 `SHIFT_MAP` / `SHIFT_CURSOR`；`@key` / `@toggle` 交由本页发送与
  切换修饰键，方向键长按连发）。`composables/useMobileLayout.ts`（触屏或窄视口 /
  `useWideLayout` 平板档）与 `composables/useKeypadPage.ts`（模块级共享的当前页）。
- i18n（`useI18n.ts`）只存 localStorage，不随设置持久化到后端。
  **语言偏好是三档：`auto`（默认）/ `zh` / `en`**，`locale` 永远是解析后的实际语言
  （`localePref` 才是用户选的档）。`auto` 按浏览器首选语言判定（`detectLocale()`：首选语言
  是 `zh` / `zh-*` 就中文，其余一律英文，拿不到 `navigator` 时按中文）。同一条规则有
  **三份实现**，改判定必须一起改：`useI18n.ts` 的 `detectLocale()`、
  `frontend/index.html` 的首屏内联脚本（早于 Vue 设 `<html lang>`）、以及后端渲染的登录页
  （`backend/auth.go` 的 `loginPageHTML` 脚本）。没存过值 = `auto`；老版本存下的 `'zh'` /
  `'en'` 照旧按显式选择处理。桌面端「控制台设置」卡片是 `md:hidden`（语言只在移动端设置页
  可选），桌面靠侧边栏地球按钮按 `自动 → 中文 → English` 循环，与主题按钮同构。
- **弹窗统一结构**：右上角关闭一律用 `components/DialogCloseButton.vue`（内部是
  `.g-dialog-close`，绝对定位 `right-3/top-6` 的 X 图标；`QuickCmdsDialog` 因标题栏结构
  特殊传 `top-3`，其余弹窗不要覆盖），标题用 `.g-dialog-title`
  （自带 `pr-11` 给 X 让位），底部操作行用 `.g-dialog-actions`；弹窗里的动作按钮一律
  「带边框 + 不填充底色 + 同档字号」—— 普通操作用 `g-btn-secondary`、危险操作用
  `g-btn-danger`、警告用 `g-btn-warning`，**不要在弹窗里用 `g-btn-primary`**（填充色）或
  自创尺寸。新增弹窗时照这套来（列表行内的纯图标按钮仍用 `g-btn-ghost`，那是列表操作）。
  **弹窗正文只分两档，别自创第三档**：主要信息（状态行 / 说明句 / 正文段落 / 更新内容）用
  `text-sm` + `text-ink-soft dark:text-[#A6A6AD]`（多行配 `leading-relaxed`）；次要信息
  （字节数、版本号等元信息、小标题、标签）用 `text-xs` + `text-ink-faint dark:text-[#8A8A92]`。
  更新弹窗的 release 正文曾写成 `text-xs`（比同屏的版本行还小），现已与其它弹窗同档。
  **弹窗打开时 `#app` 会被设成 `inert`**（`composables/useDialogA11y.ts`，引用计数，
  叠加的弹窗全部关闭才还原），所以「弹窗期间仍要能点、仍要被读屏播报」的东西**不能留在
  `#app` 里**：`Toast` 因此 `<Teleport to="body">`（否则关闭按钮点不动、`role="alert"`
  也不播报）。以后新增全局浮层（横幅、进度条之类）照这条来。
  **更新类弹窗的标题右侧要挂对应仓库的 GitHub 裸图标**（`components/GithubIconLink.vue`）：
  标题与图标同处一个 `flex items-center gap-2 pr-11` 的行里，标题用 `.g-dialog-title !pr-0`
  （把 `.g-dialog-title` 自带的 `pr-11` 让给外层容器，否则图标会被推到 X 底下），图标不套
  `g-btn-*`。各目标的外链仓库地址**只有一份**，在 `constants/repos.ts`
  （`repoSlugs` / `repoURL`）—— dsh 在 `ServerVersionsDialog`、插件市场与增强插件共用
  `ManagedPluginDialog`，设置页「关于」弹窗也用它，地址别再各写一份。新增弹窗时记得
  一起挂上图标。
  **「更新日志」弹窗**（`components/ReleaseNotesDialog.vue`，**只有 dsh 版本列表在用**；
  插件市场的日志内联在更新弹窗里，不走这个组件）：把版本号做成**带下划线的
  按钮**（悬停变品牌色 = 全站「可点」的统一提示，与概览页的版本行一致），点开一个只读弹窗
  —— 它**只有右上角的关闭按钮**、没有底部操作行（没有任何可执行动作），正文按纯文本展示
  （`whitespace-pre-wrap`，后端已把 release 里的 HTML 压平）。取数 / 缓存 / 「迟到的响应不
  覆盖当前内容」都在 `composables/useReleaseNotes.ts`，**成功才缓存**（限流/断网那次不记，
  否则用户重试也永远看不到内容）。空文案必须写明「只覆盖最近 10 个版本」（`release_notes_empty`）。
  **更新内容的内联展示**（受管插件在 `ManagedPluginDialog.vue`）：`v-if="hasUpdate && releaseNotes"` → 次要小标题
  `update_release_notes` + `max-h-44 overflow-y-auto` 的盒子 + `MarkdownText`；正文用
  `text-sm` + `ink-soft` + `leading-relaxed`（见上面「正文只分两档」）。没有正文时整块不渲染。
  **弹窗打开时必须锁背景滚动**：`useBodyScrollLock(可见性)`（`composables/useBodyScrollLock.ts`，
  模块级引用计数 —— 叠加的弹窗/二次确认各加一层，全部关闭才解锁），否则移动端能拖拽弹窗
  背后的控制台页面。实现是「body 固定定位 + 负 top 抵消」，**别退化成给 html/body 加
  `overflow: hidden`**（本项目是 height:100% 布局，那样背景会跳回顶部）。`ServerVersionsDialog`
  与 `ManagedPluginDialog` 曾漏接（`UpdateSection` 的注释还误以为它们自己会锁），现已补上。
  **弹窗里的长信息要按「组合」换行**：dsh 版本行是「版本号 + dist-tags + 安装/使用状态」，
  窄屏放不下时要求**版本号独占一行、标签与状态整组落到下一行** —— 做法是版本号加
  `whitespace-nowrap`（否则会在连字符处折断成两行），并把标签+状态包进**同一个 flex 项**
  （父级 `flex-wrap` 只按整项换行，不会出现版本号与某个标签各占半行）；容器的 `min-w-0`
  必须保留，否则撑不下时不会换行而是横向溢出。极窄（如 375px 且同时有「切换 + 删除」
  两个按钮、两个标签）时标签与状态自身仍可能再折一行 —— 空间确实不够，不是排版 bug。
- **移动端（<md）页面滚动在 `main` 上，不在文档上** —— `main` 高度 = `100dvh − var(--bottom-nav-h)`、
  `overflow-y: auto`（`App.vue`）。原因是**滚动条归属滚动容器**：文档滚动时它贯穿整个视口，
  滑到底（overlay 滚动条也一样）会压在 fixed 底栏上。改这块要连带三处：
  1. `main` 上的 `data-scroll-lock` 是 `useBodyScrollLock` 的锚点 —— 锁文档那套对元素级滚动
     容器无效（弹窗遮罩不可滚动，手指在上面拖会滚动 `main`），所以锁定时会一起冻住它并还原
     滚动位置；桌面端 `main` 是 `overflow: visible`，composable 会自动跳过。
  2. 终端页 / 日志页自带 `h-[calc(100dvh_-_var(--bottom-nav-h))]`，与 `main` 等高，因此移动端
     **不需要**再为底栏留底部空白（原来那句 `pb-[calc(var(--bottom-nav-h)_+_var(--kb-inset))]`
     已去掉，只剩 `pb-[var(--kb-inset)]` 给键盘让位）。
  3. 键盘弹起 + 终端页在场时 `html[data-kb]:has(.terminal-page) main { height: auto }`
     （见 `style.css`）。**用 `height: auto` 而不是 `overflow: hidden`** —— 某些机型上
     `--vv-h` 比 `main` 的内容盒（`100dvh − --kb-inset`）略大，裁剪会把底部辅助键栏切掉。
  桌面端维持文档滚动：`md:h-auto md:overflow-visible md:pb-0`。验证脚本量三件事即可：
  文档 `scrollHeight === innerHeight`（不滚）、`main` 底边 === 底栏顶边、弹窗打开时
  `main` 的 `overflow` 变 `hidden` 且滚动位置不变（关闭后还原）。
- **四个可滚动子页面（概览 / 设置 / 插件 / 目录）的顶栏不参与滚动** —— 由
  `PageHeader` 的 `sticky` prop 提供（终端 / 日志是整屏定高、自身不滚动，**不要**传），
  根节点因此固定多一层 `div`：sticky 时它是标题栏的遮罩层（`sticky top-0 z-20` +
  `-mt-3 sm:-mt-4 pt-3 sm:pt-4` + `bg-bg dark:bg-[#0B0B0F]`），非 sticky 时是纯结构层
  （不加类，对布局透明 —— 已核对终端 / 日志页的几何逐项不变）。三条要点：
  1. 移动端滚动容器是 `main`、桌面端是文档，`position: sticky` 粘的正是**最近的滚动
     容器**，所以两端一套规则、不写断点；`-mt-*` 与 `pt-*` 成对，让**静止位与固定位
     重合**（卡片滚动前后相对视口一动不动），且背景连卡片上方那条留白一起盖住 ——
     这组数值与各页外壳的 `pt-3 sm:pt-4` 绑死，改外壳顶部留白必须同步改。
  2. 这层必须是不透明的**页面底色**（同 `App.vue` 根节点）：内容从标题栏后面经过，
     圆角与四周留白靠它遮住。它的宽度就是外壳内容宽（= 卡片宽 = 内容宽），因此不需要
     负外边距去铺满 —— 那会让 `max-w-6xl` 居中 + `pl-[16.5rem]` 的桌面布局横向溢出。
  3. z-index 抬到 20 才不会被内容压住（`.g-card-hover` 的 transform 与 `.g-fade-in`
     都会自建层叠上下文）；弹窗（`z-50` / `z-[60]`）与 toast（`z-[100]`）仍在它之上。
- **全局禁选 / 禁原生拖拽 / 输入框禁自动填充**（`style.css` + `App.vue`）：
  `html { user-select: none }` 全局禁止文本选择，需要拖选的地方必须显式加 Tailwind 的
  `select-text`。现在加了的：`LogView` 的日志 `<pre>`、`TerminalView` 整页，以及弹窗里
  **错误/诊断类文本块**（`ManagedPluginDialog` 的失败提示、检测诊断与 npm 尾行；
  `ServerVersionsDialog` 的列表拉取失败提示、安装失败提示与 npm 尾行）—— 这些内容常要
  拿去搜/贴，不让选中等于逼用户手抄。刻意**不放**的：日志路径与「自动滚动」状态、插件名与
  版本号（插件名走「点击即复制」，见 `PluginsView` 的 `copyPluginName`）。输入框 /
  textarea / contenteditable 已在同一条规则里放开。
  **原生拖拽**由 `App.vue` onMounted 里捕获阶段的 `dragstart` 统一拦掉 —— Chromium 把
  v-html 注入的内联 SVG 图标当图片一样可拖，随手点一下就拖出半透明拖拽快照；将来要加拖拽
  排序/拖放上传，给对应元素标 `data-allow-drag` 即可放行。所有输入框都要带 `autocomplete`
  （密码框用 `new-password`，其余 `off`）。剪贴板写入统一走 `utils/clipboard.ts`
  （http 反代访问时没有 Clipboard API，内部有 execCommand 兜底），别再各写一份。
- **列表自动刷新要记住滚动位置，手动刷新不记**（`utils/scroll.ts` + `PluginsView.vue` 的
  `reloadKeepingScroll`）：插件页在启停 / 卸载 / 重置后会清缓存重拉列表，而重拉期间列表被
  加载态替换、页面高度骤降，浏览器会把滚动位置夹到 0 —— 用户操作完就被甩回列表顶部。
  现在重拉前后各记一次位置（`captureScroll` / `restoreScroll`，文档与移动端 `main` 两种
  滚动容器都覆盖），新列表渲染完再还原成「大致位置」（内容变短时交给浏览器夹住）。顶栏
  「刷新」按钮**刻意不走**这条路：那一次仍停在列表最上方。两条时序不能省：还原前要
  `await nextTick()`（新内容没渲染完时写回的滚动位置会被夹小）；卸载/重置还要先等一拍，
  让确认弹窗的滚动锁（`useBodyScrollLock`）释放并把文档滚回原位，否则记到的是 0。
- **插件页的「重启生效」提示条钉在顶栏下沿**（`PluginsView.vue`）：它是操作入口（点它才
  重启 dsh），而自动刷新已经保住了滚动位置 —— 用户往下翻着操作时，这条提示不能跟着列表
  滚出视口。做法是自己 `sticky`，`top` 取**实测**的顶栏高度（`headerRef` 的 `$el` +
  `ResizeObserver`：顶栏高度随断点留白、语言与窄屏换行变化，写死像素在 320px + 英文
  （顶栏折成两行、高 102px）时会压住标题）。`-mt-3 pt-3` 与页头的 `mb-3` 抵消，静止位与
  固定位重合；这层必须是**不透明的页面底色**（提示条本身是半透明琥珀色，只靠它会透出底下
  的卡片）；z-10 在列表之上、顶栏（z-20）与弹窗/toast 之下。

---

## 4. 必须遵守的规则（Agent 优先）

1. **不要破坏“运行时 baseurl”机制** —— 改前端资源路径/API 时，始终经
   `runtimeBase()` / `document.baseURI`，不要硬编码前缀。
2. **不要硬编码平台路径** —— 用环境变量（`TRIM_APPDEST`、`TRIM_PKGVAR`、
   `HARNESS_*`）而非写死 `/var/apps/Harness`（除非是 `install.go`/`fnos.go` 等
   明确约定平台常量的位置）。
   - **后端自己产生的文件一律落在统一数据目录**（`HARNESS_DATA_DIR`，默认
     `$TRIM_PKGVAR`）：日志、PID、`config.json`、`session.key`、终端会话镜像与
     dsh 数据备份都在 `RuntimeEnv` 里由它派生（`config.go` 的 `dataDirFromEnv` /
     `dataPath`）。**不要再新增「单独设置某个文件路径」的环境变量**（`HARNESS_LOG_FILE`、
     `HARNESS_SESSION_DIR` 等已全部移除），也不要另写一份路径拼接。工具链缓存（npm / pnpm）
     是唯一例外，但也归在数据目录下（`config.go` 的 `dataSubdirFor` /
     `npmCacheDirFor` / `pnpmCacheDirFor` / `pnpmStateDirFor`）：
     `PNPM_HOME` 环境变量优先、缺省时取 `<数据目录>/pnpm`（不能留空，否则 pnpm 的 store
     落到 `$HOME/.local/share/pnpm/store`，与 profile 的 `node_modules` 记录的 `storeDir`
     不一致，插件安装/更新会以 `ERR_PNPM_UNEXPECTED_STORE` 失败）；`npm_config_cache` /
     `pnpm_config_cache_dir` / `pnpm_config_state_dir` 由 `buildEnv` 与 `terminalEnv` 恒下发到
     数据目录下的 `npm-cache` / `pnpm-cache` / `pnpm-state`（并列入 `dsh_env.go` 保留名），
     **别让 dsh 派生的 npm/pnpm 写回 `$HOME`**。变量名别按直觉改：npm 读 `npm_config_*`，
     pnpm 的配置只认 `pnpm_config_*`。node-gyp 的 `npm_config_devdir` **不要设** —— npm 11
     对未知配置每次都会打 `Unknown env config "devdir"` 警告（它的缓存放 `$HOME/.cache/node-gyp`）。
3. **反代端口改动必须“先绑新、再关旧”，且默认不监听** —— 端口是可持久化配置项
   （`AppConfig.ProxyPort`，默认 `3079`，不再读 `PROXY_PORT`），另受「端口访问」开关
   `AppConfig.ProxyPortEnabled` 控制（**默认关闭**，关闭时不监听任何 TCP 端口）；保存时
   经 `applyProxyListen` → `startProxy` 同步绑定新端口：绑定失败（占用/无权限）必须整次
   拒绝保存且旧监听不动，成功后由 `startProxy` 关闭旧监听；关闭开关走 `stopProxy`。
   只有 `startProxy` 能建监听，且必须 `tcp4` + `0.0.0.0`（不得绑 `[::]` 双栈）。
4. **PID 感知** —— 涉及 dsh 进程生命周期/状态时，用 `effectivePID()` 而非直接信任
   `m.cmd.Process.Pid`（dsh 会装插件自重启）。
5. **前端改动必须重编译验证** —— 修改前端后运行构建并刷新确认，别只改文件。
6. **遵循 Vue 最佳实践** —— 优先 Composition API；状态进 Pinia；可复用逻辑进
   composables。
7. **日志只用 `logInfo` / `logWarn` / `logError`，且用英文** —— 不要再引入
   `logger()` / `log.Printf` / `fmt.Println`。基础的成功操作（PID 文件写入、无需重装的
   空操作、回收子进程成功等）**不记日志**；只记状态变化、用户发起的操作与失败/异常。
   - **会进日志的错误串必须是英文**：判别方法很简单 —— 这个错误会被 `logXxx(..., err)`
     打印吗？会就写英文。已经踩过的三个点：拉镜像源元数据、`verifyInstall` 的校验失败、
     `patchAttachmentFsync` 的补丁失败，都是中文串顺着 `logWarn(..., err)` 进了日志（现已
     改成英文）。
   - 守卫：`backend/logging_test.go` 的 `TestNoChineseInLogCallText`（日志调用的实参不得含
     非 ASCII）与 `TestLoggedErrorsAreEnglish`（那条链路上会进日志的错误串必须纯 ASCII）；
     镜像源中文名的守卫在 `backend/mirror_log_language_test.go`。
   - **界面文案的英文由「后端给 code + 参数、前端查字典」提供**，见下面第 13 条。
   高频路径（状态轮询、每小时自动检测）要么只在结果真正变化时记一行，要么依赖
   `logging.go` 的重复抑制，**不要每次调用都刷一行**。dsh 子进程的输出必须原样透传，
   不要加前缀或改写格式（控制台靠「无 `[Harness]` 前缀」把它识别为黄色 dsh 输出）。
8. **保持双语注释习惯** —— 现有代码中文注释占多数，新增注释建议保持项目既有风格。
9. **一个终端会话同时只有一个操作端（单挂载点，语义不可回归）** —— 后端 `Session.conn`
   就是唯一挂载点，`attach` 换主并返回旧连接，handler 用 `kickDetached` 通知旧端
   （`\x1b]detached\x07` + close 4001）；被顶掉端的输入 / 尺寸在服务端丢弃
   （`errNotOwner`）。前端收到后进 `detached` 状态（提示 + **不自动重连**，否则两端会
   互相顶号），点「重连」= 显式夺回。不要改成「多端同时挂载」，也不要给 detached 加自动重连。
10. **终端辅助键条的显隐不能按宽度断点** —— `md:`（768px）只表示「屏幕宽」，iPad 的 CSS
   宽度是 768/834/1024px，会被判成桌面而丢掉整条辅助键（触屏上再没有 ESC/Tab/Ctrl/Alt/
   方向键）。一律走 `composables/useMobileLayout.ts`（触屏 **或** 窄视口），**不要写回
   `md:hidden`**；「平板档（两页并排）」用同文件的 `useWideLayout()`（就是 md 断点，别另发明数值）。
11. **控制台不再有任何「更新包」发布资产** —— 自我更新已整体移除，控制台不再从
   GitHub Release 下载二进制、也不再校验 `.sha256`；`harness-build.yaml` 与
   `assetURL` / `checksumURL` / `releaseChecksum` / `verifyFileSHA256` 一并删除，
   **不要把它们加回来**（升级只走 fpk，见规则 14）。
   - **dsh 服务、插件市场、增强插件都没有发布资产**：dsh 由控制台 `npm install` 官方
     npm 包（`server.go`），受管插件由 `dsh plugin add`（`market.go`）。旧版本的
     `server-*` 压缩包与 `.tar.xz` 解码通路已整体删除（`extractTarXz` /
     `github.com/ulikunitz/xz` 都不在了，设备上不再需要 `xz-utils`）；
     `server-build.yaml` / `build.yml` 这两个 CI workflow 也已删除。
   - **本地备份恒为 `.tar.gz`**（`tgzDir` / `tgzDirAs`），解压走 `extractTarGz`
     （`extractArchive` 只是唯一入口）。不要把备份改成别的格式。
12. **dsh 版本安装 / 插件市场安装的三条硬约束（改这两条链路前必读）** ——
   - **只用设置页选中的那一个镜像源、不自动换源**：`npmMirrors` 只是候选表（阿里云 /
     腾讯云 / 华为云 / 官方源），实际取用一律经 `selectedNpmMirror()`（读
     `AppConfig.NpmRegistry`，默认 `aliyun`）。同一个源失败就直接报错并提示去设置页换源，
     不再「换下一个源重跑」，也**不再把官方源当作隐式兜底**（只有用户主动选中才用）。
     dsh 安装用 `--fetch-timeout=5000 --fetch-retries=0`（单请求 5 秒拿不到响应即失败）；
     插件市场的**安装/更新**（`add`）用 `--registry=<所选源>`。**`remove` 绝对不能带
     `--registry`** —— pnpm 的 remove 没有这个选项，带上会以 `Unknown option: 'registry'`
     失败，而错误信息还会误导成「镜像源都失败了」；卸载走 `runPluginCmdOnceFor`
     （执行一次、不带 registry）。镜像源的持久化与校验在 `config.go` /
     `handleSaveSettings`（`npmRegistry` 字段），回归测试见 `backend/npm_registry_test.go`。
   - **让 dsh 自己也走镜像只有一条通道：`PNPM_CONFIG_REGISTRY` / `NPM_CONFIG_REGISTRY`**
     （设置页「加速dsh」，`AppConfig.NpmEnvEnabled`，默认开）。`buildEnv`
     把 `selectedNpmMirror().URL` 注入 dsh，dsh 派生的 pnpm / npm（plugin-manager 的
     `pnpm install`、dsh-market 里的安装、agent 在项目里执行的 npm 命令）随之走镜像 ——
     plugin-manager 靠 `pnpm config get registry` 判断「pnpm 自己的源」，注入后它就不再
     带 `--registry`，安装与版本查询一起落到同一个源。**变量名别按直觉改**：pnpm 不读
     `npm_config_registry`（11.7 / 11.23 实测都忽略它），只认 `pnpm_config_*` /
     `PNPM_CONFIG_*`；npm 只认 `npm_config_*`，少一个就有一半命令直连官方源。代价是环境
     变量优先级高于项目 `.npmrc`（私有源/Verdaccio 项目会被覆盖，`@scope:registry` 不受
     影响），且 `npm publish` 也会指向镜像 —— 所以这个开关可以关。关闭时不注入、也不
     剥除同名变量（那是用户自己的环境）；控制台自身的安装始终显式带 `--registry`，与它
     无关。回归测试见 `backend/npm_env_test.go`。
   - **镜像源一律用英文 slug 标识**（`npmMirror.Slug`：aliyun / tencent / huawei / npmjs，
     取用入口 `mirrorLogName()`）：日志必须全英文（规则 7），而界面文案要能随语言切换 ——
     后端下发的进度/错误文案与 `DshInstallState.Mirror` 里都只放 slug，前端 `useI18n` 的
     `tr()` 把「参数值正好是镜像源 slug」换成 `settings_npm_registry_*` 的译文
     （中文「阿里云」/ 英文「Aliyun」）。**别把 `mirror.Name`（中文）写进日志、错误链或
     fixture 之外的界面字段**，它现在只用于后端内部与测试；回归测试见
     `backend/mirror_log_language_test.go`（含一条「日志调用不得引用 `mirror.Name`」的源码守卫）。
   - **插件市场装的是「版本号最高的一版」，不是 `dist-tags.latest`**：`latest` 是手动标签，
     会滞后或指向另一条线。检测与安装都走 `newestVersion`（版本号排序取最高），安装命令是
     `add dshmarket@<精确版本号>`（**不要写回 `@latest`**）。**dsh 版本行的红点现在也是同一套
     语义**（用户要求「不区分标签通道，版本号大就提示」）：基准改成列表里最高的一版
     （`newestOf`），列表里仍标注 latest/alpha/next，但标签不参与判定 —— 别再改回
     `dist-tags.latest`。
   - **版本列表 / 市场本地检测是「缓存优先」，不要顺手加回 TTL 或改成每次都查**：
     `refreshVersions(force)` 与 `detectPluginLocal(force)` 在 `force=false` 时只要有缓存就
     直接返回（不联网、不起子进程）；刷新的入口只有「弹窗里的刷新」「后台自动检测 / 手动检查」
     与「市场装/卸完成」三处（另加「设置页保存了新镜像源」时会异步跑一次完整检测，
     同时重拉版本列表与受管插件的最新版）。
     这两个查询一个要打一次所选镜像源、一个要起 1~3 秒的
     `dsh plugin list` 子进程，被状态重算/页面打开这些高频场合反复触发过。
     受管插件本地检测有两个**刻意**的例外（见上面 `market.go` 那条）：检测**失败**的结果不写进
     缓存，且每个「dsh 刚就绪」的时刻补查一次 —— 否则「查不了」会被缓存住、界面一直显示「—」。
   - **附件 fsync 补丁必须在 `npm install` 之后由控制台补上**（`patchAttachmentFsync`）：
     dsh 的 attachment-local 会逐级上溯 fsync 到 `/`，而 fnOS 的 `/vol1`、
     `/vol1/@appshare` 是 mode 000（trim_acl 只给穿越），非 root 读不了 → `EACCES` →
     **WEB 端上传文件/图片整体失败**。锚点缺失时只记 WARN（不阻塞安装），但绝不会静默通过。
   - **顺序**：市场安装/卸载是 pnpm 在 profile 里跑并持有 profile 写锁，**绝不能在它跑的时候
     停 dsh**（会留下陈旧锁）。所以是「先跑完插件命令 → 过忙守卫 → 重启 dsh 让 bundle 生效」；
     切换 dsh 版本同样是「过忙守卫 → 停 dsh → 用新版本启动」。
   - **控制台侧所有 `dsh plugin …` 都走 `DshManager.RunPluginCommand`**（超时由调用方给：
     插件页的只读命令用 `pluginCmdTimeout`、市场 `add` 用 `marketCmdTimeout`）。它做两件事：
     执行前清陈旧锁、全程登记 `PluginCmdRunning()`（忙守卫与概览页风险提示的来源）。第 5 节
     那条硬约束里有这条的完整来龙去脉与回归测试位置。
   - **安装开始前必须把版本目录重建出来**（`resetVersionDir`）：`npm install --prefix <dir>`
     的目录不存在时 exec 直接 chdir 失败，错误还会被算到镜像源头上。
     失败（npm 或校验）后要删掉整个版本目录，别留半成品（回归测试
     `TestInstallVerifyFailureCleansUp` / `TestInstallMirrorFailureCleansUp`）。
   - **安装入口也要校验 `dshMinVersion`**：列表已经过滤掉更早的版本，直接调
     `/api/dsh/versions/install` 也必须拒绝（装出来在子路径挂载下必然 404）。
   - **忙拒绝回 409**：`busyf(...)` 产生的错误经 `writeErrOperation` 映射成 409 Conflict，
     其余参数/状态错误仍是 400 —— 前端不依赖状态码，但「稍后重试就行」与「请求本身有问题」
     得区分开。

13. **面向用户的文案一律「后端给 code + 参数，前端查 i18n」** —— 用户可见的每一句话
   （toast / 弹窗 / 进度行 / 状态说明）都要能随界面语言切换，而语言只存在前端的
   localStorage 里，后端并不知道。机制在 `backend/uimsg.go`：
   - 后端只回**稳定 code + 参数**，中文原文作为「前端不认这个 code」时的兜底：
     `uiErr("err_need_version", "缺少 %s", "field", "version")`（错误）、
     `busyf("err_backup_running", "…")`（并发拒绝 → HTTP 409）、
     `writeErrU(w, 400, "err_need_version", "缺少 version")`（handler 内的文案）、
     `setMsgFields(&st.Message, &st.MessageRef, "msg_install_done", "dsh %s 安装完成", "version", v)`
     （状态里的进度/说明文案）。
   - code 就是前端 i18n 的 key（`frontend/src/composables/useI18n.ts` 的 zh / en 两份字典）。
     命名：错误 `err_*`、进度/状态 `msg_*`，小写 snake_case；参数名用 `detail` / `version` /
     `min` / `max` 这类，中文原文里用 `%s`（按参数顺序填），前端译文的占位符用 `{参数名}`。
     参数是「k/v 成对展开」的实参列表，不要传 map。
   - **参数值要能翻译时不要传已经本地化的文本**：镜像源传 slug（`aliyun`），前端 `tr()`
     会换成 `settings_npm_registry_*`（见规则 12）。
   - **只有面向用户的文案才带 code**：诊断类错误（会进日志、或只是 npm/exec 的原始输出）
     保持英文原文；状态里的诊断文本（npm 尾行、平台返回的原始 msg）用 `setMsgFields(…, "", line)`
     原样直出、**不带引用**（翻译原始输出没有意义）。
   - 前端渲染一律走两个 helper（别自己拼 `st.error || fallback`）：
     `uiText(text, ref, fallback)` 渲染「原文 + 引用」，`uiErrText(e, fallback)` 渲染抛出的
     错误（`serverapi` 的 `ApiError` 带 code/params）。`useI18n` 的 `t()` 只用于前端自己的文案。
   - 后端渲染的独立页面（登录页 / 等待页）用不了前端运行时，各自处理：登录页读
     `localStorage['console-language']` 用页内脚本换 `data-zh`/`data-en`（`backend/auth.go`）；
     等待页本身就是双语页，detail 给中英各一行（CSS `white-space:pre-line`）。
   - 守卫：`backend/uimsg_test.go` —— 用语法树扫出所有用户文案调用点，断言
     **每个 code 在前端 zh / en 两份字典里都有**、**占位符数量 == 参数个数**（防
     `%!s(MISSING)` 出现在界面上）、以及 setErrFields/setMsgFields 成对写入语义。
     新增一句提示 = 后端加 code + 前端补两条译文，跑一次 `go test` 就知道漏没漏。
   - 反面教材（本次踩过）：前端用 `st.error.includes('用户取消')` 判断「用户取消了下载」——
     语言一换就失效；现在后端在取消时置 `Cancelled` 标记 + code，前端只看结构化字段。

14. **控制台没有自我更新，升级只走 fpk 安装包** —— 平台侧的部署脚本/依赖与 dsh 的配套
   版本都在 fpk 里，让控制台自己替换二进制只会得到「二进制换了、平台侧没换」的半升级状态。
   因此 `update.go` 里不再有 GitHub tag 探测、发布资产下载、备份替换与 `syscall.Exec`，
   前端概览页也没有「控制台版本」行与更新弹窗；`AppConfig.ProxyUpdate`（「代理harness更新」）
   与 `err_update_*` 系列界面文案一并删除。
   - **不要再把任何变体加回来**：包括「只允许同 major.minor 小版本」那套闸门
     （`harnessUpdateTarget` / `sameMinorLine` / `StoreUpdate` / `StoreVersion`）、
     `POST /api/update/download|install|discard|cancel|pause`、待安装包目录
     （`backup/pending/`）与代理更新开关。
   - 更新检测（每小时 + 手动「检查更新」）只覆盖 dsh 服务、插件市场与增强插件，
     全部走设置页选中的 npm 镜像源。
   - `harnessVersion` 保留：随官方账号登录的客户端元数据上报，不参与更新判定。

---

## 5. 常见的坑（Gotchas）

- **`go clean -cache` 会清掉整个 Go 构建缓存** —— 这是构建脚本的刻意行为，保证
  embed 资产改动一定被编进去；不要误以为异常。
- **`embeddedFS` 的 embed 目录在构建后会被 `rm -rf`** —— 编译产物里已内含资源，
  源码树中 `backend/embed` 通常不存在/为空，属正常。
- **懒加载 chunk 取不到时的兜底不能无条件 `preventDefault()`** —— Vite 的
  `handlePreloadError` 在事件被取消时是 `return` 而不是 `throw`（`baseModule().catch(…)`），
  动态 import 会以 `undefined` **resolve**：`defineAsyncComponent` 把这个结果缓存成「已解析」
  后**永不重试**，界面永久空白，`router.onError` 也拿不到错误。`main.ts` 只在「真的发起了
  整页重载」时才吞掉错误（30 秒节流命中就放行），并给了原生 DOM 的刷新横幅作为出口；
  按需加载的弹窗（如 `UpdateSection` 的两个）必须传 `onError` 并把 mounted 标记置回 false，
  否则一次偶发失败就让该弹窗在本会话内再也打不开。CSS 预加载失败不属于这一类，别触发重载
  （会丢掉终端页 KeepAlive 状态与未保存表单）。
- **token 仅捕获一次** —— `tokenScanner` 命中后回调置空（按行扫描，不会因为启动日志
  刷屏而漏扫）；每次 `dsh.Start()` 会重置 token，但**保留会话 Cookie**（`Stop()` 也
  刻意不清，见 `forgetDshProcessLocked`）：dsh 的 `dsh-auth-*` 由持久签名密钥签发，
  跨重启/换版本仍然有效，是否真的可用由 `ProbeAuth` 探测（401 = 无效、200/303 =
  有效、404/5xx/连接错误 = 未知；从未存过 cookie 时直接判无效且**不发请求**，日志要
  把它和「dsh 拒绝了旧凭据」区分开）。旧版 dsh 不打印 token 时，`WaitToken` 会等满
  20 秒返回 `""`。**别把 Stop 改回清 cookie**：重启路径会因此失去探测兜底，慢设备
  又只能干等新 token。
- **反代放行门禁只有一个入口 `reverseProxy.state()`** —— 反代从控制台启动的第一刻就在
  监听（早于 dsh），放行必须同时满足「启动流水线已收尾（`bootState` 不是
  starting/auth/deps）+ dsh 端口已监听 + `DshManager.SessionSettled()`」；等待页与
  `GET /_ready` 共用这一份判定，避免“轮询说就绪 → 跳转 → 又是等待页”的抖动。
  由此两条硬约束：
  1. **任何启动/重启 dsh 的路径都必须经 `captureDshSession`** —— `Start()` 与
     `Stop()` 都会递增启动代号使上一代凭据失效（Stop 也递增，防止飞行中的探测/补偿
     在停止后把旧代标成已落定）。`captureDshSession` 在 token 兑换成功、或探测到旧
     cookie 仍有效之后才调用 `markSessionSettledGen` 标记落定；**拿不到凭据不再算
     落定**（旧实现无论有没有 token 都落定，慢启动时会把用户放行到 dsh 的 401）。
     拿不到时标记 `auth-failed`（等待页停在可操作提示）并启动 `StartAuthRepair`
     后台补偿（退避重试，最长 5 分钟）。漏掉 `captureDshSession` 就不会落定，反代
     永远停在等待页。
  2. **不要为了“更快看到界面”放宽门禁**（例如只留 `checker.quick()`）：端口通了但凭据
     没换到就放行，只会把用户送进 dsh 的未授权响应；而把 `deps` 阶段的放行提前，会让
     流水线收尾重启 dsh 时界面随即失效。
- **反代不向 dsh 暴露「中间有代理」的痕迹，这是全局策略、不是逐插件白名单** ——
  `forward()` 对**所有** dsh 流量都删掉 `forwardingTraceHeaders`（`Forwarded` /
  `x-forwarded-*` / `x-real-ip` / `cf-connecting-ip`）并且不再追加自己的
  `x-forwarded-for/host/proto`，同时把 Host 改写成 dsh 上游、Origin 改写成同源。
  理由是部署形态本身：dsh 只监听 `127.0.0.1`，反代是唯一入口，请求到这里之前已经过
  控制台登录或飞牛网关鉴权，而控制台还有完整终端（root 等价）—— 插件那层
  `loopback-only` 栅栏在控制台内部不构成额外安全边界，只会把「经网关/端口访问」变成
  403。控制台自己的访客 IP 记录读的是**进站**请求头（`auth.go` 的 `realIP`），不受影响。
  已知的两族栅栏（都是「回环对端 + 无转发标记头 + Host 是回环 authority」）：
  1. **dsh 市场**：既拦重启请求（`trustedRestartRequest`，POST `/dsh-market/restart`
     见转发标记头直接 403），又用状态轮询回答「从当前页面发起的重启能不能过栅栏」
     （`restartReachableFrom` → `GET /dsh-market/status` 的 `restartReachable` 字段，
     #782/#678），前端拿到 false 就**把「立即重启」按钮藏起来**。两半共用同一判据，
     伪装对两者必须同时成立，否则就是「按钮点不到、接口却能通」。
  2. **技能中心**（`@linxin666/dsh-client-ui-skill-explorer`）：九条
     `/api/dsh-skill-explorer/*` 路由（list/read/set-enabled/set-provider-enabled/
     create/update/delete/import/health）共用同一个 guard —— loopback 直连，或
     `remoteWebUiPairing` 的配对设备 cookie；本部署没有配对服务，之前经网关或端口
     进来的请求全被 403 `forbidden: loopback-only`（正是逐路径白名单漏掉的那一族）。
  **别再改回按路径开白名单**（`isLoopbackFencedRoute` 已删除）：那份名单只会持续欠账，
  新装插件/插件新增接口都会复现同一个 403。新增插件时只需读一眼它的栅栏实现，
  确认判据确实是「回环 + 无转发痕迹」；若它检查的是别的东西（配对 cookie、
  `desktop` 标记、自定义头），那才是需要单独处理的例外。回归测试见
  `backend/proxy_market_restart_test.go`（含转发头清单守卫）与
  `backend/proxy_skill_explorer_fence_test.go`（九条路由 × 两种挂载）。
- **反代有「根挂载」与「子路径挂载」两种形态，自留路径一律经 `proxyMount`** ——
  子路径挂载是控制台 admin socket 上的 `<AdminBaseURL>/dsh`（`AdminMux.dshUI`），
  网关把 `/app/Harness/…` 整段转发到 `app.sock`，反代在
  `stripMount` 里剥掉前缀（此后 `r.URL` 是挂载内路径），因此：
  1. **新增/修改反代自留路径（`/_login`、`/_logout`、`/_ready`）或任何 302 目标时，
     必须用 `p.mount.join(...)` / `joinURI(...)` 补回前缀** —— 直接写绝对路径在子路径
     部署下会把浏览器送出挂载目录（登录、登出、等待页轮询与 Refresh 兜底都会失效）。
     `auth.go` 的登录页表单 action 用 `__LOGIN_ACTION__` 占位符注入同一个换算结果。
  2. **不要把挂载前缀硬编码进代码**：它就是 `AdminBaseURL + "/dsh"`（在
     `newAdminMux` 里拼出，见 `m.dshUI.mount`）。独立 dsh socket 那条线已移除
     （`HARNESS_PROXY_SOCK` / `HARNESS_PROXY_BASEURL` 不再存在）；网关侧只有
     `/app/Harness` 一个前缀，不需要「按更长前缀优先匹配」。
  3. **dsh 侧不需要 baseurl**：0.1.7-alpha.1 起其前端全走文档相对路径（`<base href="./">`），
     浏览器自己拼出 `<prefix>/api`；不要试图去改写 dsh 的产物，也不要为了“兼容子路径”
     给 dsh 传前缀参数。此机制的前提是 **dsh ≥ 0.1.7-alpha.1**，更早版本在子路径下必然 404。
- **`PROFILE_TEMPLATES.web.bundles` 注入已成历史** —— 旧流程在（已删除的）
  `server-build.yaml` CI 里把 `dshmarket` 塞进 server 包的 `dependencies` 与 profile
  模板；现在 dsh 是控制台原样装的官方 npm 包，**不再有任何注入**，市场就是一个普通
  profile 插件（装它 = `dsh plugin add`）。
  别再把「市场由 server 包提供」当成前提 —— 老设备上 profile 里可能还留着 `dshmarket` 在
  `dsh.profile.bundles` 里但没有依赖，那种状态在控制台里就是「未安装」，装上依赖即可。
- **dsh 0.2.1 把 host 服务 `webRuntime` 改名成 `webStartup`，老第三方插件会「静默挂起」** ——
  0.2.0-rc.2 由 `dsh-web-app` 提供 `webRuntime`，0.2.1 线改为 `webStartup`（同一份
  `trustedHosts` 语义，栅栏行也改成 `ctx.webStartup.trustedHosts`），且**没有留别名**。
  `dsh-better-sidebar@0.26.1`（npm 最新版）的 `inject` 里写死 `"webRuntime"`，于是永远停在
  dsh 启动输出的 `pending (waiting for service: webRuntime)`：它的 `/sidebar/api/*`、
  `/sidebar/ws/*` 根本没注册 —— 前端看到**一串 405**（dsh webServer 对未匹配路径的 POST
  默认回 405、GET 回 404），WS 升级无人应答、连接被静默关闭，经网关就是 **502**。
  两个反直觉点：①**版本栅栏拦不住它** —— 该插件没声明 `engines.dsh`，peerDeps `^0.2.0-rc.2`
  覆盖 0.2.1，栅栏放行后才挂起（0.2.1-alpha.4 起栅栏优先看 `engines.dsh`，作者没声明就仍按老
  规则）；②控制台目前只是把 dsh 的 stdout 原样透传进日志，界面不提示这类激活失败。
  排查口诀：**先看 dsh 启动输出里的 `pending (waiting for service: …)` /
  `skipping profile bundle …`**（后者如 `@anweat/dsh-browser` 声明 `<0.2.1-0` 被整体跳过），
  再怀疑代理与网关 —— 服务改名这类破坏栅栏是看不见的。已确认的适配方式：改插件那两处名字
  （`webRuntime` → `webStartup`），或加一个把 `webStartup` 映射成 `webRuntime` 的兼容 shim。
- **官方账号的 OAuth 回调只能落在 loopback 且路径固定 `/oauth/callback`（平台硬规则），
  别再改 dsh 的产物去适配它** —— 实测 `auth_init`：只有 `http://` +
  `{localhost,127.0.0.1,[::1]}` 的 `redirect_uri` 被接受，公网 https/http、局域网 IP、
  甚至 `https://127.0.0.1:…` 一律 `50005 PAYLOAD_SCHEMA_MISMATCH`；`login_source` 无关，平台也
  没有设备码轮询。**更隐蔽的一条：`auth_init` 对路径是宽松的（任意路径都能过），但用户点
  「登录」真正授权时平台会拒掉非 `/oauth/callback` 的路径 —— 页面只显示「授权失败」**。
  实测对照（同一台设备、同一时刻，只差路径/请求头）：`.../oauth/callback` 成功跳转，
  `.../app/Harness/dsh/_account/callback` 授权失败；请求头换成浏览器风格无效、换成
  `Mozilla/5.0 (compatible; harness-console)` 也不影响 → **路径是唯一变量**。因此排查这类
  「授权失败」先怀疑路径，别怀疑 UA / 风控。也就是说**授权码只能落在发起登录那台浏览器的
  loopback 上** —— 改 dsh 的 `loginOrigin`/回调路由都没用（那是 v1 补丁的错误，已废弃），
  正解是控制台自己跑这套流程（见 `account.go`）；`authorize_id` **只能用一次**，用户在
  授权页「后退再点一次登录」必然看到「授权失败」。
  另：凭据文件 `<dsh home>/.dsh/.credentials.yaml` 里装着用户所有的密钥，写入只能做
  **行级手术**（flow 风格一条记录 + 临时文件 rename + 0600），并且写完要向 dsh 核验
  （`account/getState`）才算成功。
- **`ConfirmDialog` 的 `confirm` 事件在「关闭」之后才发 —— 动作不能存在被关闭路径清掉的状态里** ——
  它的 `onConfirm()` 是 `close(); emit('confirm')`，而 `close()` 会发 `update:visible(false)`
  **和** `cancel`。因此 `@confirm="kind === 'x' ? doA() : doB()"` 这种「用弹窗可见性推导动作」
  的写法必然出错：`update:visible` 先把 kind 清掉，confirm 到达时走的是 else 分支（实测：账号
  弹窗里点「移除账号」执行成了「退出登录」，日志里只有 `signed out`、没有 `removed account`）。
  安全写法是全仓库通用的那套：`v-model:visible="xxxVisible"` + **独立的 target ref**
  （只在打开时赋值、动作自己收尾），`@confirm="target && doThing(target)"`。
- **反代端口默认 `3079`（设置页可改，持久化在 `config.json` 的 `proxyPort`）、
  dsh 端口默认 `13080`** —— 冲突排查先看这两个；两者不可相同（设置页与后端都校验）。
- **dsh 的跨进程写锁会因「持有者被杀」而残留，代价是 120 秒白等** ——
  `@deepseek-ai/dsh-atomic-write` 的 `withFileLock` 用 `<文件>.lock` + `wx` 独占创建、
  只在 `finally` 里删除；持有者被杀死（用户取消安装、进程被重启带走）就永久残留，
  而实现上**不清理陈旧锁**，等待上限又可以是 120 秒（plugin-manager 的 `lockWaitMs`
  默认值）。于是 `profiles/web/package.json.lock` 一旦残留，「插件列表 / 安装 / 更新」
  全部会等满 120 秒再失败（现象：市场内无法更新、控制台插件列表空白，浏览器轮询还会
  不断堆积挂起的 dsh 进程）。harness 现在在**启动 dsh 前**与**执行 `dsh plugin …` 前**
  会清掉「锁文件里的 PID 已不存在」的锁（`DshManager.cleanStaleProfileLocks`）。
  由此推出三条硬约束：
  1. **不要按进程名杀 node**：`pkill -x MainThread|node-MainThread` 会命中该用户下
     *所有* Node 进程 —— 包括插件市场正在跑的 `dsh plugin --profile web add`（它正持有
     上面那把锁）及其 pnpm 子进程，杀完就留下陈旧锁。`DshManager.Stop` 已改为只按
     PID / 进程组精准终止，不要再退回按名杀。
  2. **凡是会停 dsh（或删 ~/.dsh）的操作，动手前必须过忙守卫**：插件的安装/卸载
     （不论市场面板发起还是控制台插件页发起）都在 dsh 进程内持有那把锁，停 dsh 会连带
     终止它的进程组，把持有者一起带走 —— 安装白做，还留下陈旧锁。
     - `replaceBusyGuard()` 是所有「停 dsh 之前」的统一前置检查（先挡、再停），当前的调用点：
       **恢复 dsh 数据**（会删 `~/.dsh`，经 `stopDshForReplacement`）、**切换 dsh 版本**（`ServerManager.Switch`）、
       **市场/增强插件安装卸载后重启 dsh**（`restartDshForPlugin`）。被拒绝时不产生任何停机、不改盘。
     - 守卫来源：市场 `/dsh-market/status` 的 busy + `DshManager.PluginCmdRunning()`；
       市场不回答视为不忙（恢复这类抢修不被挡）。**控制台自己发起的每一条插件命令都要
       登记进这个计数** —— 插件页的 list/remove 与插件市场的 add/remove/list 都必须走
       `DshManager.RunPluginCommand`（它顺带清陈旧锁）。曾经市场的 add 直接调
       `runDshCmdTimeout` 绕过它，于是忙守卫对「控制台正在装市场」完全瞎；回归测试见
       `backend/plugin_cmd_entry_test.go`（含一条源码守卫）。
     - 例外是概览页的「停止/重启 dsh」与插件页的「重启生效」按钮：那是用户的即时意图，
       **不挡**；改为在确认弹窗里提示 —— 弹窗打开时查 `GET /api/dsh/busy`
       （`AdminMux.dshBusySnapshot()`），有插件操作在跑就显示风险提示。这个端点刻意不塞进
       高频轮询的 `/api/dsh/status`。
  3. **「dsh 装在哪」只有两个入口**（`server.go` 顶部的两个函数）：`serverRootFor(renv)`
     给出 `${数据目录}/server`，`versionDirFor/versionBinDirFor/versionDshBinFor` 给出某个
     版本的目录与可执行文件。`DshManager`（PATH 注入、启动）与 `ServerManager`
     （列表/安装/删除/切换）都走它们，**不要再各拼一份路径**；测试靠 `renv.DataDir`
     指向临时目录，因此不会碰到真实的装盘目录。
- **主目录（dsh 的 HOME）不可切换，别再把这个功能加回来** —— 资源页曾经可以把某个
  「已授权目录」设为 dsh 的 HOME，现已整体移除（`AppConfig.HomeDir`、
  `/api/dsh/set-home`、`handleSetHome` 都没有了；`DshManager.effectiveHome()` 恒返回
  `renv.Home`）。原因不是「迁移配置不好使」，而是**目标目录的权限由平台共享模型决定**：
  飞牛用户共享目录用 `mode 000` + ACL + `system.trim_acl` 扩展属性授权，应用写出的
  每个文件能否被读，取决于飞牛层为它写下的那条逐文件记录；记录一旦写坏（实测见到
  24 字节的残缺记录，正常是 44/84 字节），**连文件属主（dsh 自己）读它都会 EACCES**，
  于是 `dsh plugin --profile web …` 在第一步读 `profiles/web/package.json` 时就抛
  未捕获异常退出（现象：插件列表空白、市场里装不上，控制台日志里什么都没有 ——
  因为根本没有陈旧锁可清，30 秒锁巡检再正确也无从下手）。在应用自己拥有（`owner=Harness`、
  mode 非 0）的目录里不会这样：即使同一条记录写坏，POSIX 属主权限仍然兜底。
  排查同类问题时：`cat <home>/.dsh/profiles/web/package.json` 应以 dsh 的身份（Harness）
  读得通，读不通就是这个问题。
- **iOS 上「菜单内焦点搬家」的 `relatedTarget` 是 null（历史缺陷，上游已根修）** —— dsh 旧版
  的模型座位（`conversation.input.model`）在根节点用 `onBlur` 关菜单，守卫写成
  `event.relatedTarget instanceof Node && (rootRef/menuRef 包含它)`：桌面上点选项时焦点落在该
  选项、守卫放行；**iOS WebKit 在菜单内按钮之间搬家时 `relatedTarget === null`**，守卫直接
  `close()`，菜单在 `mousedown` 与 `click` 之间被卸载 —— 选项的 `click` 没有目标、React 的
  `onClick` 不跑，也就永远没有 `session/selectModel`（现象：菜单能开、根面板两行点得动、进
  二级面板点选项毫无反应；桌面正常）。**上游已在 `ModelSelect` 根节点用 `onMouseDown` +
  `preventDefault()` 保住焦点（0.2.0-rc.1 起都在），反代那段 `focusout` 捕获守卫与
  「浏览器兼容模式」开关（`AppConfig.BrowserCompat`）已整体移除**，别再把它加回来 ——
  真机实测关掉开关后 iPhone 上菜单一切正常。
  排查同类问题的通用教训（那套临时打点已随缺陷修复删除，别再去找它）：**观测手段必须能区分
  「事件是否到达目标」与「目标是否还在文档里」** —— 只看服务端有没有收到请求，会把「事件到了
  但元素随即被卸载」误判成「事件没到元素」（本次就是因此先误修了一版）；真遇到这类真机独有的
  问题时，临时用「URL path 打点 + access.log 还原」取现场，用完就删，不要常驻在注入脚本里。
- **终端辅助键条：显隐按「触屏 or 窄视口」，两页靠按钮切换（不做滑动），Shift 是上档锁定** ——
  iPad 的 CSS 宽度 ≥768px，用 `md:hidden` 会整条丢掉键条（触屏上就没有 ESC/Tab/Ctrl/Alt/方向键），
  故显隐一律走 `useMobileLayout()`；平板档（`useWideLayout()`，≥768px）**两页并排**显示、
  不显示切页按钮。手机档单页：第一页只在**右侧**显示「›」、第二页只在**左侧**显示「‹」
  （两侧不同时出现，结构上不存在循环、不支持滑动切页），`useKeypadPage().step(±1)` 夹取不循环，
  页状态是**模块级共享**的（切页面/切视图再回来不跳回第一页）。Shift 锁定时符号键发上档字符
  （`SHIFT_MAP`）、方向键变 Home/End/PageUp/PageDown（`SHIFT_CURSOR`，键面 HM/ED/PU/PD），
  **键面文字与发出的字符必须一起变**（只改颜色或只改文字都是 bug）；因此 `TerminalView` 的
  「修饰键输入一次后自动解除」**必须排除 shift**（只清 ctrl/alt）。根节点的
  `@touchstart.prevent.stop` 要保留：它阻止浏览器把触摸合成为鼠标事件与长按菜单，单次按键的
  `@click` + `@touchstart.prevent` 双保险依赖它。验证时按**可见**判定
  （`getBoundingClientRect().height > 0`）——旧的 `md:hidden` 只隐藏不卸载，只看 DOM 会假阳性。
- **移动端终端：触摸滚动是前端自己实现的，键盘弹起时还要锁死文档滚动** —— 两者都不能改回
  「交给浏览器」：
  1. **xterm 不处理触摸滚动**：它只监听 wheel/鼠标；那个可滚动的 `.xterm-viewport` 是屏幕层
     `.xterm-screen` 的**兄弟节点**，手指落点永远不在它身上，浏览器只能顺着祖先链去滚**整个
     文档** —— 现象就是「终端内容不滚、整页（含辅助键栏）被拖着上滚」。所以
     `TerminalView.onTouchMove` 自己把手指位移按行高（`.xterm-screen` 高度 ÷ `term.rows`）换算成
     行数调 `term.scrollLines()`（**正数 = 往新内容方向**，与自然滚动同向；只把整行位移记进基准，
     余量留给下一次 move），判定为竖向滚动后 `preventDefault()` 接管这次手势；`.term-container`
     上的 `touch-action: none` 则在触摸起始就关掉浏览器的平移/缩放手势。**三条缺一不可**：删掉
     preventDefault 或 touch-action 都会让拖拽重新升级成「滚文档」，改用原生滚动则永远不会生效。
     长按粘贴菜单（600ms）与它的「位移 >10px 取消」判定必须共存：滚动判定只看竖向主导的位移。
  2. **键盘弹起时要连文档带 `main` 一起锁**：`html[data-kb]` 下终端页高度已是可视视口高度
     （`--vv-h`），但 App 根节点的 `min-h-screen`、`main` 的高度式与给键盘预留的
     `padding-bottom`（`--kb-inset`）仍可能让外层比可视视口高出一截，手指一拖照样把整页带走、
     辅助键栏随即离开键盘顶边。`style.css` 对 `html[data-kb]:has(.terminal-page)` 做两件事：
     把 html/body 的 `overflow` 锁成 `hidden`（外加 `overscroll-behavior: none` 断链式滚动），
     并把 `main` 退回 `height: auto`（移动端滚动在 `main` 上，见前面那条；用 h-auto 而不是
     overflow:hidden，否则 `--vv-h` 略大于内容盒的机型会把键栏裁掉）。`:has()` 限定范围很重要：
     终端页被 `KeepAlive` 切走后其 DOM 不在文档里、选择器自然不匹配，其它页面键盘弹起时
     **仍然要能滚动**到被键盘挡住的输入框。
     验证（无头 Chrome + CDP 触摸事件即可复现）：手机视口下沿终端上下拖动，`.xterm-rows` 文本要变化
     且 `window.scrollY` 恒为 0；注入 `data-kb` + `--vv-h` 后键栏底边必须正好落在 `--vv-h` 处、
     `main` 无滚动余量（`scrollHeight === clientHeight`），
     `document.scrollingElement.scrollTop` 强设为 200 也要被钳回 0。
- **单挂载点（一个终端会话只在一台设备上进行）** —— `Session.attach()` 回放历史 + 发 ready 后
  在 `connMu` 内**原子换主**并返回旧连接；`kickDetached()` 给旧连接发 `\x1b]detached\x07`（先）
  与 close 4001（后，双保险——帧被代理吞掉也能靠码判定），写带 1s 超时，**绝不能让这次写阻塞
  新端挂载**。前端 `detached` **不自动重连**（否则两端互相顶号），「重连」= 显式夺回；顶号只
  作用于该会话，同一设备其他连接不受影响。验证：假连接单测 attach / isOwner / detach /
  kickDetached 语义（`backend/terminal_attach_test.go`）；沙箱里 PTY 建不起来
  （`/dev/ptmx: permission denied`），真会话必须部署后真机验证（两台设备 / 两个浏览器上下文
  互相顶号，且被顶端不自动重连）。
- **dsh 的插件 bundle 带一年期 `immutable` 强缓存且无 `ETag`/`Last-Modified`** ——
  响应头为 `Cache-Control: public, max-age=31536000, immutable`；`rev` 由 dsh 自身生成、
  不随 harness 升级变化，且该路由严格校验 `rev`（改写/省略一律 404），故 URL 无法被
  harness 击穿。**普通刷新不回源**：调 dsh 插件资源时看不到效果，先排查缓存，不要直接
  怀疑代码。注意反代**已不再改写任何 JS 产物**（曾经的 V8-only 比较改写、会话自愈探针、
  iOS 模型菜单失焦守卫都随 dsh 上游自修整体移除，见 README「反代对 dsh 产物的改写（已全部
  移除）」），现在只有 HTML 会被注入：与引擎无关的引导脚本（open-in-app 屏蔽）和一条隐藏
  dsh 设置页 `settings.action` 入口的样式 —— HTML 每次刷新都回源。
- **控制台自己的前端资源缓存策略**（`admin.go` 的 `serveBytes`）—— 与上面 dsh 那套刻意相反，
  按「文件名有没有内容哈希」分成两类，**不要合并**：
  - `assets/**` 是 Vite 的内容哈希产物 → `public, max-age=31536000, immutable` 长期强缓存
    （首屏几个百 KB 的 bundle 不再每次回源）。文件名随内容变，所以升级后拿到的必然是新字节；
  - `index.html` / `callback.html` 等入口文件（名字不带哈希）→ `no-cache` + 内容摘要 `ETag`
    （命中回 304）。**别给入口文件加强缓存**：缓存住它就挡住了后续版本的资源名切换，表现为
    「升级了控制台还是旧界面」——与上面 dsh 插件 bundle 同一个坑。
  内嵌 FS（`//go:embed`）没有可用的修改时间，校验器只能用内容摘要 ETag；`spaPath()` 会把
  无扩展名的 SPA 路由都映射到 `/index.html`，因此前端路由回退也走「不缓存」那条分支。
- **目录页的宿主桥接必须在「页面加载时」握手（`@trimjs/web-app` 的 60 秒窗口）** ——
  现象：打开控制台一段时间后再进目录页，「添加授权目录 / 打开」点了毫无反应（不报错、
  不弹 toast）；关掉应用窗口重开、马上进目录页又正常。成因链：
  1. 飞牛桌面（宿主）挂载应用 iframe 时建立 postmate 连接，**握手超时写死 60 秒**
     （宿主前端包 `n1e({ ..., timeout: 60 * 1e3 })`，包在 `/usr/trim/www/assets/index-*.js`）；
     超时即 `destroy()` 掉自己的 `message` 监听 —— 之后子页再发 SYN 永远没人应答。
  2. 子页 SDK 的初始化链在宿主无应答时**不会失败**：1.5s 宿主探测 → 5s 扩展宿主探测 →
     一条**无超时、永不 settle**的兜底连接，且该结果按模块缓存。
  3. 于是 `sdk.ready()` / `openFileManager()` / `pickUserFile()` 全部永久 pending ——
     这不抛错，所以既没有 toast 也没有日志，表现就是「按钮没反应」。
  硬约束：**SDK 单例在 `main.ts` 的 `primeTrimApp()`（`utils/trimApp.ts`）里创建，页面一
  加载就握手**；视图里不要再 `new TrimApp()`（等视图挂载才握手就晚了）；等待桥接一律走
  `trimAppReady()`（带超时，超时给用户「关闭并重新打开本应用」的提示）。刷新 iframe 救不回来
  （宿主侧的监听已经没了），只能回桌面重开应用窗口。
  排查同类问题：宿主打开文件管理器时会打 `GET /app/token` 与 `/websocket?type=file`，
  `/usr/trim/nginx/logs/access.log` 里「进了目录页却没有这两条」就是握手已失效的现场。

---

## 6. 命令速查

```bash
make dev              # 开发构建
make release V=1.0.1  # release 构建 + 版本号
make clean            # 清理产物
./build.sh            # 同一流水线的替代脚本（dev 也 strip）

cd frontend && npm run dev      # 仅前端热更（配合后端调试）
cd frontend && npm run build    # 前端构建
```

---

## 7. 新增/修改时建议的自查清单

- [ ] 前端资源与 API 是否走 `runtimeBase()`？
- [ ] 是否硬编码了平台路径/端口？
- [ ] 涉及 dsh 进程时是否用 `effectivePID()`？
- [ ] 前端改动是否已重新构建并验证 URL？
- [ ] 新增 Pinia store / composable 是否遵循现有结构？
- [ ] 版本号改动是否经 `-ldflags` / `make release V=...`（或 `./build.sh release 1.0.1`）
      注入，而非改代码常量？
- [ ] 新增的用户可见文案是否走「后端 code + 前端 i18n 两条译文」（见规则 13）？界面是用
      `uiText` / `uiErrText` 渲染的，而不是直接拼 `st.error`？
