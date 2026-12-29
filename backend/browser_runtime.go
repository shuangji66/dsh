package main

// browser_runtime.go —— 内置浏览器运行时（可选，默认不安装）。
//
// 目录布局（都在 <数据目录>/runtime/browser 下）：
//
//	<root>/playwright/<playwright 版本>/node_modules/playwright/
//	<root>/playwright/<playwright 版本>/node_modules/playwright-core/
//	<root>/playwright/<playwright 版本>/browsers/chromium_headless_shell-<build>/
//	<root>/playwright/<playwright 版本>/runner.mjs
//	<root>/state.json
//
// 安装流程复用控制台自己的托管 Node + 托管 npm（只用设置页选中的镜像源）：
//  1. `npm install --prefix <stage> --registry=<所选源> playwright@<版本>`
//  2. 用 playwright CLI 安装 chromium-headless-shell（内核下载走 npmmirror 镜像 /
//     官方 CDN，按所选源决定），落进 <stage>/browsers；
//  3. 释放随二进制分发的 runner.mjs，跑一次真实 launch 自检（缺系统库要能说清原因）；
//  4. 原子切换版本目录并写 state.json。
//
// 内置 MCP 行 `mcp-server-harness-browser` 默认关闭，需用户在 MCP 页手动启用；
// 运行时默认未安装，需用户在运行时页安装。

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed browser_runner.mjs
var browserRunnerSource []byte

const (
	browserPlaywrightDefaultVersion = "1.66.1"
	browserKernelInstallName        = "chromium-headless-shell"
	browserKernelDirPrefix          = "chromium_headless_shell"
	browserKernelDefaultVersion     = "161.0.8219.4"
	browserKernelDefaultBuild       = "1260"
	browserRunnerName               = "runner.mjs"
	browserInstallTimeout           = 40 * time.Minute
	browserOfficialDownloadHost     = "https://cdn.playwright.dev"
	browserMirrorDownloadHost       = "https://cdn.npmmirror.com/binaries/playwright"
)

type browserRuntimeState struct {
	Version         string `json:"version,omitempty"`
	Latest          string `json:"latest,omitempty"`
	CheckError      string `json:"checkError,omitempty"`
	KernelVersion   string `json:"kernelVersion,omitempty"`
	KernelBuild     string `json:"kernelBuild,omitempty"`
	SelfTestOK      bool   `json:"selfTestOk,omitempty"`
	SelfTestProblem string `json:"selfTestProblem,omitempty"`
}

// BrowserRuntimeStatus 是运行时页内置浏览器卡片的快照。
type BrowserRuntimeStatus struct {
	Supported       bool            `json:"supported"`
	Installed       bool            `json:"installed"`
	Version         string          `json:"version"`
	KernelVersion   string          `json:"kernelVersion,omitempty"`
	KernelBuild     string          `json:"kernelBuild,omitempty"`
	Available       bool            `json:"available"`
	Problem         string          `json:"problem,omitempty"`
	SizeBytes       int64           `json:"sizeBytes,omitempty"`
	Latest          string          `json:"latest,omitempty"`
	UpdateAvailable bool            `json:"updateAvailable"`
	CheckError      string          `json:"checkError,omitempty"`
	Job             *NodeInstallJob `json:"job,omitempty"`
	Root            string          `json:"root,omitempty"`
}

type BrowserRuntimeManager struct {
	renv *RuntimeEnv

	mu     sync.Mutex
	job    *NodeInstallJob
	cancel context.CancelFunc
	done   chan struct{}
	seq    int64
	sizes  map[string]int64
}

func newBrowserRuntimeManager(renv *RuntimeEnv) *BrowserRuntimeManager {
	return &BrowserRuntimeManager{renv: renv, sizes: map[string]int64{}}
}

func (m *AdminMux) browserRuntime() *BrowserRuntimeManager {
	m.browserRTMu.Lock()
	defer m.browserRTMu.Unlock()
	if m.browserRT == nil {
		m.browserRT = newBrowserRuntimeManager(m.renv)
	}
	return m.browserRT
}

// --- 路径与状态 ---

func browserRootFor(renv *RuntimeEnv) string {
	return filepath.Join(runtimeRootFor(renv), "browser")
}

func browserPlaywrightBaseFor(renv *RuntimeEnv) string {
	return filepath.Join(browserRootFor(renv), "playwright")
}

func browserVersionDirFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(browserPlaywrightBaseFor(renv), version)
}

func browserBrowsersDirFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(browserVersionDirFor(renv, version), "browsers")
}

func browserRunnerPathFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(browserVersionDirFor(renv, version), browserRunnerName)
}

func browserStatePathFor(renv *RuntimeEnv) string {
	return filepath.Join(browserRootFor(renv), "state.json")
}

func browserRuntimeSupported() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	switch runtime.GOARCH {
	case "amd64", "arm64":
		return true
	}
	return false
}

func browserKernelInstalledAt(dir string) bool {
	entries, err := os.ReadDir(filepath.Join(dir, "browsers"))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), browserKernelDirPrefix+"-") {
			return true
		}
	}
	return false
}

func browserVersionInstalled(renv *RuntimeEnv, version string) bool {
	if !validVersionArg(version) {
		return false
	}
	dir := browserVersionDirFor(renv, version)
	return regularFile(filepath.Join(dir, "node_modules", "playwright", "package.json")) &&
		regularFile(browserRunnerPathFor(renv, version)) &&
		browserKernelInstalledAt(dir)
}

func browserInstalledVersions(renv *RuntimeEnv) []string {
	entries, err := os.ReadDir(browserPlaywrightBaseFor(renv))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || !validVersionArg(e.Name()) {
			continue
		}
		if browserVersionInstalled(renv, e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Slice(out, func(i, j int) bool { return compareVersion(out[i], out[j]) > 0 })
	return out
}

func readBrowserState(renv *RuntimeEnv) browserRuntimeState {
	var st browserRuntimeState
	if b, err := os.ReadFile(browserStatePathFor(renv)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func writeBrowserState(renv *RuntimeEnv, st browserRuntimeState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomicMode(browserStatePathFor(renv), data, 0o644)
}

// browserActiveVersionFor 返回当前生效的 playwright 版本：state.json 指向且确实装好，
// 否则取磁盘上最高的一版（覆盖 state 丢失/被外部删除的情况）。
func browserActiveVersionFor(renv *RuntimeEnv) string {
	st := readBrowserState(renv)
	if validVersionArg(st.Version) && browserVersionInstalled(renv, st.Version) {
		return st.Version
	}
	if vs := browserInstalledVersions(renv); len(vs) > 0 {
		return vs[0]
	}
	return ""
}

// browserKernelMeta 从已安装包的 playwright-core/browsers.json 读内核 build 与版本；
// 读不到时回退默认值。
func browserKernelMeta(versionDir string) (version, build string) {
	version, build = browserKernelDefaultVersion, browserKernelDefaultBuild
	raw, err := os.ReadFile(filepath.Join(versionDir, "node_modules", "playwright-core", "browsers.json"))
	if err != nil {
		return version, build
	}
	var meta struct {
		Browsers []struct {
			Name           string `json:"name"`
			Revision       string `json:"revision"`
			BrowserVersion string `json:"browserVersion"`
		} `json:"browsers"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return version, build
	}
	for _, b := range meta.Browsers {
		if b.Name != browserKernelInstallName {
			continue
		}
		if b.Revision != "" {
			build = b.Revision
		}
		if b.BrowserVersion != "" {
			version = b.BrowserVersion
		}
		break
	}
	return version, build
}

// --- 状态 / 检查更新 ---

func (m *BrowserRuntimeManager) Status() BrowserRuntimeStatus {
	active := browserActiveVersionFor(m.renv)
	disk := readBrowserState(m.renv)
	m.mu.Lock()
	var job *NodeInstallJob
	if m.job != nil {
		cp := *m.job
		job = &cp
	}
	cachedSize, hasSize := m.sizes[active]
	m.mu.Unlock()

	out := BrowserRuntimeStatus{
		Supported:  browserRuntimeSupported(),
		Installed:  active != "",
		Version:    active,
		Latest:     disk.Latest,
		CheckError: disk.CheckError,
		Job:        job,
		Root:       browserRootFor(m.renv),
	}
	if active != "" {
		kver, kbuild := browserKernelMeta(browserVersionDirFor(m.renv, active))
		out.KernelVersion = kver
		out.KernelBuild = kbuild
		// 只有 state 记录的是当前生效版本时，自检结论才可信。
		if disk.Version == active {
			out.Available = disk.SelfTestOK
			out.Problem = disk.SelfTestProblem
		}
		if !hasSize {
			cachedSize = dirSizeBytes(browserVersionDirFor(m.renv, active))
			m.mu.Lock()
			m.sizes[active] = cachedSize
			m.mu.Unlock()
		}
		out.SizeBytes = cachedSize
		out.UpdateAvailable = disk.Latest != "" && compareVersion(disk.Latest, active) > 0
	}
	return out
}

func (m *BrowserRuntimeManager) CheckLatest(ctx context.Context) error {
	mirror := selectedNpmMirror()
	client := &http.Client{Timeout: 15 * time.Second}
	versions, tags, err := fetchMirrorPackument(client, mirror.URL, "playwright")
	disk := readBrowserState(m.renv)
	if err != nil {
		disk.CheckError = err.Error()
		_ = writeBrowserState(m.renv, disk)
		return uiErr("err_browser_check_failed", "检查浏览器运行时更新失败：%s", "detail", err.Error())
	}
	latest := ""
	if v := strings.TrimSpace(tags["latest"]); validVersionArg(v) {
		latest = v
	} else {
		latest = newestVersion(versions)
	}
	if latest == "" {
		err = fmt.Errorf("no playwright version found on mirror")
		disk.CheckError = err.Error()
		_ = writeBrowserState(m.renv, disk)
		return uiErr("err_browser_check_failed", "检查浏览器运行时更新失败：%s", "detail", err.Error())
	}
	disk.Latest = latest
	disk.CheckError = ""
	_ = writeBrowserState(m.renv, disk)
	return nil
}

// --- 安装 / 更新 / 取消 / 删除 ---

func (m *BrowserRuntimeManager) Install() error { return m.startBrowserJob("install") }
func (m *BrowserRuntimeManager) Update() error  { return m.startBrowserJob("update") }

func (m *BrowserRuntimeManager) startBrowserJob(action string) error {
	if !browserRuntimeSupported() {
		return uiErr("err_browser_unsupported", "当前平台不支持内置浏览器运行时")
	}
	if managedNodeBinFor(m.renv) == "" || managedNpmCliFor(m.renv) == "" {
		return uiErr("err_browser_node_missing", "Node.js 运行时未安装，请先到「运行时」页面安装 Node.js")
	}
	m.mu.Lock()
	if m.job != nil && m.job.Running {
		v := m.job.Version
		m.mu.Unlock()
		return busyf("err_browser_busy", "已有浏览器运行时任务正在进行（%s）", "version", v)
	}
	m.mu.Unlock()

	active := browserActiveVersionFor(m.renv)
	version := browserPlaywrightDefaultVersion
	if action == "install" && active != "" {
		return uiErr("err_browser_already_installed", "内置浏览器运行时已安装")
	}
	if action == "update" {
		if active == "" {
			return uiErr("err_browser_missing", "内置浏览器运行时未安装")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := m.CheckLatest(ctx)
		cancel()
		if err != nil {
			return err
		}
		latest := readBrowserState(m.renv).Latest
		if latest == "" || compareVersion(latest, active) <= 0 {
			return uiErr("err_browser_no_update", "内置浏览器运行时已是最新版本")
		}
		version = latest
	}

	runCtx, runCancel := context.WithTimeout(context.Background(), browserInstallTimeout)
	done := make(chan struct{})
	m.mu.Lock()
	if m.job != nil && m.job.Running {
		m.mu.Unlock()
		runCancel()
		return busyf("err_browser_busy", "已有浏览器运行时任务正在进行（%s）", "version", version)
	}
	m.cancel = runCancel
	m.done = done
	m.seq++
	seq := m.seq
	job := &NodeInstallJob{Version: version, Action: action, Phase: "installing", Running: true, Seq: seq}
	setMsgFields(&job.Message, &job.MessageRef, "msg_browser_preparing", "正在准备浏览器运行时")
	m.job = job
	m.mu.Unlock()

	go func() {
		defer close(done)
		err := m.doInstall(runCtx, version)
		// 先读 ctx 状态再 cancel：成功收尾后调用 runCancel 会让 runCtx.Err() 变成
		// context.Canceled，把一次成功的安装误标成「已取消安装」。
		ctxErr := runCtx.Err()
		runCancel()
		m.mu.Lock()
		m.cancel = nil
		j := m.job
		switch {
		case j == nil:
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctxErr != nil:
			j.Running = false
			j.Phase = ""
			j.Cancelled = true
			setErrFields(&j.Error, &j.ErrorRef, nil)
			setMsgFields(&j.Message, &j.MessageRef, "", "")
			logInfo("[browser] install cancelled by user (version %s)", version)
		case err != nil:
			j.Running = false
			j.Phase = "error"
			setErrFields(&j.Error, &j.ErrorRef, err)
			setMsgFields(&j.Message, &j.MessageRef, "", "")
			logWarn("[browser] install %s failed: %v", version, err)
		default:
			j.Running = false
			j.Phase = "done"
			setErrFields(&j.Error, &j.ErrorRef, nil)
			setMsgFields(&j.Message, &j.MessageRef, "msg_browser_done", "内置浏览器运行时 %s 安装完成", "version", version)
			logInfo("[browser] runtime %s installed", version)
		}
		m.mu.Unlock()
	}()
	return nil
}

func (m *BrowserRuntimeManager) Cancel() bool {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	if done != nil {
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			logWarn("[browser] install cancel cleanup is still running")
		}
	}
	return true
}

func (m *BrowserRuntimeManager) Delete() error {
	m.mu.Lock()
	running := m.job != nil && m.job.Running
	runVer := ""
	if running && m.job != nil {
		runVer = m.job.Version
	}
	m.mu.Unlock()
	if running {
		return busyf("err_browser_busy", "已有浏览器运行时任务正在进行（%s）", "version", runVer)
	}
	if browserActiveVersionFor(m.renv) == "" && !dirExists(browserPlaywrightBaseFor(m.renv)) {
		return uiErr("err_browser_missing", "内置浏览器运行时未安装")
	}
	if err := os.RemoveAll(browserPlaywrightBaseFor(m.renv)); err != nil {
		return uiErr("err_browser_delete_failed", "删除浏览器运行时失败：%s", "detail", err.Error())
	}
	if err := os.Remove(browserStatePathFor(m.renv)); err != nil && !os.IsNotExist(err) {
		return uiErr("err_browser_delete_failed", "删除浏览器运行时失败：%s", "detail", err.Error())
	}
	m.mu.Lock()
	m.sizes = map[string]int64{}
	m.mu.Unlock()
	logInfo("[browser] runtime removed from %s", browserRootFor(m.renv))
	return nil
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// --- 安装实现 ---

func browserDownloadHost() string {
	if selectedNpmMirror().Slug == "npmjs" {
		return browserOfficialDownloadHost
	}
	return browserMirrorDownloadHost
}

func browserNpmEnv(renv *RuntimeEnv) []string {
	env := os.Environ()
	path := os.Getenv("PATH")
	if renv != nil && renv.Path != "" {
		path = renv.Path
	}
	env = setEnv(env, "PATH", withManagedRuntimePath(renv, path))
	env = setEnv(env, "npm_config_cache", runtimeNpmCacheDir(renv))
	env = setEnv(env, "npm_config_audit", "false")
	env = setEnv(env, "npm_config_fund", "false")
	env = setEnv(env, "npm_config_update_notifier", "false")
	env = setEnv(env, "PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD", "1")
	return env
}

func browserPlaywrightEnv(renv *RuntimeEnv, dir string) []string {
	env := os.Environ()
	path := os.Getenv("PATH")
	if renv != nil && renv.Path != "" {
		path = renv.Path
	}
	env = setEnv(env, "PATH", withManagedRuntimePath(renv, path))
	env = setEnv(env, "PLAYWRIGHT_BROWSERS_PATH", filepath.Join(dir, "browsers"))
	env = setEnv(env, "PLAYWRIGHT_DOWNLOAD_HOST", browserDownloadHost())
	env = setEnv(env, "PLAYWRIGHT_DOWNLOAD_CONNECTION_TIMEOUT", "120000")
	home := filepath.Join(dir, "home")
	tmp := filepath.Join(dir, "tmp")
	_ = os.MkdirAll(home, 0o755)
	_ = os.MkdirAll(tmp, 0o755)
	env = setEnv(env, "HOME", home)
	env = setEnv(env, "TMPDIR", tmp)
	return env
}

func (m *BrowserRuntimeManager) setJobPhase(phase, code, zh string, kv ...string) {
	m.mu.Lock()
	if m.job != nil {
		m.job.Phase = phase
		setMsgFields(&m.job.Message, &m.job.MessageRef, code, zh, kv...)
	}
	m.mu.Unlock()
}

func browserTailOutput(out []byte, err error) string {
	text := strings.TrimSpace(string(out))
	lines := strings.Split(text, "\n")
	var picked []string
	for i := len(lines) - 1; i >= 0 && len(picked) < 3; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			picked = append([]string{line}, picked...)
		}
	}
	detail := strings.Join(picked, " | ")
	if detail == "" && err != nil {
		detail = err.Error()
	}
	if len([]rune(detail)) > 400 {
		r := []rune(detail)
		detail = string(r[:400]) + "…"
	}
	return detail
}

func (m *BrowserRuntimeManager) doInstall(ctx context.Context, version string) error {
	nodeBin := managedNodeBinFor(m.renv)
	npmCli := managedNpmCliFor(m.renv)
	if nodeBin == "" || npmCli == "" {
		return uiErr("err_browser_node_missing", "Node.js 运行时未安装，请先到「运行时」页面安装 Node.js")
	}
	base := browserPlaywrightBaseFor(m.renv)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", err.Error())
	}
	stage := filepath.Join(base, fmt.Sprintf(".stage-%d", time.Now().UnixNano()))
	if err := os.RemoveAll(stage); err != nil {
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", err.Error())
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", err.Error())
	}
	defer os.RemoveAll(stage)

	m.setJobPhase("installing", "msg_browser_installing", "正在安装 Playwright %s", "version", version)
	mirror := selectedNpmMirror()
	args := []string{
		npmCli, "install", "--prefix", stage,
		"--no-audit", "--no-fund", "--no-save",
		"--registry=" + mirror.URL,
		"playwright@" + version,
	}
	cmd := exec.CommandContext(ctx, nodeBin, args...)
	cmd.Env = browserNpmEnv(m.renv)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		detail := browserTailOutput(out, err)
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", detail)
	}
	cli := filepath.Join(stage, "node_modules", "playwright", "cli.js")
	if !regularFile(cli) {
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", "playwright cli.js not found")
	}

	m.setJobPhase("downloading", "msg_browser_downloading", "正在下载 Chromium 无头内核")
	installCmd := exec.CommandContext(ctx, nodeBin, cli, "install", browserKernelInstallName)
	installCmd.Dir = stage
	installCmd.Env = browserPlaywrightEnv(m.renv, stage)
	if out, err := installCmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		detail := browserTailOutput(out, err)
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", detail)
	}

	if err := os.WriteFile(filepath.Join(stage, browserRunnerName), browserRunnerSource, 0o644); err != nil {
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", err.Error())
	}

	m.setJobPhase("verifying", "msg_browser_verifying", "正在自检浏览器内核")
	ok, problem := m.selfTest(ctx, stage)

	kver, kbuild := browserKernelMeta(stage)
	final := browserVersionDirFor(m.renv, version)
	backup := ""
	if _, err := os.Stat(final); err == nil {
		backup = fmt.Sprintf("%s.old-%d", final, time.Now().UnixNano())
		if err := os.Rename(final, backup); err != nil {
			return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", err.Error())
		}
	}
	rollback := func() {
		if backup != "" {
			_ = os.RemoveAll(final)
			_ = os.Rename(backup, final)
		}
	}
	if err := os.Rename(stage, final); err != nil {
		rollback()
		return uiErr("err_browser_install_failed", "安装浏览器运行时失败：%s", "detail", err.Error())
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	m.pruneBrowserVersions(version)

	st := readBrowserState(m.renv)
	st.Version = version
	if st.Latest == "" || compareVersion(version, st.Latest) >= 0 {
		st.Latest = version
	}
	st.CheckError = ""
	st.KernelVersion = kver
	st.KernelBuild = kbuild
	st.SelfTestOK = ok
	st.SelfTestProblem = problem
	if err := writeBrowserState(m.renv, st); err != nil {
		logWarn("[browser] failed to write state: %v", err)
	}
	m.mu.Lock()
	m.sizes = map[string]int64{}
	m.mu.Unlock()
	return nil
}

func (m *BrowserRuntimeManager) selfTest(ctx context.Context, dir string) (bool, string) {
	node := managedNodeBinFor(m.renv)
	if node == "" {
		return false, "Node.js runtime is not installed"
	}
	script := `const pw=require('playwright');pw.chromium.launch({headless:true,args:['--no-sandbox','--disable-dev-shm-usage']}).then(async b=>{try{const c=await b.newContext();const p=await c.newPage();await p.goto('about:blank')}finally{await b.close().catch(()=>{})};process.exit(0)}).catch(e=>{console.error(String(e&&e.message||e));process.exit(1)})`
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, node, "-e", script)
	cmd.Dir = dir
	cmd.Env = browserPlaywrightEnv(m.renv, dir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return true, ""
	}
	return false, summarizeBrowserSelfTest(string(out))
}

func summarizeBrowserSelfTest(raw string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	var picked []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "not found") || strings.Contains(line, "NSS_") ||
			strings.Contains(line, "missing dependencies") || strings.Contains(line, "Failed to launch") ||
			strings.Contains(line, "error while loading shared libraries") {
			picked = append(picked, line)
		}
	}
	if len(picked) == 0 {
		for _, line := range lines {
			if line = strings.TrimSpace(line); line != "" {
				picked = append(picked, line)
				break
			}
		}
	}
	if len(picked) == 0 {
		return "启动失败（超时或没有输出）"
	}
	detail := strings.Join(picked, "；")
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "…"
	}
	return detail
}

func (m *BrowserRuntimeManager) pruneBrowserVersions(keep string) {
	entries, err := os.ReadDir(browserPlaywrightBaseFor(m.renv))
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == keep {
			continue
		}
		_ = os.RemoveAll(filepath.Join(browserPlaywrightBaseFor(m.renv), e.Name()))
	}
}

// --- 供 mcp-browser 子进程复用 ---

// browserRuntimeEnv 是驱动进程 / 自检需要的环境：指向该版本的内核目录与可写 HOME/TMP。
func browserRuntimeEnv(renv *RuntimeEnv, version string) []string {
	dir := browserVersionDirFor(renv, version)
	env := browserPlaywrightEnv(renv, dir)
	env = setEnv(env, "PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD", "1")
	workRoot := ""
	if renv != nil {
		workRoot = strings.TrimSpace(renv.Home)
	}
	if workRoot == "" {
		if wd, err := os.Getwd(); err == nil {
			workRoot = wd
		}
	}
	if workRoot != "" {
		env = setEnv(env, "HARNESS_BROWSER_WORK_ROOT", workRoot)
	}
	return env
}

// browserRunnerCommand 返回启动驱动进程所需的 node 路径、参数与环境。
func browserRunnerCommand(renv *RuntimeEnv) (string, []string, []string, error) {
	version := browserActiveVersionFor(renv)
	if version == "" {
		return "", nil, nil, errBrowserRuntimeNotInstalled
	}
	node := managedNodeBinFor(renv)
	if node == "" {
		if p, err := exec.LookPath("node"); err == nil {
			node = p
		} else {
			return "", nil, nil, uiErr("err_browser_node_missing", "Node.js 运行时未安装，请先到「运行时」页面安装 Node.js")
		}
	}
	return node, []string{browserRunnerPathFor(renv, version)}, browserRuntimeEnv(renv, version), nil
}

var errBrowserRuntimeNotInstalled = errors.New("browser runtime is not installed")
