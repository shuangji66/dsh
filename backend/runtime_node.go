package main

// runtime_node.go —— 托管 Node.js 运行时（控制台运行 dsh 的唯一 node 来源）。
//
// ## 为什么托管
//
// 控制台依赖的 node 过去来自平台 PATH（应用商店的 nodejs_v24）：平台卸载/升级
// node 应用之后 dsh 直接起不来，而「跑的是哪个版本」也说不清。这里按与
// claudecode-webui 同一条口径托管一份 Node.js：
//
//	<数据目录>/runtime/node/<版本>/        官方 tarball 解出来的 node + npm
//	<数据目录>/runtime/pnpm/<pnpm 版本>/   用托管 npm 安装的 pnpm（插件安装/校正要用）
//	<数据目录>/runtime/bin/pnpm            指向 pnpm 的稳定软链（放进 PATH）
//
// **绝不回退系统 PATH 里的 node**：所有控制台发起的 node/npm/pnpm/dsh 调用都用这里
// 的绝对路径；没装托管 Node.js 时 dsh 不启动、npm 安装直接报错，绝不偷偷用系统 node。
// 系统 PATH 只作为 bash/sh/git 等基础工具的后备目录追加在最后（平台可能不下发 PATH，
// 见 withSystemPathFallback）——托管 Node.js 的 bin 永远排在最前面。
//
// ## 版本线
//
// 只装 26.x（dsh 的 engines 要求 `^24.22.3 || >=26.13.1`，26.x 满足）。在线更新只在
// 26.x 线内挑最新补丁；下载源跟随设置页选中的 npm 镜像源对应的 nodejs 归档镜像
// （与 nodejs.org/dist 逐字节一致），下载后按同目录 SHASUMS256.txt 校验 SHA-256，解包后先跑 `node --version`
// 与 npm 自检，全部通过才原子换入版本目录并切换生效版本。
//
// 官方 Node.js 26 动态链接 libatomic.so.1，而 x86 最小系统常没装 libatomic1；随二进制
// 分发的库释放到 `<数据目录>/runtime/lib` 并前置进 LD_LIBRARY_PATH，见 runtime_lib.go。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// nodeMirrorBase 仅用于单测覆盖下载根（指向 httptest 服务器）；空串表示跟随设置页
// 选中的 npm 镜像源（见 nodeDownloadBase）。
var nodeMirrorBase string

// nodeDownloadBase 返回 Node.js 归档的下载根：与设置页选中的 npm 镜像源同一个云商
// （npmMirror.NodeDist），**不固定阿里云、也不自动换源**。
func nodeDownloadBase() string {
	if b := strings.TrimRight(strings.TrimSpace(nodeMirrorBase), "/"); b != "" {
		return b
	}
	if b := strings.TrimRight(strings.TrimSpace(selectedNpmMirror().NodeDist), "/"); b != "" {
		return b
	}
	// 单测里临时替换 npmMirrors 且未填 NodeDist 时退回官方归档根。
	return "https://nodejs.org/dist"
}

const (
	// nodeSeries 是允许安装/更新的 Node.js 主版本线（26.x）。
	nodeSeries = "26"
	// pnpmVersion 是随 Node.js 一起安装的 pnpm 版本（与平台此前 corepack 解析出的
	// 11.23.0 对齐；dsh 的 profile 锁文件由该版本生成）。
	pnpmVersion = "11.23.0"
	// nodeMaxArchiveBytes 是 Node.js 归档的体积上限（压缩包约 30~60 MB）。
	nodeMaxArchiveBytes int64 = 256 << 20
	// nodeMaxIndexBytes / nodeMaxChecksumBytes 是元数据响应上限。
	nodeMaxIndexBytes    int64 = 8 << 20
	nodeMaxChecksumBytes int64 = 2 << 20
	// nodeCheckTimeout 是查询版本目录/摘要的单次请求上限。
	nodeCheckTimeout = 15 * time.Second
)

// --- 路径与安装判定（全局唯一口径，DshManager / ServerManager / terminal 共用） ---

// runtimeRootFor 返回托管运行时根目录：<数据目录>/runtime。
func runtimeRootFor(renv *RuntimeEnv) string {
	dir := ""
	if renv != nil && renv.DataDir != "" {
		dir = renv.DataDir
	} else {
		dir = dataDirFromEnv()
	}
	return filepath.Join(dir, "runtime")
}

// nodeRuntimeRootFor 返回托管 Node.js 版本根目录。
func nodeRuntimeRootFor(renv *RuntimeEnv) string {
	return filepath.Join(runtimeRootFor(renv), "node")
}

// nodeVersionDirFor 返回某个 Node.js 版本的安装目录。
func nodeVersionDirFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(nodeRuntimeRootFor(renv), version)
}

// nodeBinFor 返回某个 Node.js 版本的 node 可执行文件路径。
func nodeBinFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(nodeVersionDirFor(renv, version), "bin", "node")
}

// nodeNpmCliFor 返回某个 Node.js 版本自带 npm 的 CLI 入口。
//
// 不能用 `<版本>/bin/npm` 直接 exec：它是指向 npm-cli.js 的符号链接、带
// `#!/usr/bin/env node`，会去 PATH 找 node（而控制台不保证 PATH 里有托管 node）。
// 一律用「托管 node + npm-cli.js」显式执行。
func nodeNpmCliFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(nodeVersionDirFor(renv, version), "lib", "node_modules", "npm", "bin", "npm-cli.js")
}

// pnpmVersionDirFor 返回 pnpm 的安装目录。
func pnpmVersionDirFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(runtimeRootFor(renv), "pnpm", version)
}

// pnpmCliFor 返回 pnpm 的 CLI 入口（node 直接执行它）。
//
// 必须指向 `bin/pnpm.mjs`（package.json 的 bin 声明）：npm 安装时只给声明的 bin
// 目标加可执行位；`bin/pnpm.cjs` 只是兼容 shim、没有可执行位，把它放进 PATH 后
// dsh plugin-manager 直接 spawn `pnpm` 会因 EACCES 失败（exit status 1）。
func pnpmCliFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(pnpmVersionDirFor(renv, version), "node_modules", "pnpm", "bin", "pnpm.mjs")
}

// runtimeBinDirFor 返回放稳定命令软链（pnpm）的目录，会被前置进 PATH。
func runtimeBinDirFor(renv *RuntimeEnv) string {
	return filepath.Join(runtimeRootFor(renv), "bin")
}

// pnpmShimFor 返回 pnpm 稳定入口路径（<runtime>/bin/pnpm）。
func pnpmShimFor(renv *RuntimeEnv) string {
	return filepath.Join(runtimeBinDirFor(renv), "pnpm")
}

// regularFile 报告 path 是否为普通文件（跟随符号链接）。
func regularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// validNodeVersion 判断 v 是否为本控制台允许的三段数字版本且位于 26.x 线。
func validNodeVersion(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return parts[0] == nodeSeries
}

// nodeArchName 把 GOARCH 映射成 Node.js 官方 tarball 的架构名。
func nodeArchName() (string, error) {
	switch runtime.GOARCH {
	case "amd64":
		return "x64", nil
	case "arm64":
		return "arm64", nil
	}
	return "", fmt.Errorf("node runtime has no build for %s", runtime.GOARCH)
}

// nodeRuntimeSupported 报告当前平台是否支持托管 Node.js（目前只支持 Linux）。
func nodeRuntimeSupported() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := nodeArchName()
	return err == nil
}

// nodeVersionInstalled 报告某个版本的托管 Node.js 是否就位（node 与自带 npm 都在）。
func nodeVersionInstalled(renv *RuntimeEnv, version string) bool {
	if !validNodeVersion(version) {
		return false
	}
	return regularFile(nodeBinFor(renv, version)) &&
		regularFile(filepath.Join(nodeVersionDirFor(renv, version), "bin", "npm")) &&
		regularFile(nodeNpmCliFor(renv, version))
}

// selectedNodeVersionFor 返回当前生效的托管 Node.js 版本：
//   - 配置里的版本确实装着 → 用它；
//   - 配置为空/指向已删除目录、但磁盘上还有已装版本 → 取版本号最高的一版
//     （启动时 reconcileNodeRuntime 会把这份选择写回配置；这里同时覆盖运行期配置
//     被其它保存动作覆盖掉的场景，避免已装好的运行时被误判成「未安装」）。
func selectedNodeVersionFor(renv *RuntimeEnv) string {
	v := strings.TrimSpace(GetConfig().NodeVersion)
	if validNodeVersion(v) && nodeVersionInstalled(renv, v) {
		return v
	}
	if versions := installedNodeVersions(renv); len(versions) > 0 {
		return versions[0]
	}
	return ""
}

// managedNodeBinFor 返回当前生效的托管 node 可执行文件路径；未安装时返回空串。
//
// **没有系统 PATH 回退**：调用方必须把空串当作「Node.js 运行时未安装」处理。
func managedNodeBinFor(renv *RuntimeEnv) string {
	v := selectedNodeVersionFor(renv)
	if v == "" {
		return ""
	}
	return nodeBinFor(renv, v)
}

// managedNodeBinDirFor 返回当前生效托管 node 的 bin 目录；未安装时返回空串。
func managedNodeBinDirFor(renv *RuntimeEnv) string {
	v := selectedNodeVersionFor(renv)
	if v == "" {
		return ""
	}
	return filepath.Join(nodeVersionDirFor(renv, v), "bin")
}

// managedNpmCliFor 返回当前生效托管 node 自带 npm 的 CLI 入口；未安装时返回空串。
func managedNpmCliFor(renv *RuntimeEnv) string {
	v := selectedNodeVersionFor(renv)
	if v == "" {
		return ""
	}
	return nodeNpmCliFor(renv, v)
}

// pnpmInstalledFor 报告指定版本的 pnpm 是否就位。
func pnpmInstalledFor(renv *RuntimeEnv, version string) bool {
	return regularFile(pnpmCliFor(renv, version))
}

// managedPnpmCliFor 返回当前可用的 pnpm CLI 入口；node 或 pnpm 缺失时返回空串。
func managedPnpmCliFor(renv *RuntimeEnv) string {
	if managedNodeBinFor(renv) == "" {
		return ""
	}
	if !pnpmInstalledFor(renv, pnpmVersion) {
		return ""
	}
	return pnpmCliFor(renv, pnpmVersion)
}

// systemFallbackPath 是平台没有下发 PATH（或 PATH 缺基础目录）时兜底的基础命令目录。
//
// 只用来让 bash/sh/git/env 等系统工具可用；托管 Node.js 的 bin 永远排在它前面，
// 因此不会回退到系统 PATH 里的 node/npm。
const systemFallbackPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// withSystemPathFallback 在 base 缺少 /usr/bin 与 /bin 时追加标准系统目录；
// base 为空（平台未设置 PATH）时直接返回标准目录。
func withSystemPathFallback(base string) string {
	if base == "" {
		return systemFallbackPath
	}
	for _, p := range strings.Split(base, ":") {
		if p == "/usr/bin" || p == "/bin" {
			return base
		}
	}
	return base + ":" + systemFallbackPath
}

// runtimePathDirsFor 返回要前置进 dsh/终端 PATH 的托管运行时目录（按优先级）。
//
// 顺序有意义：托管 node 的 bin 必须排在平台 PATH 之前，否则 `node`/`npm` 会解析到
// 系统那份；`runtime/bin`（pnpm 稳定入口）紧随其后；最后是已安装的可选托管运行时
// （gh / glab / python）。没装托管 Node.js 且没有可选工具时返回 nil（调用方另需在
// 启动 dsh 前直接拒绝）。
func runtimePathDirsFor(renv *RuntimeEnv) []string {
	var dirs []string
	if selectedNodeVersionFor(renv) != "" {
		dirs = append(dirs, managedNodeBinDirFor(renv))
		if pnpmInstalledFor(renv, pnpmVersion) {
			dirs = append(dirs, runtimeBinDirFor(renv))
		}
	}
	// 可选托管运行时（gh / glab / python）装好后同样前置进 PATH。
	for _, tool := range optionalToolsOrder {
		if dir := toolBinDirFor(renv, tool); dir != "" {
			dirs = append(dirs, dir)
		}
	}
	// 自定义运行时只暴露 custom/bin 一个目录（只含声明过的命令软链），排在托管
	// 运行时之后、平台 PATH 之前。控制台启动时会先建好该目录，因此 dsh/终端启动时
	// PATH 里已经有它，之后 runtime_register 注册的新命令无需重启 dsh 就能解析到；
	// 目录不存在（测试或异常）时不写入一条悬空路径。
	if dir := customRuntimeBinDirFor(renv); filepath.IsAbs(dir) {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// withManagedRuntimePath 把托管运行时目录前置到 base PATH 前面。
func withManagedRuntimePath(renv *RuntimeEnv, base string) string {
	base = withSystemPathFallback(base)
	dirs := runtimePathDirsFor(renv)
	if len(dirs) == 0 {
		return base
	}
	return strings.Join(append(dirs, base), ":")
}

// --- 配置里的生效版本 ---

// saveActiveNodeVersion 把生效的托管 Node.js 版本写进配置。
func saveActiveNodeVersion(renv *RuntimeEnv, version string) error {
	cfg := GetConfig()
	cfg.NodeVersion = version
	if renv != nil && renv.ConfigFile != "" {
		if err := SaveConfig(renv, &cfg, true); err != nil {
			return err
		}
	} else {
		initConfig(&cfg)
	}
	resetNodeHeapCache()
	return nil
}

// syncPnpmShim 原子更新 <runtime>/bin/pnpm 软链，指向当前 pnpm 的 CLI 入口。
//
// 终端/新会话 PATH 里只放这一个稳定路径：pnpm 升级或重装时只改软链，已打开的
// 终端会话也能立刻用上（PATH 本身不随版本变化）。
func syncPnpmShim(renv *RuntimeEnv) error {
	if !pnpmInstalledFor(renv, pnpmVersion) {
		return nil
	}
	// 兜底补可执行位：shim 软链指向 pnpm.mjs，没有可执行位时 spawn 会 EACCES。
	_ = os.Chmod(pnpmCliFor(renv, pnpmVersion), 0o755)
	dir := runtimeBinDirFor(renv)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	shim := pnpmShimFor(renv)
	// 相对软链：<runtime>/bin/pnpm -> ../pnpm/<版本>/node_modules/pnpm/bin/pnpm.mjs
	target := filepath.Join("..", "pnpm", pnpmVersion, "node_modules", "pnpm", "bin", "pnpm.mjs")
	tmp := shim + ".tmp"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, shim); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// reconcileNodeRuntime 在控制台启动时对齐托管 Node.js 的生效版本与 pnpm 软链：
//   - 配置里的版本缺失/目录被外部删掉时，从磁盘上已装的 26.x 版本里挑最高的一版生效；
//   - 补建 pnpm 稳定软链。
func reconcileNodeRuntime(renv *RuntimeEnv) {
	versions := installedNodeVersions(renv)
	if len(versions) > 0 && selectedNodeVersionFor(renv) == "" {
		cfg := GetConfig()
		cfg.NodeVersion = versions[0]
		if renv != nil && renv.ConfigFile != "" {
			if err := SaveConfig(renv, &cfg, true); err != nil {
				logWarn("[node] failed to persist reconciled Node.js version: %v", err)
			}
		} else {
			initConfig(&cfg)
		}
	}
	if err := syncPnpmShim(renv); err != nil {
		logWarn("[node] failed to sync pnpm shim: %v", err)
	}
}

// installedNodeVersions 扫描托管目录，返回磁盘上可用的 26.x 版本（版本号降序）。
func installedNodeVersions(renv *RuntimeEnv) []string {
	entries, err := os.ReadDir(nodeRuntimeRootFor(renv))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || !validNodeVersion(e.Name()) {
			continue
		}
		if nodeVersionInstalled(renv, e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Slice(out, func(i, j int) bool { return compareVersion(out[i], out[j]) > 0 })
	return out
}

// --- 状态与安装任务 ---

// NodeVersionEntry 是运行时页「已安装版本」列表里的一行。
type NodeVersionEntry struct {
	Version   string `json:"version"`
	Active    bool   `json:"active"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
}

// NodeInstallJob 是一次 Node.js 安装/更新的进度与结果。
type NodeInstallJob struct {
	Version string `json:"version,omitempty"`
	// Action：install / update（仅用于文案区分）。
	Action string `json:"action,omitempty"`
	// Phase：downloading / verifying / extracting / installing-pnpm / done / error。
	Phase   string `json:"phase,omitempty"`
	Message string `json:"message,omitempty"`
	// MessageRef / ErrorRef 是界面文案引用（code + 参数，见 uimsg.go）。
	MessageRef *uiMsg `json:"messageRef,omitempty"`
	Error      string `json:"error,omitempty"`
	ErrorRef   *uiMsg `json:"errorRef,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"`
	Running    bool   `json:"running,omitempty"`
	Progress   int64  `json:"progress,omitempty"`
	Total      int64  `json:"total,omitempty"`
	Seq        int64  `json:"seq,omitempty"`
}

// NodeRuntimeStatus 是运行时页的 Node.js 快照。
type NodeRuntimeStatus struct {
	Supported bool               `json:"supported"`
	Required  bool               `json:"required"`
	Series    string             `json:"series"`
	Installed bool               `json:"installed"`
	Version   string             `json:"version"`
	Path      string             `json:"path"`
	NpmPath   string             `json:"npmPath"`
	SizeBytes int64              `json:"sizeBytes,omitempty"`
	Versions  []NodeVersionEntry `json:"versions"`
	Latest    string             `json:"latest,omitempty"`
	// UpdateAvailable 表示最新 26.x 比当前生效版本新。
	UpdateAvailable bool            `json:"updateAvailable"`
	CheckedAt       time.Time       `json:"checkedAt,omitempty"`
	CheckError      string          `json:"checkError,omitempty"`
	CheckErrorRef   *uiMsg          `json:"checkErrorRef,omitempty"`
	Job             *NodeInstallJob `json:"job,omitempty"`
	PnpmVersion     string          `json:"pnpmVersion"`
	PnpmInstalled   bool            `json:"pnpmInstalled"`
}

// nodeInstallPnpmFn 安装 pnpm 的实现（变量形式便于单测注入假安装）。
var nodeInstallPnpmFn = func(m *NodeRuntimeManager, ctx context.Context, nodeBin, npmCli string) error {
	return m.installPnpm(ctx, nodeBin, npmCli)
}

// NodeRuntimeManager 管理托管 Node.js 的安装、更新、取消、删除与在线检查。
type NodeRuntimeManager struct {
	renv *RuntimeEnv

	mu        sync.Mutex
	job       *NodeInstallJob
	cancel    context.CancelFunc
	done      chan struct{}
	seq       int64
	latest    string
	checkedAt time.Time
	// sizes 缓存各版本目录占用，避免状态轮询反复遍历目录树。
	sizes map[string]int64
}

func newNodeRuntimeManager(renv *RuntimeEnv) *NodeRuntimeManager {
	return &NodeRuntimeManager{renv: renv, sizes: map[string]int64{}}
}

// Status 组装当前 Node.js 运行时快照（纯读盘 + 读内存，不联网）。
func (m *NodeRuntimeManager) Status() NodeRuntimeStatus {
	m.mu.Lock()
	latest, checkedAt := m.latest, m.checkedAt
	var job *NodeInstallJob
	if m.job != nil {
		cp := *m.job
		job = &cp
	}
	sizes := make(map[string]int64, len(m.sizes))
	for k, v := range m.sizes {
		sizes[k] = v
	}
	m.mu.Unlock()

	versions := installedNodeVersions(m.renv)
	active := selectedNodeVersionFor(m.renv)
	list := make([]NodeVersionEntry, 0, len(versions))
	var activeSize int64
	for _, v := range versions {
		size, ok := sizes[v]
		if !ok {
			size = dirSizeBytes(nodeVersionDirFor(m.renv, v))
			m.mu.Lock()
			if m.sizes == nil {
				m.sizes = map[string]int64{}
			}
			m.sizes[v] = size
			m.mu.Unlock()
		}
		if active != "" && v == active {
			activeSize = size
		}
		list = append(list, NodeVersionEntry{Version: v, Active: active != "" && v == active, SizeBytes: size})
	}
	st := NodeRuntimeStatus{
		Supported:       nodeRuntimeSupported(),
		Required:        true,
		Series:          nodeSeries,
		Installed:       active != "",
		Version:         active,
		Versions:        list,
		Latest:          latest,
		CheckedAt:       checkedAt,
		Job:             job,
		PnpmVersion:     pnpmVersion,
		PnpmInstalled:   pnpmInstalledFor(m.renv, pnpmVersion),
		UpdateAvailable: active != "" && latest != "" && compareVersion(latest, active) > 0,
	}
	if active != "" {
		st.Path = nodeBinFor(m.renv, active)
		st.NpmPath = filepath.Join(nodeVersionDirFor(m.renv, active), "bin", "npm")
		st.SizeBytes = activeSize
	}
	return st
}

// CheckLatest 从镜像源查询 26.x 线最新版本并写入缓存。
func (m *NodeRuntimeManager) CheckLatest(ctx context.Context) error {
	if !nodeRuntimeSupported() {
		return uiErr("err_node_unsupported", "Managed Node.js runtime is not supported on this platform")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, nodeCheckTimeout)
		defer cancel()
	}
	latest, err := fetchLatestNode26(ctx)
	m.mu.Lock()
	m.checkedAt = time.Now()
	if err == nil {
		m.latest = latest
	}
	m.mu.Unlock()
	if err != nil {
		logWarn("[node] check latest version failed: %v", err)
		return uiErr("err_node_check_failed", "Failed to fetch Node.js version list: %s", "detail", err.Error())
	}
	return nil
}

// fetchLatestNode26 读取镜像源的 index.json，挑出 26.x 线里最高的可用版本。
func fetchLatestNode26(ctx context.Context) (string, error) {
	arch, err := nodeArchName()
	if err != nil {
		return "", err
	}
	body, err := fetchBytesLimited(ctx, nodeDownloadBase()+"/index.json", nodeMaxIndexBytes)
	if err != nil {
		return "", fmt.Errorf("read node index: %w", err)
	}
	var entries []struct {
		Version string   `json:"version"`
		Files   []string `json:"files"`
	}
	if err := json.Unmarshal(body, &entries); err != nil {
		return "", fmt.Errorf("parse node index: %w", err)
	}
	linuxFile := "linux-" + arch
	best := ""
	for _, e := range entries {
		v := strings.TrimPrefix(strings.TrimSpace(e.Version), "v")
		if !validNodeVersion(v) {
			continue
		}
		if len(e.Files) > 0 {
			has := false
			for _, f := range e.Files {
				if f == linuxFile {
					has = true
					break
				}
			}
			if !has {
				continue
			}
		}
		if best == "" || compareVersion(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		return "", fmt.Errorf("mirror has no usable Node.js %s.x build for linux-%s", nodeSeries, arch)
	}
	return best, nil
}

// fetchBytesLimited 发起一次 GET 并限制响应体积（元数据用）。
func fetchBytesLimited(ctx context.Context, u string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "harness-console")
	client := &http.Client{Timeout: nodeCheckTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s returned HTTP %d", u, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("response exceeds %d bytes: %s", max, u)
	}
	return b, nil
}

// parseChecksumFor 从 `hash  filename` 行里取目标文件的 SHA-256。
func parseChecksumFor(text, filename string) (string, error) {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		if name != filename {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			return "", fmt.Errorf("checksum length invalid for %s", filename)
		}
		for _, r := range sum {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				return "", fmt.Errorf("checksum is not hex for %s", filename)
			}
		}
		return sum, nil
	}
	return "", fmt.Errorf("checksum file has no entry for %s", filename)
}

// Install 安装最新 26.x（仅在尚未安装时允许）。
func (m *NodeRuntimeManager) Install() error { return m.start("install") }

// Update 把当前生效版本更新到最新 26.x（安装新版本后自动切换生效）。
func (m *NodeRuntimeManager) Update() error { return m.start("update") }

func (m *NodeRuntimeManager) start(action string) error {
	if !nodeRuntimeSupported() {
		return uiErr("err_node_unsupported", "Managed Node.js runtime is not supported on this platform")
	}
	m.mu.Lock()
	if m.job != nil && m.job.Running {
		v := m.job.Version
		m.mu.Unlock()
		return busyf("err_node_install_running", "A Node.js install is already running (%s)", "version", v)
	}
	m.mu.Unlock()

	active := selectedNodeVersionFor(m.renv)
	if action == "install" && active != "" {
		return uiErr("err_node_already_installed", "Node.js %s is already installed", "version", active)
	}
	if action == "update" && active == "" {
		return uiErr("err_node_runtime_missing", "Node.js runtime is not installed")
	}

	// 解析最新版本（同步查一次 index.json；页面上的「检查更新」也会走同一份逻辑）。
	ctx, cancel := context.WithTimeout(context.Background(), nodeCheckTimeout)
	latest, err := fetchLatestNode26(ctx)
	cancel()
	m.mu.Lock()
	m.checkedAt = time.Now()
	if err != nil {
		m.mu.Unlock()
		logWarn("[node] resolve latest version failed: %v", err)
		return uiErr("err_node_check_failed", "Failed to fetch Node.js version list: %s", "detail", err.Error())
	}
	m.latest = latest
	if action == "update" && compareVersion(latest, active) <= 0 {
		m.mu.Unlock()
		return uiErr("err_node_no_update", "Node.js is already up to date (%s)", "version", active)
	}
	if m.job != nil && m.job.Running {
		v := m.job.Version
		m.mu.Unlock()
		return busyf("err_node_install_running", "A Node.js install is already running (%s)", "version", v)
	}
	runCtx, runCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.cancel = runCancel
	m.done = done
	m.seq++
	seq := m.seq
	job := &NodeInstallJob{Version: latest, Action: action, Phase: "downloading", Running: true, Seq: seq}
	setMsgFields(&job.Message, &job.MessageRef, "msg_node_downloading", "正在下载 Node.js %s", "version", latest)
	m.job = job
	m.mu.Unlock()

	go func() {
		defer close(done)
		err := m.doInstall(runCtx, latest, action)
		m.mu.Lock()
		st := m.job
		m.cancel = nil
		switch {
		case st == nil:
		case errors.Is(err, context.Canceled) || runCtx.Err() != nil:
			st.Running = false
			st.Phase = ""
			st.Cancelled = true
			st.Progress = 0
			st.Total = 0
			setErrFields(&st.Error, &st.ErrorRef, nil)
			setMsgFields(&st.Message, &st.MessageRef, "", "")
		case err != nil:
			st.Running = false
			st.Phase = "error"
			setErrFields(&st.Error, &st.ErrorRef, err)
		default:
			st.Running = false
			st.Phase = "done"
			if action == "update" {
				setMsgFields(&st.Message, &st.MessageRef, "msg_node_update_done", "Node.js %s 更新完成", "version", latest)
			} else {
				setMsgFields(&st.Message, &st.MessageRef, "msg_node_install_done", "Node.js %s 安装完成", "version", latest)
			}
		}
		m.mu.Unlock()
	}()
	return nil
}

// Cancel 取消正在进行的 Node.js 安装/更新（清理临时文件，不留下半成品）。
func (m *NodeRuntimeManager) Cancel() bool {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	ver := ""
	if m.job != nil {
		ver = m.job.Version
	}
	m.mu.Unlock()
	if cancel == nil {
		return false
	}
	logInfo("[node] install cancelled by user (version %s)", ver)
	cancel()
	if done != nil {
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			logWarn("[node] install cancel cleanup is still running")
		}
	}
	return true
}

// Delete 删除一个非生效版本的托管 Node.js 目录。
func (m *NodeRuntimeManager) Delete(version string) error {
	if !validNodeVersion(version) {
		return uiErr("err_node_version_invalid", "Invalid Node.js version: %s", "version", version)
	}
	m.mu.Lock()
	running := m.job != nil && m.job.Running
	m.mu.Unlock()
	if running {
		return busyf("err_node_install_running", "A Node.js install is already running (%s)", "version", version)
	}
	if active := selectedNodeVersionFor(m.renv); active == version {
		return uiErr("err_node_delete_active", "Node.js %s is the active version and cannot be deleted", "version", version)
	}
	dir := nodeVersionDirFor(m.renv, version)
	if !nodeVersionInstalled(m.renv, version) && !fileExists(dir) {
		return uiErr("err_node_not_installed_version", "Node.js %s is not installed", "version", version)
	}
	if err := os.RemoveAll(dir); err != nil {
		return uiErr("err_node_delete_failed", "Failed to delete Node.js %s: %s", "version", version, "detail", err.Error())
	}
	m.mu.Lock()
	delete(m.sizes, version)
	m.mu.Unlock()
	logInfo("[node] version %s removed from %s", version, dir)
	return nil
}

// updateJob 在锁内就地修改当前任务状态。
func (m *NodeRuntimeManager) updateJob(f func(*NodeInstallJob)) {
	m.mu.Lock()
	if m.job != nil {
		f(m.job)
	}
	m.mu.Unlock()
}

func (m *NodeRuntimeManager) setJobPhase(phase, code, zh string, kv ...string) {
	m.updateJob(func(j *NodeInstallJob) {
		j.Phase = phase
		j.Progress = 0
		j.Total = 0
		setMsgFields(&j.Message, &j.MessageRef, code, zh, kv...)
	})
}

// doInstall 是实际安装流程：取摘要 → 下载校验 → 解包 → 自检 → 安装 pnpm →
// 原子换入版本目录 → 切换生效版本。
func (m *NodeRuntimeManager) doInstall(ctx context.Context, version, action string) error {
	if !validNodeVersion(version) {
		return uiErr("err_node_version_invalid", "Invalid Node.js version: %s", "version", version)
	}
	// 先释放随二进制分发的 libatomic：下面用解包出来的 node 跑自检，缺这个库
	// （x86 最小系统常见）会直接导致自检失败（见 runtime_lib.go）。
	if err := ensureManagedRuntimeLibs(m.renv); err != nil {
		return uiErr("err_node_install_failed", "Failed to install Node.js %s: %s", "version", version, "detail", err.Error())
	}
	// 目标版本已在磁盘上（例如上一次安装成功但切换配置失败）：直接切换生效。
	if nodeVersionInstalled(m.renv, version) {
		if !pnpmInstalledFor(m.renv, pnpmVersion) {
			m.setJobPhase("installing-pnpm", "msg_node_installing_pnpm", "正在安装 pnpm %s", "version", pnpmVersion)
			if err := nodeInstallPnpmFn(m, ctx, nodeBinFor(m.renv, version), nodeNpmCliFor(m.renv, version)); err != nil {
				return err
			}
		}
		if err := syncPnpmShim(m.renv); err != nil {
			return uiErr("err_node_pnpm_failed", "Failed to install pnpm: %s", "detail", err.Error())
		}
		if err := saveActiveNodeVersion(m.renv, version); err != nil {
			return uiErr("err_node_save_config", "Failed to save Node.js version config: %s", "detail", err.Error())
		}
		logInfo("[node] activated existing Node.js %s", version)
		return nil
	}

	arch, err := nodeArchName()
	if err != nil {
		return uiErr("err_node_unsupported", "Managed Node.js runtime is not supported on this platform")
	}
	filename := fmt.Sprintf("node-v%s-linux-%s.tar.gz", version, arch)
	mirrorBase := nodeDownloadBase()
	archiveURL := fmt.Sprintf("%s/v%s/%s", mirrorBase, version, filename)

	// 1. 摘要：同目录 SHASUMS256.txt（与归档同一镜像）。
	checksumURL := fmt.Sprintf("%s/v%s/SHASUMS256.txt", mirrorBase, version)
	sumBody, err := fetchBytesLimited(ctx, checksumURL, nodeMaxChecksumBytes)
	if err != nil {
		return uiErr("err_node_checksum_fetch", "Failed to fetch Node.js %s checksum: %s", "version", version, "detail", err.Error())
	}
	wantSum, err := parseChecksumFor(string(sumBody), filename)
	if err != nil {
		return uiErr("err_node_checksum_fetch", "Failed to read Node.js %s checksum: %s", "version", version, "detail", err.Error())
	}

	root := runtimeRootFor(m.renv)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", err.Error())
	}
	archive := filepath.Join(root, ".tmp-node-"+version+".tar.gz")
	defer os.Remove(archive)

	// 2. 下载 + 流式校验。
	m.setJobPhase("downloading", "msg_node_downloading", "正在下载 Node.js %s", "version", version)
	if err := m.downloadNodeArchive(ctx, archiveURL, version, archive, wantSum); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	// 3. 解包（剥掉顶层目录）。
	m.setJobPhase("extracting", "msg_node_extracting", "正在解压 Node.js %s", "version", version)
	base := nodeRuntimeRootFor(m.renv)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return uiErr("err_node_extract_failed", "Failed to extract Node.js archive: %s", "detail", err.Error())
	}
	stage := filepath.Join(base, ".tmp-"+version)
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return uiErr("err_node_extract_failed", "Failed to extract Node.js archive: %s", "detail", err.Error())
	}
	if err := extractTarGzStrip(archive, stage); err != nil {
		return uiErr("err_node_extract_failed", "Failed to extract Node.js archive: %s", "detail", err.Error())
	}
	if !regularFile(filepath.Join(stage, "bin", "node")) || !regularFile(filepath.Join(stage, "bin", "npm")) ||
		!regularFile(filepath.Join(stage, "lib", "node_modules", "npm", "bin", "npm-cli.js")) {
		return uiErr("err_node_verify_failed", "Node.js verification failed: %s", "detail", "extracted archive is missing node/npm")
	}

	// 4. 自检：用解包出来的 node 显式跑 npm-cli.js（不走 PATH）。
	m.setJobPhase("verifying", "msg_node_verifying", "正在校验 Node.js %s", "version", version)
	stageNode := filepath.Join(stage, "bin", "node")
	stageNpmCli := filepath.Join(stage, "lib", "node_modules", "npm", "bin", "npm-cli.js")
	vctx, vcancel := context.WithTimeout(ctx, 30*time.Second)
	vcmd := exec.CommandContext(vctx, stageNode, "--version")
	vcmd.Env = withManagedLibEnv(os.Environ(), m.renv)
	out, err := vcmd.CombinedOutput()
	vcancel()
	if err != nil {
		if lib := missingSharedLibraryName(string(out)); lib != "" {
			return uiErr("err_node_missing_system_lib", "Node.js 运行时缺少系统依赖库 %s，请在主机安装该运行库后重试", "lib", lib)
		}
		return uiErr("err_node_verify_failed", "Node.js verification failed: %s", "detail", strings.TrimSpace(string(out))+": "+err.Error())
	}
	if got := strings.TrimSpace(string(out)); got != "v"+version {
		return uiErr("err_node_verify_failed", "Node.js verification failed: %s", "detail", "unexpected version "+got)
	}
	nctx, ncancel := context.WithTimeout(ctx, 60*time.Second)
	ncmd := exec.CommandContext(nctx, stageNode, stageNpmCli, "--version")
	ncmd.Env = withManagedLibEnv(os.Environ(), m.renv)
	out, err = ncmd.CombinedOutput()
	ncancel()
	if err != nil {
		return uiErr("err_node_verify_failed", "Node.js verification failed: %s", "detail", "npm self-check failed: "+strings.TrimSpace(string(out)))
	}

	// 5. 安装 pnpm（若尚未安装）：用托管 npm 装进 <runtime>/pnpm/<版本>。
	if !pnpmInstalledFor(m.renv, pnpmVersion) {
		m.setJobPhase("installing-pnpm", "msg_node_installing_pnpm", "正在安装 pnpm %s", "version", pnpmVersion)
		if err := nodeInstallPnpmFn(m, ctx, stageNode, stageNpmCli); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}

	// 6. 原子换入版本目录（旧目录存在时先备份，失败可还原）。
	if err := swapDirReplacing(stage, nodeVersionDirFor(m.renv, version)); err != nil {
		return uiErr("err_node_install_failed", "Failed to install Node.js %s: %s", "version", version, "detail", err.Error())
	}
	if err := syncPnpmShim(m.renv); err != nil {
		return uiErr("err_node_pnpm_failed", "Failed to install pnpm: %s", "detail", err.Error())
	}
	// 7. 切换生效版本。
	if err := saveActiveNodeVersion(m.renv, version); err != nil {
		return uiErr("err_node_save_config", "Failed to save Node.js version config: %s", "detail", err.Error())
	}
	m.mu.Lock()
	m.sizes[version] = dirSizeBytes(nodeVersionDirFor(m.renv, version))
	m.mu.Unlock()
	logInfo("[node] installed Node.js %s (%s)", version, action)
	return nil
}

// downloadNodeArchive 下载归档到 dst 并校验 SHA-256，同时更新任务进度。
func (m *NodeRuntimeManager) downloadNodeArchive(ctx context.Context, url, version, dst, wantSum string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", err.Error())
	}
	req.Header.Set("User-Agent", "harness-console")
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	if resp.ContentLength > nodeMaxArchiveBytes {
		return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", "archive too large")
	}
	f, err := os.Create(dst)
	if err != nil {
		return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", err.Error())
	}
	defer f.Close()
	m.updateJob(func(j *NodeInstallJob) {
		j.Total = resp.ContentLength
		j.Progress = 0
	})
	h := sha256.New()
	buf := make([]byte, 64*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if written+int64(n) > nodeMaxArchiveBytes {
				return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", "archive too large")
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", werr.Error())
			}
			h.Write(buf[:n])
			written += int64(n)
			m.updateJob(func(j *NodeInstallJob) { j.Progress = written })
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", rerr.Error())
		}
	}
	if err := f.Sync(); err != nil {
		return uiErr("err_node_download_failed", "Failed to download Node.js %s: %s", "version", version, "detail", err.Error())
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, wantSum) {
		return uiErr("err_node_checksum", "Node.js archive checksum mismatch (expected %s, got %s)", "want", wantSum, "got", got)
	}
	return nil
}

// installPnpm 用托管 npm 把钉死版本的 pnpm 装进 <runtime>/pnpm/<版本>。
func (m *NodeRuntimeManager) installPnpm(ctx context.Context, nodeBin, npmCli string) error {
	dir := pnpmVersionDirFor(m.renv, pnpmVersion)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return uiErr("err_node_pnpm_failed", "Failed to install pnpm: %s", "detail", err.Error())
	}
	args := []string{
		npmCli, "install", "--prefix", dir,
		"pnpm@" + pnpmVersion,
		"--registry=" + selectedNpmMirror().URL,
		"--fetch-timeout=5000", "--fetch-retries=0",
		"--save-exact", "--no-audit", "--no-fund", "--no-update-notifier",
		"--ignore-scripts", "--no-package-lock", "--loglevel=error",
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(pctx, nodeBin, args...)
	cmd.Env = os.Environ()
	cmd.Env = withManagedLibEnv(cmd.Env, m.renv)
	cmd.Env = setEnv(cmd.Env, "PATH", filepath.Dir(nodeBin)+":"+withSystemPathFallback(os.Getenv("PATH")))
	cmd.Env = setEnv(cmd.Env, "npm_config_cache", runtimeNpmCacheDir(m.renv))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return uiErr("err_node_pnpm_failed", "Failed to install pnpm: %s", "detail", tailLines(string(out), 3)+" "+err.Error())
	}
	if !pnpmInstalledFor(m.renv, pnpmVersion) {
		return uiErr("err_node_pnpm_failed", "Failed to install pnpm: %s", "detail", "pnpm entry not found after install")
	}
	// npm 会给声明的 bin 目标加可执行位；这里再显式兜底一次（部分文件系统/拷贝会丢位）。
	_ = os.Chmod(pnpmCliFor(m.renv, pnpmVersion), 0o755)
	return nil
}

// swapDirReplacing 把 stage 目录原子换入 target；target 已存在时先挪到备份目录，
// 任一步失败都尽量还原旧目录（更新失败不能把还能用的旧版本弄丢）。
func swapDirReplacing(stage, target string) error {
	backup := target + ".old"
	_ = os.RemoveAll(backup)
	movedOld := false
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			return err
		}
		movedOld = true
	}
	if err := os.Rename(stage, target); err != nil {
		if movedOld {
			_ = os.Rename(backup, target)
		}
		return err
	}
	if movedOld {
		_ = os.RemoveAll(backup)
	}
	return nil
}

// dirSizeBytes 统计目录占用（符号链接只算链接本身，不跟随）。
func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}

// runtimeNpmCacheDir 返回控制台安装 dsh 版本 / pnpm 时共用的 npm 缓存目录
// （与 ServerManager.npmCacheDir 同一位置：<数据目录>/npm-cache）。
func runtimeNpmCacheDir(renv *RuntimeEnv) string {
	return npmCacheDirFor(renv)
}
