package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv" // 新增导入
	"strings"
	"sync"
	"time"
)

// AppConfig holds the settings editable from the frontend.
type AppConfig struct {
	DshPort int `json:"dshPort"`
	// ProxyPort 是反向代理（TCP 根挂载）的监听端口，默认 3079，随配置持久化。
	// 它只决定 harness 自身监听哪个端口对外提供 dsh 界面，不再是
	// 「dsh 端口」的对偶（dsh 只监听本机，由反代转发），因此改端口只影响反代自身：
	// 保存后立即同步监听（见 applyProxyListen），不需要重启 dsh 或控制台。
	ProxyPort int `json:"proxyPort"`
	// ProxyPortEnabled 是设置页「端口访问」开关（默认关闭）：打开时 harness 才监听
	// TCP 反代端口（ProxyPort，仅 IPv4 通配 0.0.0.0），对外提供 dsh 界面的根挂载；
	// 关闭时不监听任何 TCP 端口，只经控制台入口（admin socket）下的 /dsh 子路径
	// 挂载提供 dsh 界面。默认关闭是为了不让反代/管理入口在公网 IPv6 上被直接暴露
	// （审核要求，见 startProxy 的 tcp4 绑定）。保存后即时生效（applyProxyListen）。
	ProxyPortEnabled bool `json:"proxyPortEnabled"`
	// ProxyEnabled 是设置页「代理dsh」开关：只影响 dsh 进程自身的出网环境变量
	// （见 dsh.go 的 buildEnv）。控制台自身的版本检测与 dsh 版本安装、插件安装都
	// 直连各自的数据源，不走这个代理。
	ProxyEnabled bool   `json:"proxyEnabled"`
	ProxyAddr    string `json:"proxyAddr"`
	// NpmRegistry 是设置页「npm 镜像源」选中的源，取值是 npmMirrors 里的 Slug
	// （aliyun / tencent / huawei / npmjs），默认 aliyun（阿里云）。
	//
	// 它决定 dsh 服务与两个受管插件（市场 / 增强插件）安装、更新、版本检测时使用
	// 哪个 registry：**只用所选源、失败即报错**，不再自动换源。空串（旧配置 / 旧版
	// 前端没提交该字段）按默认阿里云处理，非法值在保存时拒绝、加载时回退默认。
	NpmRegistry string `json:"npmRegistry"`
	// NpmEnvEnabled 是设置页「加速设置 → 加速dsh」开关（默认开启）：
	// 打开时 DshManager.buildEnv 把 NpmRegistry 选中的源以 PNPM_CONFIG_REGISTRY /
	// NPM_CONFIG_REGISTRY 注入 dsh 进程，dsh 派生的 pnpm / npm（插件安装、市场内安装、
	// agent 执行的 npm 命令）随之走镜像，不必每条命令都带 --registry。
	//
	// 变量名不是想当然的：pnpm 不读 npm_config_registry（11.7 / 11.23 实测都忽略它，
	// 只认自己的 pnpm_config_* / PNPM_CONFIG_* 前缀），npm 才读 npm_config_*。
	// 关闭时控制台不注入、也不剥除同名变量（那是用户自己的环境）；控制台自身的安装
	// 始终显式带 --registry=<所选源>，不受这个开关影响。保存后需重启 dsh 才生效。
	NpmEnvEnabled bool `json:"npmEnvEnabled"`
	// 登录鉴权恒开启（没有 authEnabled 开关，旧配置里的 authEnabled 字段加载时被忽略）；
	// Password 为空时没有可校验的口令，沿用历史行为直接放行（见 auth.go 的 isAuthed）。
	Password     string `json:"password,omitempty"`
	AuthTTLHours int    `json:"authTTLHours"` // 登录鉴权有效期（小时），默认 4
	// dsh 进程内存限制（MB），通过 NODE_OPTIONS 生效。
	// 未设置（0，首次启动或旧配置缺字段）时由 detectNodeHeapLimitMB 取当前 node
	// 自身的堆上限（`v8.getHeapStatistics().heap_size_limit` 折算为 MB）兜底，
	// 不再写死一个与机器无关的 2048。
	// DshMemAuto 为 true（默认）时由系统 node 自动分配内存，不传 NODE_OPTIONS。
	DshMemLimit int  `json:"dshMemLimit"`
	DshMemAuto  bool `json:"dshMemAuto"`
	// DshEnvEnabled 是设置页「运行环境」卡片里的「自定义环境变量」开关（默认关闭）。
	// 打开后 DshManager.buildEnv 会把数据目录下 dsh-env.json 里的变量注入 dsh 进程；
	// 变量值加密落盘（见 dsh_env.go）。保存配置后仍需重启 dsh 才生效。
	DshEnvEnabled bool `json:"dshEnvEnabled"`
	// DshVersion 是**当前选中的 dsh 服务版本**，即 `${TRIM_PKGVAR}/server/<版本>`
	// 的那个目录名（如 "0.2.0-rc.2"）。空串表示未选中任何版本：控制台版本行显示
	// 「未安装」，dsh 也无法启动（见 server.go）。
	//
	// 这是本应用唯一的 dsh 版本来源 —— 不再有「server 包内置在 fpk 里」这一形态，
	// 也没有压缩包备份/回退：换版本 = 换一个已安装的版本目录（见 SwitchVersion）。
	DshVersion string `json:"dshVersion,omitempty"`
	// NodeVersion 是**当前生效的托管 Node.js 版本**（`<数据目录>/runtime/node/<版本>`）。
	// 控制台运行 dsh、安装 dsh 版本、执行插件命令与 pnpm 都只用这一份托管 node，
	// 不回退系统 PATH（见 runtime_node.go）。空串表示尚未安装 Node.js 运行时。
	NodeVersion string `json:"nodeVersion,omitempty"`
	// 主目录（dsh 的 HOME）**不可配置**：它恒为本应用的 shares 目录
	// （/var/apps/<AppName>/shares/<AppName> 的实际路径），见 DshManager.effectiveHome。
	// 曾经存在的 homeDir 配置项与资源页的「设置为主目录」功能已整体移除 —— 目标目录的
	// 平台权限模型（飞牛共享目录的 ACL / `system.trim_acl` 扩展属性）会让 dsh 的 profile
	// 文件对应用用户不可读，插件安装直接崩，风险不可控。
	//
	// 历史：曾有过 BrowserCompat（「浏览器兼容模式」）开关，为 iPhone 上「模型 / 推理等级
	// 菜单点选项没反应」注入一段 focusout 守卫。dsh 上游已在 ModelSelect 的根节点用
	// `onMouseDown` + `preventDefault()` 保住焦点（WebKit 不再在 click 前搬走焦点，也就
	// 不再产生 relatedTarget 为 null 的 focusout），该注入的目标消失，开关与注入一并移除
	// —— 来龙去脉见 proxy.go 中「转发路径上不再改写 JS 产物」那段说明。
	//
	// 旧 config.json 里遗留的 browserCompat 是未知字段，json.Unmarshal 会直接忽略。
}

// RuntimeEnv 描述进程启动时的环境（环境变量来源，含路径与凭据）。
// 注意：反向代理端口不在其中 —— 它是可变的用户配置（AppConfig.ProxyPort）。
//
// 所有「后端自己产生的文件」都统一落在 DataDir 下（见 dataDirFromEnv）：
// 日志、PID、配置文件、会话密钥、终端会话镜像与 dsh 数据备份。单独设置这些
// 路径的环境变量（HARNESS_CONFIG_FILE / HARNESS_LOG_FILE / HARNESS_PID_FILE /
// HARNESS_DSH_PID_FILE / HARNESS_QUICK_CMDS_FILE / HARNESS_SESSION_DIR /
// HARNESS_SESSION_KEY_FILE）已移除，要换位置就换 DataDir。
// 例外：PnpmHome（pnpm 的 home，PNPM_HOME）环境变量优先，缺省时取 DataDir/pnpm
// —— pnpm 按 $PnpmHome/store/<版本> 定位 store，留空会与 profile 的 node_modules
// 记录的 storeDir 对不上（ERR_PNPM_UNEXPECTED_STORE），见 loadRuntimeEnv 的说明。
type RuntimeEnv struct {
	// DataDir 是统一的后端数据目录（HARNESS_DATA_DIR，默认取平台变量 TRIM_PKGVAR）。
	DataDir      string
	ConfigFile   string // DataDir/config.json
	AdminSock    string
	AdminBaseURL string
	LogFile      string // DataDir/harness.log
	// PidFile 是 harness 控制台自身的 PID 文件路径（DataDir/harness.pid）；
	// DshPidFile 是 dsh 服务进程的 PID 文件路径（DataDir/dsh.pid）。二者用途不同：
	// 前者标识控制台进程，dsh 装插件自重启等场景下保持不变；后者跟随 dsh 实时
	// PID，dsh 停止时移除。
	PidFile      string
	DshPidFile   string
	TRIMApiToken string
	TRIMAppDest  string
	TRIMAppName  string
	Path         string
	Home         string
	// DshHome 是 dsh 的**数据根**（`$DSH_HOME`，dsh 自己解析为「显式配置 > $DSH_HOME >
	// ~/.dsh」，见 @deepseek-ai/dsh-home-paths 的 resolveDshHome）。平台启动脚本会注入它
	// （实测本机为 $HOME/.dsh），控制台里只有凭据文件按它定位（见 accountCredentialsPath）——
	// 凭据必须写在 dsh 真正读的那个文件上，否则登录会「成功但 dsh 说没登录」。
	// 其余 `<home>/.dsh/...`（profiles、备份包）仍按 Home 拼：备份包的条目名就是 `.dsh`，
	// 改它等于改备份格式，目前没有理由动。为空时调用方回退 `<Home>/.dsh`。
	DshHome       string
	PnpmHome      string
	Lang          string
	QuickCmdsFile string // 终端快捷指令持久化文件路径（DataDir/quickcmds.json）
	SessionDir    string // 终端会话临时镜像目录（DataDir/terminal-sessions，停止时整目录清除）
	// DshEnvFile 是设置页「自定义环境变量」的持久化文件（DataDir/dsh-env.json：
	// 变量名明文，变量值逐条 AES-256-GCM 密文，见 dsh_env.go）。
	DshEnvFile string
	// MasterKey / MasterKeyFile：快捷指令「命令内容」加密用的主密钥（见 secret.go）。
	// MasterKey 来自 HARNESS_MASTER_KEY（外部注入，优先），它不是路径而是密钥本身——
	// 「不让密钥与密文同放」靠它；MasterKeyFile 恒为 DataDir/master.key（缺失时自动生成 0600），
	// 与其它后端自产文件一样只跟着 DataDir 走（AGENTS.md 规则 2）。
	MasterKey     string
	MasterKeyFile string
}

var (
	cfgLock sync.RWMutex
	cfg     AppConfig
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// dataDirFromEnv 解析统一的后端数据目录：HARNESS_DATA_DIR 优先，其次平台变量
// TRIM_PKGVAR；两者都没有（开发/测试环境）时退回当前工作目录 —— 派生出的文件名
// 于是仍是相对路径，与历史行为一致。
//
// 每个调用都会重读环境变量（单测用 t.Setenv 注入临时目录），因此不要在进程中途
// 改这两个变量：路径会跟着漂移。
func dataDirFromEnv() string {
	if v := os.Getenv("HARNESS_DATA_DIR"); v != "" {
		return v
	}
	if v := os.Getenv("TRIM_PKGVAR"); v != "" {
		return v
	}
	return "."
}

// dataPath 返回数据目录下的文件/子目录路径。给「拿不到 RuntimeEnv」的路径解析用
// （包级默认值、单测构造的空 RuntimeEnv）；正常路径请直接用 RuntimeEnv 里已解析
// 好的字段。
func dataPath(elem ...string) string {
	return filepath.Join(append([]string{dataDirFromEnv()}, elem...)...)
}

// dataSubdirFor 返回数据目录下的固定子目录（renv 优先、环境变量兜底）。
// npm / pnpm 的缓存与状态都归在这里：dsh 进程、终端与插件安装共用同一份，
// 既不写用户的 HOME（应用共享目录），也能随卸载一起清掉。
func dataSubdirFor(renv *RuntimeEnv, name string) string {
	dir := ""
	if renv != nil && renv.DataDir != "" {
		dir = renv.DataDir
	} else {
		dir = dataDirFromEnv()
	}
	return filepath.Join(dir, name)
}

// npmCacheDirFor 返回 npm 的缓存目录（<数据目录>/npm-cache）。
//
// 刻意不用默认的 `$HOME/.npm`：dsh 的 HOME 是本应用的共享目录
// （/vol1/@appshare/Harness），飞牛的共享目录权限模型下应用写进去的文件可能连属主
// 都读不到（见 AGENTS 的「主目录不可切换」一节）。控制台自己的 npm 调用（装 dsh
// 版本、装 pnpm、浏览器运行时）与下发给 dsh / 终端的 npm_config_cache 都指到这里。
func npmCacheDirFor(renv *RuntimeEnv) string { return dataSubdirFor(renv, "npm-cache") }

// pnpmCacheDirFor 返回 pnpm 的元数据缓存目录（<数据目录>/pnpm-cache，pnpm 的
// cacheDir）。pnpm 的 store 由 PNPM_HOME 推导（<数据目录>/pnpm/store），cacheDir
// 是另一个位置（registry 元数据 / lockfile-verified），默认在 $HOME/.cache/pnpm，
// 必须显式下发 pnpm_config_cache_dir 才不会落到 HOME。
func pnpmCacheDirFor(renv *RuntimeEnv) string { return dataSubdirFor(renv, "pnpm-cache") }

// pnpmStateDirFor 返回 pnpm 的状态目录（<数据目录>/pnpm-state，pnpm 的 stateDir，
// 只放 pnpm-state.json 这类更新检查状态；默认在 $HOME/.local/state/pnpm）。
func pnpmStateDirFor(renv *RuntimeEnv) string { return dataSubdirFor(renv, "pnpm-state") }

func loadRuntimeEnv() RuntimeEnv {
	appDest := os.Getenv("TRIM_APPDEST")
	appName := os.Getenv("TRIM_APPNAME")
	dataDir := dataDirFromEnv()
	home := os.Getenv("HOME")
	// dsh 数据根：$DSH_HOME 优先，否则 <HOME>/.dsh；主目录也拿不到时留空（由调用方处理，
	// 绝不能拼出 ".dsh" 这种**相对**路径 —— 那会落到进程当前工作目录）。
	dshHome := os.Getenv("DSH_HOME")
	if dshHome == "" && home != "" {
		dshHome = filepath.Join(home, ".dsh")
	}
	quickCmdsFile := filepath.Join(dataDir, "quickcmds.json")
	sessionDir := filepath.Join(dataDir, "terminal-sessions")
	// PNPM_HOME：环境变量优先；缺省时固定到 <数据目录>/pnpm（平台 corepack 时代的
	// PNPM_HOME，现存 store 也在这里）。不能留空 —— pnpm 会改用
	// $HOME/.local/share/pnpm/store，与 profile 的 node_modules 记录的 storeDir
	// 不一致，插件安装/更新直接以 ERR_PNPM_UNEXPECTED_STORE 失败。数据目录不是
	// 绝对路径（开发/单测未设 HARNESS_DATA_DIR / TRIM_PKGVAR）时不拼相对路径。
	pnpmHome := os.Getenv("PNPM_HOME")
	if pnpmHome == "" && filepath.IsAbs(dataDir) {
		pnpmHome = filepath.Join(dataDir, "pnpm")
	}
	return RuntimeEnv{
		DataDir:       dataDir,
		ConfigFile:    filepath.Join(dataDir, "config.json"),
		AdminSock:     envOr("HARNESS_ADMIN_SOCK", filepath.Join(appDest, "app.sock")),
		AdminBaseURL:  envOr("HARNESS_ADMIN_BASEURL", "/app/Harness"),
		LogFile:       filepath.Join(dataDir, "harness.log"),
		PidFile:       filepath.Join(dataDir, "harness.pid"),
		DshPidFile:    filepath.Join(dataDir, "dsh.pid"),
		TRIMApiToken:  os.Getenv("TRIM_API_TOKEN"),
		TRIMAppDest:   appDest,
		TRIMAppName:   appName,
		Path:          os.Getenv("PATH"),
		Home:          home,
		DshHome:       dshHome,
		PnpmHome:      pnpmHome,
		Lang:          os.Getenv("TRIM_SYS_LANGUAGE"),
		QuickCmdsFile: quickCmdsFile,
		SessionDir:    sessionDir,
		DshEnvFile:    filepath.Join(dataDir, dshEnvFileName),
		// 主密钥：优先 HARNESS_MASTER_KEY（外部注入的 32 字节 base64/hex），
		// 否则用数据目录里的 master.key（缺失时自动生成 0600）。
		MasterKey:     os.Getenv("HARNESS_MASTER_KEY"),
		MasterKeyFile: filepath.Join(dataDir, masterKeyFileName),
	}
}

func defaultConfig() AppConfig {
	dshPort := atoi(envOr("dsh_port", envOr("TARGET_PORT", "13080")))
	proxyEnabled := os.Getenv("proxy_mode") == "1"
	return AppConfig{
		DshPort:      dshPort,
		ProxyPort:    defaultProxyPort,
		ProxyEnabled: proxyEnabled,
		ProxyAddr:    envOr("proxy_addr", "http://127.0.0.1:7890"),
		// ProxyPortEnabled 留零值 false：设置页「端口访问」默认关闭。
		// npm 镜像源默认阿里云（见 server.go 的 npmMirror / npmRegistryDefault）。
		NpmRegistry: npmRegistryDefault,
		// 默认把该源注入 dsh（见 AppConfig.NpmEnvEnabled）：没有 .npmrc 的机器上
		// pnpm 默认直连 registry.npmjs.org，插件安装与 agent 执行的 npm 命令都会
		// 卡在网络上，而这台设备本来就要用镜像源装 dsh 与插件。
		NpmEnvEnabled: true,
		Password:      os.Getenv("password"),
		AuthTTLHours:  envOrInt("auth_ttl_hours", 4),
		// DshMemLimit 不在此写死：留 0 表示「未设置」，由 LoadConfig 按当前 node
		// 的实际堆上限补齐（见 detectNodeHeapLimitMB）。
		DshMemAuto: true,
	}
}

// envOrInt reads an integer env var, falling back to def if empty/invalid.
func envOrInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// defaultProxyPort 是反代 TCP 监听端口的默认值（设置页可改，见 AppConfig.ProxyPort）。
// 它刻意不再读 PROXY_PORT 环境变量：端口属于用户配置，随 config.json 持久化，
// 旧环境变量（以及旧默认 13079）不再生效。
const defaultProxyPort = 3079

// 用户可配置端口（反代端口 / dsh 端口）的取值范围：1025..65535。
// 下限 1025 是刻意的 —— 应用以自身 uid（非 root）运行，绑定 <1025 的特权端口需要
// CAP_NET_BIND_SERVICE，注定失败；上限 65535 是 TCP 端口上限。两个端口必须落在
// 同一范围内并彼此不同（相同会争抢同一个 TCP 端口），校验入口见 handleSaveSettings。
const (
	minListenPort = 1025
	maxListenPort = 65535
)

// validListenPort 校验端口是否落在可绑定的用户端口范围内（1025..65535）。
func validListenPort(p int) bool { return p >= minListenPort && p <= maxListenPort }

// normalizeProxyPort 把非法/空值归一化为默认端口。
func normalizeProxyPort(p int) int {
	if !validListenPort(p) {
		return defaultProxyPort
	}
	return p
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func envBool(s string) bool {
	switch s {
	case "", "false", "0", "no", "off":
		return false
	}
	return true
}

// --- node 堆上限探测（栈内存默认值 / 「自动设置」展示值） ---

// nodeHeapLimitProbe 打印 node 在没有任何 --max-old-space-size 覆盖时的堆上限（字节）。
// 等价于 `node -e "console.log(v8.getHeapStatistics().heap_size_limit)"`；
// 这里写 require('v8') 而不是裸的 v8 全局，兼容更老的 node（裸全局只在 REPL 与较新
// 版本的 -e 里存在）。
const nodeHeapLimitProbe = "console.log(require('v8').getHeapStatistics().heap_size_limit)"

var (
	nodeHeapMu       sync.Mutex
	nodeHeapCachedMB int
	nodeHeapCachedOK bool
)

// detectNodeHeapLimitMB 探测**托管** Node.js 的默认堆上限并折算为 MB（四舍五入）。
// 不再回退系统 PATH 里的 node：没有安装托管 Node.js 时直接返回 0，由调用方决定回退。
// 结果缓存一份（同一版本 node 的默认上限只取决于该 node 与可用内存），切换托管
// Node.js 版本时由 resetNodeHeapCache 清掉。探测失败（输出无法解析 / 超时）返回 0，
// 失败结果不缓存，留待下次重试。
func detectNodeHeapLimitMB() int {
	nodeHeapMu.Lock()
	if nodeHeapCachedOK {
		mb := nodeHeapCachedMB
		nodeHeapMu.Unlock()
		return mb
	}
	nodeHeapMu.Unlock()
	node := managedNodeBinFor(nil)
	if node == "" {
		return 0
	}
	mb := probeNodeHeapLimitMB(node)
	if mb > 0 {
		nodeHeapMu.Lock()
		nodeHeapCachedMB = mb
		nodeHeapCachedOK = true
		nodeHeapMu.Unlock()
	}
	return mb
}

// resetNodeHeapCache 清掉堆上限探测缓存（托管 Node.js 安装 / 切换后调用）。
func resetNodeHeapCache() {
	nodeHeapMu.Lock()
	nodeHeapCachedMB = 0
	nodeHeapCachedOK = false
	nodeHeapMu.Unlock()
}

// probeNodeHeapLimitMB 用指定的托管 node 可执行文件做探测，5 秒超时。
func probeNodeHeapLimitMB(nodePath string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodePath, "-e", nodeHeapLimitProbe)
	cmd.Env = withManagedLibEnv(os.Environ(), nil)
	out, err := cmd.Output()
	if err != nil {
		logWarn("[node] failed to probe default heap limit: %v", err)
		return 0
	}
	s := strings.TrimSpace(string(out))
	bytes, err := strconv.ParseInt(s, 10, 64)
	if err != nil || bytes <= 0 {
		logWarn("[node] failed to parse default heap limit: %q", s)
		return 0
	}
	return bytesToMB(bytes)
}

// bytesToMB 把字节数折算为 MB（四舍五入）。node 的 heap_size_limit 通常不是整数 MB
// （如 4344760320 B ≈ 4143.5 MB），取最接近的整数便于展示，也让「关闭自动设置」时
// 回填的值尽量贴近 node 默认。
func bytesToMB(b int64) int {
	const mb = 1 << 20
	return int((b + mb/2) / mb)
}

// defaultDshMemLimit 在内存限制未设置（cur <= 0）时返回探测到的 node 堆上限（MB）；
// 已设置则原样返回。探测不到（宿主机没有 node）时同样原样返回 0，语义是「交给 node
// 自己决定」，buildEnv 会因此不下发 NODE_OPTIONS。
func defaultDshMemLimit(cur int) int {
	if cur > 0 {
		return cur
	}
	if mb := detectNodeHeapLimitMB(); mb > 0 {
		return mb
	}
	return cur
}

// minDshMemLimitMB 是「手动设置」时 node 堆内存上限（dshMemLimit）的下限（MB）：
// 低于它整次保存被拒绝（handleSaveSettings），前端同阈值给红字提示并阻止提交
// （见 frontend/src/stores/settings.ts 的 MEM_LIMIT_MIN_MB）。这个量级下 dsh 起来
// 就会频繁 GC、随时 OOM。仅在「自动设置」（DshMemAuto）关闭时校验 —— 自动模式不
// 使用这个持久化值，它可能是历史遗留的小数值。
const minDshMemLimitMB = 500

// LoadConfig reads the JSON config file; falls back to defaults if missing.
func LoadConfig(renv *RuntimeEnv) AppConfig {
	def := defaultConfig()
	if c := loadJSONFile(renv.ConfigFile, &def); c != nil {
		return *c
	}
	// 没有配置文件（首次启动）：内存限制同样按当前 node 的堆上限补齐。
	def.DshMemLimit = defaultDshMemLimit(def.DshMemLimit)
	return def
}

func loadJSONFile(path string, def *AppConfig) *AppConfig {
	data, err := os.ReadFile(path)
	if err != nil {
		return def
	}
	// 先用默认值播种，再反序列化覆盖：文件里缺失的字段保留默认值。
	// 例如旧配置没有 dshMemAuto 时仍保持默认 true（由系统 node 自动分配内存）。
	v := *def
	if err := json.Unmarshal(data, &v); err != nil {
		// 解析失败不能静默：调用方会退回默认配置（密码来自环境变量、可能为空），
		// 用户看到的是「设置全没了」。至少让日志里有现场。
		logError("[config] failed to parse %s, falling back to defaults: %v", path, err)
		return def
	}
	// 旧配置文件中可能没有这些字段，回退到默认值
	if v.AuthTTLHours <= 0 {
		v.AuthTTLHours = 4
	}
	// 内存限制缺失/为 0（旧配置没有该字段）时，用 PATH 中 node 自身的堆上限兜底，
	// 不再写死 2048 —— 不同机器上的默认上限并不相同。
	v.DshMemLimit = defaultDshMemLimit(v.DshMemLimit)
	// 旧配置文件（反代端口还来自 PROXY_PORT 环境变量）没有 proxyPort 字段，
	// 回退到默认 3079 并随下次保存落盘。
	v.ProxyPort = normalizeProxyPort(v.ProxyPort)
	// npm 镜像源：字段缺失（旧配置）时保留默认的阿里云；存了未知值则回退默认并留一条
	// WARN（用户多半是手改过 config.json 或从旧版本降级）。
	if v.NpmRegistry == "" {
		v.NpmRegistry = npmRegistryDefault
	} else if !validNpmRegistry(v.NpmRegistry) {
		logWarn("[config] persisted npmRegistry %q is invalid, falling back to %s",
			v.NpmRegistry, npmRegistryDefault)
		v.NpmRegistry = npmRegistryDefault
	}
	// dsh 端口：只在**配置文件里显式写了非法值**时回退（历史上保存过 0/超范围的值会
	// 让 dsh 起不来、反代常驻等待页）。字段缺失时保留 def 的值 —— 平台可能通过
	// dsh_port/TARGET_PORT 环境变量播种它，不能在这里改写平台的决定。
	if !validListenPort(v.DshPort) {
		if hasJSONField(data, "dshPort") {
			logWarn("[config] persisted dshPort %d is out of range (%d-%d), falling back to %d",
				v.DshPort, minListenPort, maxListenPort, def.DshPort)
			v.DshPort = def.DshPort
		}
	}
	return &v
}

// hasJSONField 判断 JSON 对象里是否存在某个顶层字段（用于区分「显式写了 0」与
// 「字段缺失」—— 前者要归一化，后者要保留平台播种的值）。
func hasJSONField(data []byte, key string) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return false
	}
	_, ok := raw[key]
	return ok
}

// GetConfig returns a copy of the current config.
func GetConfig() AppConfig {
	cfgLock.RLock()
	defer cfgLock.RUnlock()
	return cfg
}

// SaveConfig persists the config to disk (atomic write) and updates memory.
// 注意：反代端口（ProxyPort）与「端口访问」开关（ProxyPortEnabled）由本配置保存，
// 但它们不是 dsh 自己绑定的端口 —— 值写完内存后需要调用方同步监听
// （见 admin.go 的 applyProxyListen）。
//
// 并发正确性（两个调用点：保存设置 / 切换 dsh 版本，彼此可能重叠）：
//   - 序列化必须在 cfgLock 内、针对**本次的 next** 完成，不能解锁后再读全局 cfg ——
//     否则 A 的请求可能把 B 的配置写盘（自己的改动静默丢失）；
//   - 临时文件必须唯一（os.CreateTemp），不能共用一个 <config>.tmp —— 否则两个保存
//     交错时，后一个 rename 会把前一个写到一半的字节改名成正式配置。
func SaveConfig(renv *RuntimeEnv, next *AppConfig, lockedPorts bool) error {
	cfgLock.Lock()
	if lockedPorts {
		// 只锁定 dsh 端口：dsh 运行中不可改（端口由 dsh 进程持有）；
		// 反代端口可随时改，保存后即时重绑。
		next.DshPort = cfg.DshPort
	}
	cfg = *next
	data, err := json.MarshalIndent(*next, "", "  ")
	cfgLock.Unlock()
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}

	dir := filepath.Dir(renv.ConfigFile)
	tmp, err := os.CreateTemp(dir, filepath.Base(renv.ConfigFile)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	// 失败路径上清掉临时文件，避免在配置目录里堆 .tmp（成功时已被 rename 走）。
	defer func() {
		if _, statErr := os.Stat(tmpName); statErr == nil {
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	// 先把内容刷到盘再 rename：否则断电/崩溃后可能拿到「文件在但内容为空」的
	// 配置（loadJSONFile 会解析失败并回落默认值，等于设置丢失）。
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, renv.ConfigFile)
}
