package main

// runtime_tools.go —— 可选托管运行时：gh / glab / python。
//
// 与 Node.js 托管（runtime_node.go）同一套约定：
//   - 装在 <数据目录>/runtime/<tool>/ 下，按版本校验 SHA-256 后再落盘；
//   - 不进必选提示（可选安装），但装好后同样前置进 dsh 与终端的 PATH；
//   - 不回退系统 PATH 里的同名命令；
//   - gh / glab 下载自官方发布源（GitHub Releases / GitLab Package Registry），
//     python 下载自 npmmirror 的 python-build-standalone（3.14.x）。
//
// 目录布局：
//
//	<数据目录>/runtime/gh/bin/gh              gh 二进制（更新时原子替换）
//	<数据目录>/runtime/gh/config/             GH_CONFIG_DIR（登录态，卸载保留）
//	<数据目录>/runtime/glab/bin/glab          glab 二进制
//	<数据目录>/runtime/glab/config/           GLAB_CONFIG_DIR（登录态，卸载保留）
//	<数据目录>/runtime/python/versions/<版本>/  CPython 3.14.x（含 pip）
//	<数据目录>/runtime/python/current         → versions/<生效版本> 的稳定软链
//	<数据目录>/runtime/<tool>/state.json      生效版本 / 最近检查结果

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	toolGH     = "gh"
	toolGlab   = "glab"
	toolPython = "python"

	// pythonSeries 是允许安装/更新的 CPython 版本线。
	pythonSeries = "3.14"
)

// 下载源（变量形式便于单测指向 httptest 服务器）。
var (
	ghLatestURL    = "https://github.com/cli/cli/releases/latest"
	ghReleaseBase  = "https://github.com/cli/cli/releases/download"
	glabLatestURLs = []string{
		"https://gitlab.com/gitlab-org/cli/-/releases/permalink/latest",
		"https://gitlab.com/api/v4/projects/gitlab-org%2Fcli/releases/permalink/latest",
	}
	glabPackageBase = "https://gitlab.com/api/v4/projects/gitlab-org%2Fcli/packages/generic/glab"
	pythonBuildBase = "https://registry.npmmirror.com/-/binary/python-build-standalone"
)

// optionalToolsOrder 是运行时页可选运行时的展示顺序。
var optionalToolsOrder = []string{toolGH, toolGlab, toolPython}

func validOptionalTool(tool string) bool {
	return tool == toolGH || tool == toolGlab || tool == toolPython
}

// toolDisplayName 是错误/日志里使用的工具名（ASCII，界面文案由前端按 code 翻译）。
func toolDisplayName(tool string) string {
	switch tool {
	case toolGH:
		return "gh"
	case toolGlab:
		return "glab"
	case toolPython:
		return "Python"
	}
	return tool
}

// optionalToolArch 返回目标工具在当前架构下的命名。
func optionalToolArch(tool string) (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("managed %s is not supported on %s", tool, runtime.GOOS)
	}
	switch tool {
	case toolGH, toolGlab:
		switch runtime.GOARCH {
		case "amd64":
			return "amd64", nil
		case "arm64":
			return "arm64", nil
		}
	case toolPython:
		switch runtime.GOARCH {
		case "amd64":
			return "x86_64", nil
		case "arm64":
			return "aarch64", nil
		}
	}
	return "", fmt.Errorf("managed %s has no build for %s/%s", tool, runtime.GOOS, runtime.GOARCH)
}

func optionalToolSupported(tool string) bool {
	if !validOptionalTool(tool) {
		return false
	}
	_, err := optionalToolArch(tool)
	return err == nil
}

// --- 路径 ---

func toolRootFor(renv *RuntimeEnv, tool string) string {
	return filepath.Join(runtimeRootFor(renv), tool)
}

func toolStatePathFor(renv *RuntimeEnv, tool string) string {
	return filepath.Join(toolRootFor(renv, tool), "state.json")
}

func toolBinaryFor(renv *RuntimeEnv, tool string) string {
	return filepath.Join(toolRootFor(renv, tool), "bin", tool)
}

func toolConfigDirFor(renv *RuntimeEnv, tool string) string {
	if tool != toolGH && tool != toolGlab {
		return ""
	}
	return filepath.Join(toolRootFor(renv, tool), "config")
}

func pythonVersionsDirFor(renv *RuntimeEnv) string {
	return filepath.Join(toolRootFor(renv, toolPython), "versions")
}

func pythonVersionDirFor(renv *RuntimeEnv, version string) string {
	return filepath.Join(pythonVersionsDirFor(renv), version)
}

func pythonCurrentLinkFor(renv *RuntimeEnv) string {
	return filepath.Join(toolRootFor(renv, toolPython), "current")
}

func pythonBinDirFor(renv *RuntimeEnv) string {
	return filepath.Join(pythonCurrentLinkFor(renv), "bin")
}

func pythonBinFor(renv *RuntimeEnv) string {
	return filepath.Join(pythonBinDirFor(renv), "python3")
}

// optionalToolState 是 <runtime>/<tool>/state.json 的内容。
type optionalToolState struct {
	Version string `json:"version,omitempty"`
	Latest  string `json:"latest,omitempty"`
}

func readToolState(renv *RuntimeEnv, tool string) optionalToolState {
	var st optionalToolState
	if b, err := os.ReadFile(toolStatePathFor(renv, tool)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func writeToolState(renv *RuntimeEnv, tool string, st optionalToolState) error {
	dir := toolRootFor(renv, tool)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "state.json.*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		if _, statErr := os.Stat(name); statErr == nil {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, toolStatePathFor(renv, tool))
}

// activeToolVersionFor 返回某工具当前生效版本；未安装或文件缺失时返回空串。
func activeToolVersionFor(renv *RuntimeEnv, tool string) string {
	st := readToolState(renv, tool)
	if !validVersionArg(st.Version) {
		return ""
	}
	if tool == toolPython {
		if regularFile(pythonBinFor(renv)) {
			return st.Version
		}
		return ""
	}
	if regularFile(toolBinaryFor(renv, tool)) {
		return st.Version
	}
	return ""
}

// toolBinDirFor 返回要前置进 PATH 的托管工具目录；未安装时返回空串。
func toolBinDirFor(renv *RuntimeEnv, tool string) string {
	if activeToolVersionFor(renv, tool) == "" {
		return ""
	}
	if tool == toolPython {
		return pythonBinDirFor(renv)
	}
	return filepath.Join(toolRootFor(renv, tool), "bin")
}

// --- 状态与任务 ---

// OptionalToolStatus 是运行时页里一个可选托管工具的快照。
type OptionalToolStatus struct {
	Tool            string          `json:"tool"`
	Supported       bool            `json:"supported"`
	Required        bool            `json:"required"`
	Installed       bool            `json:"installed"`
	Version         string          `json:"version"`
	SizeBytes       int64           `json:"sizeBytes,omitempty"`
	Latest          string          `json:"latest,omitempty"`
	UpdateAvailable bool            `json:"updateAvailable"`
	CheckError      string          `json:"checkError,omitempty"`
	CheckErrorRef   *uiMsg          `json:"checkErrorRef,omitempty"`
	Job             *NodeInstallJob `json:"job,omitempty"`
}

type optionalToolRuntimeState struct {
	job    *NodeInstallJob
	cancel context.CancelFunc
	done   chan struct{}
	seq    int64
}

// OptionalRuntimeManager 管理 gh / glab / python 三个可选运行时。
type OptionalRuntimeManager struct {
	renv *RuntimeEnv

	mu     sync.Mutex
	states map[string]*optionalToolRuntimeState
	sizes  map[string]int64
}

func newOptionalRuntimeManager(renv *RuntimeEnv) *OptionalRuntimeManager {
	return &OptionalRuntimeManager{
		renv:   renv,
		states: map[string]*optionalToolRuntimeState{},
		sizes:  map[string]int64{},
	}
}

func (m *OptionalRuntimeManager) stateLocked(tool string) *optionalToolRuntimeState {
	st := m.states[tool]
	if st == nil {
		st = &optionalToolRuntimeState{}
		m.states[tool] = st
	}
	return st
}

// Statuses 返回三个可选工具的当前快照（顺序固定）。
func (m *OptionalRuntimeManager) Statuses() []OptionalToolStatus {
	out := make([]OptionalToolStatus, 0, len(optionalToolsOrder))
	for _, tool := range optionalToolsOrder {
		out = append(out, m.Status(tool))
	}
	return out
}

// Status 返回单个工具的快照（纯读盘 + 读内存，不联网）。
func (m *OptionalRuntimeManager) Status(tool string) OptionalToolStatus {
	active := activeToolVersionFor(m.renv, tool)
	disk := readToolState(m.renv, tool)
	m.mu.Lock()
	st := m.states[tool]
	var job *NodeInstallJob
	if st != nil && st.job != nil {
		cp := *st.job
		job = &cp
	}
	cachedSize, hasSize := m.sizes[tool+"@"+active]
	m.mu.Unlock()

	out := OptionalToolStatus{
		Tool:      tool,
		Supported: optionalToolSupported(tool),
		Required:  false,
		Installed: active != "",
		Version:   active,
		Latest:    disk.Latest,
		Job:       job,
	}
	if active != "" {
		if !hasSize {
			cachedSize = m.computeToolSize(tool, active)
			m.mu.Lock()
			m.sizes[tool+"@"+active] = cachedSize
			m.mu.Unlock()
		}
		out.SizeBytes = cachedSize
	}
	// 检查错误只属于「那一次检查」的响应（见 CheckAll / runtime_tools_api.go），
	// 不落盘、也不在状态快照里回放：进入运行时页时不应看到上次检查残留的红字。
	out.UpdateAvailable = active != "" && disk.Latest != "" && compareVersion(disk.Latest, active) > 0
	return out
}

func (m *OptionalRuntimeManager) computeToolSize(tool, version string) int64 {
	if tool == toolPython {
		return dirSizeBytes(pythonVersionDirFor(m.renv, version))
	}
	if fi, err := os.Stat(toolBinaryFor(m.renv, tool)); err == nil {
		return fi.Size()
	}
	return 0
}

// --- gh / glab 登录状态 ---

// ToolAuthStatus 是 gh / glab 的登录状态快照。
type ToolAuthStatus struct {
	Tool      string `json:"tool"`
	Installed bool   `json:"installed"`
	LoggedIn  bool   `json:"loggedIn"`
	Host      string `json:"host,omitempty"`
	Account   string `json:"account,omitempty"`
	Error     string `json:"error,omitempty"`
}

var toolAuthLoggedInRe = regexp.MustCompile(`(?i)Logged in to\s+(\S+)\s+(?:account|as)\s+([^\s(]+)`)

// AuthStatuses 返回 gh 与 glab 的登录状态（只读探测，不修改配置）。
func (m *OptionalRuntimeManager) AuthStatuses() []ToolAuthStatus {
	out := make([]ToolAuthStatus, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		out[0] = m.AuthStatus(toolGH)
	}()
	go func() {
		defer wg.Done()
		out[1] = m.AuthStatus(toolGlab)
	}()
	wg.Wait()
	return out
}

// toolAuthBinaryFor 返回已安装的 gh/glab 二进制路径；未安装时返回空串。
func (m *OptionalRuntimeManager) toolAuthBinaryFor(tool string) string {
	if tool != toolGH && tool != toolGlab {
		return ""
	}
	if activeToolVersionFor(m.renv, tool) == "" {
		return ""
	}
	bin := toolBinaryFor(m.renv, tool)
	if !regularFile(bin) {
		return ""
	}
	return bin
}

// toolAuthEnv 构造 gh/glab 登录相关命令的环境：隔离配置目录、禁用颜色、补系统 PATH
// 兜底，并在设置页开启「代理dsh」时注入代理变量（与下载链路同一口径）。
func (m *OptionalRuntimeManager) toolAuthEnv(tool string) []string {
	env := os.Environ()
	env = setEnv(env, "PATH", withSystemPathFallback(os.Getenv("PATH")))
	env = setEnv(env, "NO_COLOR", "1")
	if tool == toolGH {
		env = setEnv(env, "GH_CONFIG_DIR", toolConfigDirFor(m.renv, toolGH))
	} else {
		env = setEnv(env, "GLAB_CONFIG_DIR", toolConfigDirFor(m.renv, toolGlab))
	}
	if cfg := GetConfig(); cfg.ProxyEnabled && strings.TrimSpace(cfg.ProxyAddr) != "" {
		addr := strings.TrimSpace(cfg.ProxyAddr)
		for _, key := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"} {
			env = setEnv(env, key, addr)
		}
	}
	return env
}

// AuthStatus 执行托管二进制的 `auth status` 并解析登录账号。
func (m *OptionalRuntimeManager) AuthStatus(tool string) ToolAuthStatus {
	out := ToolAuthStatus{Tool: tool}
	if tool != toolGH && tool != toolGlab {
		return out
	}
	bin := m.toolAuthBinaryFor(tool)
	if bin == "" {
		return out
	}
	out.Installed = true
	text, err := m.authStatusOutput(tool, bin)
	if mt := toolAuthLoggedInRe.FindStringSubmatch(text); len(mt) == 3 {
		out.LoggedIn = true
		out.Host = mt[1]
		out.Account = mt[2]
		return out
	}
	if err == nil {
		// 命令成功退出但没有匹配到标准行：仍按「已登录」处理（账号名未知）。
		out.LoggedIn = true
		return out
	}
	if errors.Is(err, context.DeadlineExceeded) {
		out.Error = "auth status timed out"
		return out
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		out.Error = err.Error()
	}
	return out
}

// authStatusOutput 运行 `auth status` 并返回原始输出（未登录时退出码非 0 属正常）。
func (m *OptionalRuntimeManager) authStatusOutput(tool, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	args := []string{"auth", "status"}
	if tool == toolGH {
		// 状态探测只读：禁止 gh 借机刷新 OAuth 令牌（超时被杀时可能丢掉凭据）。
		args = append(args, "--no-refresh")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = m.toolAuthEnv(tool)
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(output), context.DeadlineExceeded
	}
	return string(output), err
}

// defaultToolHost 返回 gh / glab 的默认主机名。
func defaultToolHost(tool string) string {
	if tool == toolGH {
		return "github.com"
	}
	return "gitlab.com"
}

// normalizeToolHost 校验并归一化登录主机名（空值回落到默认主机）。
func normalizeToolHost(tool, host string) (string, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return defaultToolHost(tool), nil
	}
	bad := len(host) > 253
	if !bad {
		for _, r := range host {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == ':' {
				continue
			}
			bad = true
			break
		}
	}
	if bad {
		return "", uiErr("err_tool_host_invalid", "Invalid %s hostname: %s", "tool", toolDisplayName(tool), "host", host)
	}
	return host, nil
}

// sanitizeToolAuthOutput 把命令输出整理成可展示的一行：抹掉令牌、去掉空行、只留末尾几行。
func sanitizeToolAuthOutput(text, token string) string {
	text = strings.TrimSpace(text)
	if token != "" {
		text = strings.ReplaceAll(text, token, "***")
	}
	var lines []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		lines = append(lines, line)
	}
	// 优先挑诊断行（含错误关键词），否则取末尾几行。
	var picked []string
	for _, line := range lines {
		low := strings.ToLower(line)
		if strings.Contains(low, "error") || strings.Contains(low, "fail") ||
			strings.Contains(low, "could not") || strings.Contains(low, "invalid") ||
			strings.Contains(low, "unauthor") || strings.Contains(low, "denied") ||
			strings.Contains(low, "not logged") || strings.Contains(low, "401") {
			picked = append(picked, line)
		}
	}
	if len(picked) == 0 {
		picked = lines
	}
	if len(picked) > 3 {
		picked = picked[len(picked)-3:]
	}
	out := strings.Join(picked, " ")
	if rs := []rune(out); len(rs) > 400 {
		out = string(rs[:400]) + "…"
	}
	return out
}

// runToolAuthCommand 运行一条 gh/glab 登录相关命令（stdin 非空时写入标准输入）。
func (m *OptionalRuntimeManager) runToolAuthCommand(tool, bin string, args []string, stdin string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = m.toolAuthEnv(tool)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(output), context.DeadlineExceeded
	}
	return string(output), err
}

// LoginWithToken 用 Personal Access Token 登录 gh / glab。
//
// 令牌只经标准输入传给子进程（不出现在 argv 里），也不会写进日志或错误文案；
// 登录后用 `auth status` 复核，失败时返回面向用户的错误（带脱敏后的命令输出）。
func (m *OptionalRuntimeManager) LoginWithToken(tool, token, host string) (ToolAuthStatus, error) {
	out := ToolAuthStatus{Tool: tool}
	if tool != toolGH && tool != toolGlab {
		return out, uiErr("err_tool_invalid", "Unknown runtime tool: %s", "tool", tool)
	}
	bin := m.toolAuthBinaryFor(tool)
	if bin == "" {
		return out, uiErr("err_tool_missing", "%s is not installed", "tool", toolDisplayName(tool))
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return out, uiErr("err_tool_token_required", "Enter a %s access token", "tool", toolDisplayName(tool))
	}
	if len(token) > 4096 {
		return out, uiErr("err_tool_token_required", "Enter a %s access token", "tool", toolDisplayName(tool))
	}
	var err error
	host, err = normalizeToolHost(tool, host)
	if err != nil {
		return out, err
	}
	var args []string
	if tool == toolGH {
		args = []string{"auth", "login", "--with-token", "--hostname", host, "--git-protocol", "https", "--insecure-storage"}
	} else {
		args = []string{"auth", "login", "--stdin", "--hostname", host, "--git-protocol", "https", "--insecure-storage"}
	}
	raw, runErr := m.runToolAuthCommand(tool, bin, args, token+"\n", 30*time.Second)
	detail := sanitizeToolAuthOutput(raw, token)
	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			detail = "timed out"
		} else if detail == "" {
			detail = errorText(runErr)
		}
		logWarn("[runtime] %s token login failed: %s", toolDisplayName(tool), detail)
		return m.AuthStatus(tool), uiErr("err_tool_login_failed", "Failed to sign in to %s: %s", "tool", toolDisplayName(tool), "detail", detail)
	}
	st := m.AuthStatus(tool)
	if !st.LoggedIn {
		// 用 auth status 的诊断输出说明为什么没登上（例如 401 Unauthorized）。
		statusOut, _ := m.authStatusOutput(tool, bin)
		detail = sanitizeToolAuthOutput(statusOut, token)
		// glab 在令牌无效时仍会落盘，这里清掉坏凭据，避免把「未登录」伪装成成功。
		if tool == toolGlab {
			_, _ = m.runToolAuthCommand(tool, bin, []string{"auth", "logout", "--hostname", host}, "", 15*time.Second)
			st = m.AuthStatus(tool)
		}
		if detail == "" && st.Error != "" {
			detail = st.Error
		}
		if detail == "" {
			detail = "credentials were not accepted"
		}
		logWarn("[runtime] %s token login rejected: %s", toolDisplayName(tool), detail)
		return st, uiErr("err_tool_login_failed", "Failed to sign in to %s: %s", "tool", toolDisplayName(tool), "detail", detail)
	}
	logInfo("[runtime] %s signed in to %s", toolDisplayName(tool), host)
	return st, nil
}

// Logout 退出 gh / glab 在指定主机上的登录（host 为空时用当前登录主机）。
func (m *OptionalRuntimeManager) Logout(tool, host string) (ToolAuthStatus, error) {
	out := ToolAuthStatus{Tool: tool}
	if tool != toolGH && tool != toolGlab {
		return out, uiErr("err_tool_invalid", "Unknown runtime tool: %s", "tool", tool)
	}
	bin := m.toolAuthBinaryFor(tool)
	if bin == "" {
		return out, uiErr("err_tool_missing", "%s is not installed", "tool", toolDisplayName(tool))
	}
	if strings.TrimSpace(host) == "" {
		host = m.AuthStatus(tool).Host
	}
	var err error
	host, err = normalizeToolHost(tool, host)
	if err != nil {
		return out, err
	}
	args := []string{"auth", "logout", "--hostname", host}
	if tool == toolGH {
		// 只清本地凭据：控制台不需要为退出登录额外联网吊销令牌。
		args = append(args, "--no-revoke")
	}
	raw, runErr := m.runToolAuthCommand(tool, bin, args, "", 15*time.Second)
	detail := sanitizeToolAuthOutput(raw, "")
	st := m.AuthStatus(tool)
	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			detail = "timed out"
		} else if detail == "" {
			detail = errorText(runErr)
		}
		logWarn("[runtime] %s logout failed: %s", toolDisplayName(tool), detail)
		return st, uiErr("err_tool_logout_failed", "Failed to sign out of %s: %s", "tool", toolDisplayName(tool), "detail", detail)
	}
	if st.LoggedIn && st.Host == host {
		if detail == "" {
			detail = "credentials are still present"
		}
		logWarn("[runtime] %s logout left credentials for %s", toolDisplayName(tool), host)
		return st, uiErr("err_tool_logout_failed", "Failed to sign out of %s: %s", "tool", toolDisplayName(tool), "detail", detail)
	}
	logInfo("[runtime] %s signed out from %s", toolDisplayName(tool), host)
	return st, nil
}

// --- 检查更新 ---

// Check 查询单个工具的最新版本并写入 state.json。
func (m *OptionalRuntimeManager) Check(tool string) error {
	if !validOptionalTool(tool) {
		return uiErr("err_tool_invalid", "Unknown runtime tool: %s", "tool", tool)
	}
	if !optionalToolSupported(tool) {
		return uiErr("err_tool_unsupported", "Managed %s is not supported on this platform", "tool", toolDisplayName(tool))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	latest, err := checkToolLatest(ctx, tool)
	if err != nil {
		logWarn("[runtime] check %s latest version failed: %v", tool, err)
		return uiErr("err_tool_check_failed", "Failed to fetch %s latest version: %s", "tool", toolDisplayName(tool), "detail", err.Error())
	}
	st := readToolState(m.renv, tool)
	st.Latest = latest
	if werr := writeToolState(m.renv, tool, st); werr != nil {
		logWarn("[runtime] failed to persist %s state: %v", tool, werr)
	}
	return nil
}

// CheckAll 并发检查全部可选工具，返回带本次检查结果的快照（单个失败不影响其它）。
// 失败原因只出现在这次的响应里（CheckError / CheckErrorRef），不写进 state.json ——
// 临时网络错误不该在之后每次打开运行时页时都显示成红字。
func (m *OptionalRuntimeManager) CheckAll() []OptionalToolStatus {
	errs := make([]error, len(optionalToolsOrder))
	var wg sync.WaitGroup
	for i, tool := range optionalToolsOrder {
		i, tool := i, tool
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = m.Check(tool)
		}()
	}
	wg.Wait()
	out := make([]OptionalToolStatus, 0, len(optionalToolsOrder))
	for i, tool := range optionalToolsOrder {
		st := m.Status(tool)
		if errs[i] != nil {
			setErrFields(&st.CheckError, &st.CheckErrorRef, errs[i])
		}
		out = append(out, st)
	}
	return out
}

func checkToolLatest(ctx context.Context, tool string) (string, error) {
	switch tool {
	case toolGH:
		return resolveLatestReleaseTag(ctx, []string{ghLatestURL})
	case toolGlab:
		return resolveLatestReleaseTag(ctx, glabLatestURLs)
	case toolPython:
		art, err := findPythonArtifact(ctx, "", false)
		if err != nil {
			return "", err
		}
		return art.Version, nil
	default:
		return "", fmt.Errorf("unknown runtime tool: %s", tool)
	}
}

// resolveLatestReleaseTag 用 releases/latest 的 302 Location 末段取版本号（不走 API，
// 避免匿名 GitHub API 限流）。
func resolveLatestReleaseTag(ctx context.Context, endpoints []string) (string, error) {
	client := &http.Client{
		Timeout:   20 * time.Second,
		Transport: toolTransport(true),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var lastErr error
	for _, u := range endpoints {
		cur := u
		for hop := 0; hop < 4; hop++ {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
			if err != nil {
				lastErr = err
				break
			}
			req.Header.Set("User-Agent", "harness-console")
			resp, err := client.Do(req)
			if err != nil {
				lastErr = err
				break
			}
			_ = resp.Body.Close()
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				loc := resp.Header.Get("Location")
				if loc == "" {
					lastErr = fmt.Errorf("release redirect has no Location: %s", u)
					break
				}
				base, err := url.Parse(cur)
				if err != nil {
					lastErr = err
					break
				}
				next, err := base.Parse(loc)
				if err != nil {
					lastErr = err
					break
				}
				cur = next.String()
				if tag := tagFromReleaseURL(cur); tag != "" {
					return tag, nil
				}
				continue
			}
			lastErr = fmt.Errorf("GET %s returned HTTP %d", u, resp.StatusCode)
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("could not resolve latest release tag")
	}
	return "", lastErr
}

// tagFromReleaseURL 从 release 页面地址末段取版本号（GitHub / GitLab 两种形态）。
func tagFromReleaseURL(u string) string {
	for _, marker := range []string{"/releases/tag/", "/-/releases/"} {
		idx := strings.Index(u, marker)
		if idx < 0 {
			continue
		}
		rest := u[idx+len(marker):]
		if cut := strings.IndexAny(rest, "?#/"); cut >= 0 {
			rest = rest[:cut]
		}
		rest = strings.TrimPrefix(rest, "v")
		if validVersionArg(rest) && strings.Contains(rest, ".") {
			return rest
		}
	}
	return ""
}

// --- Python 归档查询 ---

type pythonArtifact struct {
	Version  string
	Release  string
	Filename string
	URL      string
	SHA256   string
}

// pythonArtifactFromName 解析 python-build-standalone 的文件名，只认指定版本线、
// 指定架构的 install_only_stripped 构建。
func pythonArtifactFromName(name, arch, series string) (version, release string, ok bool) {
	if !strings.HasPrefix(name, "cpython-") {
		return "", "", false
	}
	suffix := fmt.Sprintf("-%s-unknown-linux-gnu-install_only_stripped.tar.gz", arch)
	if !strings.HasSuffix(name, suffix) {
		return "", "", false
	}
	tail := strings.TrimSuffix(strings.TrimPrefix(name, "cpython-"), suffix)
	parts := strings.SplitN(tail, "+", 2)
	if len(parts) != 2 || !validPythonVersion(parts[0], series) {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func validPythonVersion(v, series string) bool {
	parts := strings.Split(v, ".")
	want := strings.Split(series, ".")
	if len(parts) != 3 || len(parts) <= len(want) {
		return false
	}
	for i, p := range parts {
		if p == "" {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
		if i < len(want) && p != want[i] {
			return false
		}
	}
	return true
}

// findPythonArtifact 在镜像里找 3.14.x 的站内构建：
//   - wantVersion 非空：精确找该版本；
//   - 为空：找 3.14.x 里版本号最高的一个；
//   - withSum：同时读取该发布目录的 SHA256SUMS 取摘要。
func findPythonArtifact(ctx context.Context, wantVersion string, withSum bool) (pythonArtifact, error) {
	arch, err := optionalToolArch(toolPython)
	if err != nil {
		return pythonArtifact{}, err
	}
	body, err := fetchPythonBytes(ctx, pythonBuildBase+"/", 4<<20)
	if err != nil {
		return pythonArtifact{}, fmt.Errorf("read python build index: %w", err)
	}
	var dirs []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	if err := json.Unmarshal(body, &dirs); err != nil {
		return pythonArtifact{}, fmt.Errorf("parse python build index: %w", err)
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name > dirs[j].Name })
	const maxDirs = 40
	for i, d := range dirs {
		if i >= maxDirs {
			break
		}
		dirURL := d.URL
		if dirURL == "" {
			dirURL = pythonBuildBase + "/" + d.Name
		}
		if !strings.HasSuffix(dirURL, "/") {
			dirURL += "/"
		}
		filesBody, err := fetchPythonBytes(ctx, dirURL, 8<<20)
		if err != nil {
			continue
		}
		var files []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		}
		if err := json.Unmarshal(filesBody, &files); err != nil {
			continue
		}
		var best pythonArtifact
		for _, f := range files {
			version, release, ok := pythonArtifactFromName(f.Name, arch, pythonSeries)
			if !ok || (wantVersion != "" && version != wantVersion) {
				continue
			}
			if best.Version == "" || compareVersion(version, best.Version) > 0 {
				u := f.URL
				if u == "" {
					u = dirURL + f.Name
				}
				best = pythonArtifact{Version: version, Release: release, Filename: f.Name, URL: u}
			}
		}
		if best.Version == "" {
			continue
		}
		if !withSum {
			return best, nil
		}
		sumBody, err := fetchPythonBytes(ctx, dirURL+"SHA256SUMS", 4<<20)
		if err != nil {
			return pythonArtifact{}, fmt.Errorf("read Python %s checksum: %w", best.Version, err)
		}
		sum, err := parseChecksumFor(string(sumBody), best.Filename)
		if err != nil {
			return pythonArtifact{}, err
		}
		best.SHA256 = sum
		return best, nil
	}
	if wantVersion != "" {
		return pythonArtifact{}, fmt.Errorf("mirror has no usable Python %s build", wantVersion)
	}
	return pythonArtifact{}, fmt.Errorf("mirror has no usable Python %s.x build", pythonSeries)
}

// toolTransport 返回托管工具下载用的 Transport：
//   - gh/glab 走官方源（GitHub / GitLab），优先用设置页「代理dsh」的代理，
//     未配置时回落到进程环境变量里的代理（与 ccweb clitool 同一口径）；
//   - python 走 npmmirror 镜像（国内直连），显式不使用代理。
func toolTransport(useProxy bool) *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	if !useProxy {
		tr.Proxy = nil
		return tr
	}
	cfg := GetConfig()
	if cfg.ProxyEnabled && strings.TrimSpace(cfg.ProxyAddr) != "" {
		if u, err := url.Parse(strings.TrimSpace(cfg.ProxyAddr)); err == nil && u.Scheme != "" && u.Host != "" {
			tr.Proxy = http.ProxyURL(u)
			return tr
		}
	}
	tr.Proxy = http.ProxyFromEnvironment
	return tr
}

// fetchToolBytes 发起一次走代理策略（gh/glab 官方源）的 GET 并限制响应体积。
func fetchToolBytes(ctx context.Context, u string, max int64) ([]byte, error) {
	return fetchBytesWithTransport(ctx, u, max, toolTransport(true))
}

// fetchPythonBytes 发起一次直连（npmmirror 镜像）的 GET 并限制响应体积。
func fetchPythonBytes(ctx context.Context, u string, max int64) ([]byte, error) {
	return fetchBytesWithTransport(ctx, u, max, toolTransport(false))
}

func fetchBytesWithTransport(ctx context.Context, u string, max int64, transport http.RoundTripper) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "harness-console")
	client := &http.Client{Timeout: 30 * time.Second, Transport: transport}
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

// --- 安装 / 更新 / 取消 / 删除 ---

// Install 安装最新版本（仅未安装时允许）。
func (m *OptionalRuntimeManager) Install(tool string) error { return m.start(tool, "install") }

// Update 更新到最新版本（已安装且最新版本更高时允许）。
func (m *OptionalRuntimeManager) Update(tool string) error { return m.start(tool, "update") }

func (m *OptionalRuntimeManager) start(tool, action string) error {
	if !validOptionalTool(tool) {
		return uiErr("err_tool_invalid", "Unknown runtime tool: %s", "tool", tool)
	}
	name := toolDisplayName(tool)
	if !optionalToolSupported(tool) {
		return uiErr("err_tool_unsupported", "Managed %s is not supported on this platform", "tool", name)
	}
	m.mu.Lock()
	st := m.stateLocked(tool)
	if st.job != nil && st.job.Running {
		v := st.job.Version
		m.mu.Unlock()
		return busyf("err_tool_install_running", "A %s install is already running (%s)", "tool", name, "version", v)
	}
	m.mu.Unlock()

	active := activeToolVersionFor(m.renv, tool)
	if action == "install" && active != "" {
		return uiErr("err_tool_already_installed", "%s %s is already installed", "tool", name, "version", active)
	}
	if action == "update" && active == "" {
		return uiErr("err_tool_missing", "%s is not installed", "tool", name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	latest, err := checkToolLatest(ctx, tool)
	cancel()
	if err != nil {
		logWarn("[runtime] resolve %s latest version failed: %v", tool, err)
		return uiErr("err_tool_check_failed", "Failed to fetch %s latest version: %s", "tool", name, "detail", err.Error())
	}
	if action == "update" && compareVersion(latest, active) <= 0 {
		return uiErr("err_tool_no_update", "%s is already up to date (%s)", "tool", name, "version", active)
	}
	// 记住最新版本，避免下次检查前界面还挂着旧结论。
	disk := readToolState(m.renv, tool)
	disk.Latest = latest
	if err := writeToolState(m.renv, tool, disk); err != nil {
		logWarn("[runtime] failed to persist %s state: %v", tool, err)
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.mu.Lock()
	st = m.stateLocked(tool)
	if st.job != nil && st.job.Running {
		m.mu.Unlock()
		runCancel()
		return busyf("err_tool_install_running", "A %s install is already running (%s)", "tool", name, "version", latest)
	}
	st.cancel = runCancel
	st.done = done
	st.seq++
	seq := st.seq
	job := &NodeInstallJob{Version: latest, Action: action, Phase: "downloading", Running: true, Seq: seq}
	setMsgFields(&job.Message, &job.MessageRef, "msg_tool_downloading", "正在下载 %s %s", "tool", name, "version", latest)
	st.job = job
	m.mu.Unlock()

	go func() {
		defer close(done)
		err := m.doInstall(runCtx, tool, latest, action)
		m.mu.Lock()
		st := m.stateLocked(tool)
		st.cancel = nil
		job := st.job
		switch {
		case job == nil:
		case errors.Is(err, context.Canceled) || runCtx.Err() != nil:
			job.Running = false
			job.Phase = ""
			job.Cancelled = true
			job.Progress = 0
			job.Total = 0
			setErrFields(&job.Error, &job.ErrorRef, nil)
			setMsgFields(&job.Message, &job.MessageRef, "", "")
		case err != nil:
			job.Running = false
			job.Phase = "error"
			setErrFields(&job.Error, &job.ErrorRef, err)
		default:
			job.Running = false
			job.Phase = "done"
			if action == "update" {
				setMsgFields(&job.Message, &job.MessageRef, "msg_tool_update_done", "%s %s 更新完成", "tool", name, "version", latest)
			} else {
				setMsgFields(&job.Message, &job.MessageRef, "msg_tool_install_done", "%s %s 安装完成", "tool", name, "version", latest)
			}
		}
		m.mu.Unlock()
	}()
	return nil
}

// Cancel 取消正在进行的安装/更新。
func (m *OptionalRuntimeManager) Cancel(tool string) bool {
	m.mu.Lock()
	st := m.states[tool]
	var cancel context.CancelFunc
	var done chan struct{}
	ver := ""
	if st != nil {
		cancel, done = st.cancel, st.done
		if st.job != nil {
			ver = st.job.Version
		}
	}
	m.mu.Unlock()
	if cancel == nil {
		return false
	}
	logInfo("[runtime] %s install cancelled by user (version %s)", tool, ver)
	cancel()
	if done != nil {
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			logWarn("[runtime] %s install cancel cleanup is still running", tool)
		}
	}
	return true
}

// Delete 卸载一个可选运行时（保留 gh/glab 的登录配置目录）。
func (m *OptionalRuntimeManager) Delete(tool string) error {
	if !validOptionalTool(tool) {
		return uiErr("err_tool_invalid", "Unknown runtime tool: %s", "tool", tool)
	}
	m.mu.Lock()
	st := m.states[tool]
	running := st != nil && st.job != nil && st.job.Running
	runVer := ""
	if running && st.job != nil {
		runVer = st.job.Version
	}
	m.mu.Unlock()
	if running {
		return busyf("err_tool_install_running", "A %s install is already running (%s)", "tool", toolDisplayName(tool), "version", runVer)
	}
	if activeToolVersionFor(m.renv, tool) == "" {
		return uiErr("err_tool_missing", "%s is not installed", "tool", toolDisplayName(tool))
	}
	root := toolRootFor(m.renv, tool)
	var err error
	if tool == toolPython {
		err = os.RemoveAll(filepath.Join(root, "versions"))
		if err == nil {
			err = os.Remove(pythonCurrentLinkFor(m.renv))
			if os.IsNotExist(err) {
				err = nil
			}
		}
	} else {
		err = os.RemoveAll(filepath.Join(root, "bin"))
	}
	if err == nil {
		stateErr := os.Remove(toolStatePathFor(m.renv, tool))
		if stateErr != nil && !os.IsNotExist(stateErr) {
			err = stateErr
		}
	}
	if err != nil {
		return uiErr("err_tool_delete_failed", "Failed to delete %s: %s", "tool", toolDisplayName(tool), "detail", err.Error())
	}
	m.mu.Lock()
	delete(m.sizes, tool+"@"+readToolState(m.renv, tool).Version)
	m.mu.Unlock()
	logInfo("[runtime] %s removed from %s", tool, root)
	return nil
}

func (m *OptionalRuntimeManager) setJob(tool string, f func(*NodeInstallJob)) {
	m.mu.Lock()
	if st := m.states[tool]; st != nil && st.job != nil {
		f(st.job)
	}
	m.mu.Unlock()
}

func (m *OptionalRuntimeManager) setJobPhase(tool, phase, code, zh string, kv ...string) {
	m.setJob(tool, func(j *NodeInstallJob) {
		j.Phase = phase
		j.Progress = 0
		j.Total = 0
		setMsgFields(&j.Message, &j.MessageRef, code, zh, kv...)
	})
}

// doInstall 是实际安装流程：取摘要 → 下载校验 → 解包自检 → 原子落位 → 写状态。
func (m *OptionalRuntimeManager) doInstall(ctx context.Context, tool, version, action string) error {
	name := toolDisplayName(tool)
	switch tool {
	case toolGH, toolGlab:
		return m.installCLI(ctx, tool, version, action)
	case toolPython:
		return m.installPython(ctx, version, action)
	default:
		return uiErr("err_tool_invalid", "Unknown runtime tool: %s", "tool", name)
	}
}

// releaseAssetURLs 返回 gh/glab 指定版本的资产名、下载地址与校验清单地址。
func releaseAssetURLs(tool, version string) (asset, archiveURL, checksumsURL string, err error) {
	arch, err := optionalToolArch(tool)
	if err != nil {
		return "", "", "", err
	}
	switch tool {
	case toolGH:
		asset = fmt.Sprintf("gh_%s_linux_%s.tar.gz", version, arch)
		base := fmt.Sprintf("%s/v%s", ghReleaseBase, version)
		return asset, base + "/" + asset, base + fmt.Sprintf("/gh_%s_checksums.txt", version), nil
	case toolGlab:
		asset = fmt.Sprintf("glab_%s_linux_%s.tar.gz", version, arch)
		base := fmt.Sprintf("%s/%s", glabPackageBase, version)
		return asset, base + "/" + asset, base + "/checksums.txt", nil
	}
	return "", "", "", fmt.Errorf("unknown runtime tool: %s", tool)
}

func (m *OptionalRuntimeManager) installCLI(ctx context.Context, tool, version, action string) error {
	name := toolDisplayName(tool)
	if !validVersionArg(version) {
		return uiErr("err_tool_version_invalid", "Invalid %s version: %s", "tool", name, "version", version)
	}
	asset, archiveURL, checksumsURL, err := releaseAssetURLs(tool, version)
	if err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	m.setJobPhase(tool, "verifying", "msg_tool_verifying", "正在校验 %s %s", "tool", name, "version", version)
	sums, err := fetchToolBytes(ctx, checksumsURL, 2<<20)
	if err != nil {
		return uiErr("err_tool_checksum_fetch", "Failed to fetch %s %s checksum: %s", "tool", name, "version", version, "detail", err.Error())
	}
	wantSum, err := parseChecksumFor(string(sums), asset)
	if err != nil {
		return uiErr("err_tool_checksum_fetch", "Failed to read %s %s checksum: %s", "tool", name, "version", version, "detail", err.Error())
	}

	root := toolRootFor(m.renv, tool)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	archive := filepath.Join(root, ".download-"+version+".tar.gz")
	defer os.Remove(archive)
	m.setJobPhase(tool, "downloading", "msg_tool_downloading", "正在下载 %s %s", "tool", name, "version", version)
	if err := m.downloadVerified(ctx, tool, archiveURL, version, archive, wantSum); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	m.setJobPhase(tool, "extracting", "msg_tool_extracting", "正在解压 %s %s", "tool", name, "version", version)
	tmpBin, err := os.CreateTemp(root, ".bin-*")
	if err != nil {
		return uiErr("err_tool_extract_failed", "Failed to extract %s archive: %s", "tool", name, "detail", err.Error())
	}
	tmpPath := tmpBin.Name()
	_ = tmpBin.Close()
	defer os.Remove(tmpPath)
	if err := extractBinaryFromTarGz(archive, tool, tmpPath); err != nil {
		return uiErr("err_tool_extract_failed", "Failed to extract %s archive: %s", "tool", name, "detail", err.Error())
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	// 自检：跑一次 `--version`，确认解出来的二进制可用。
	vctx, vcancel := context.WithTimeout(ctx, 15*time.Second)
	out, err := exec.CommandContext(vctx, tmpPath, "--version").CombinedOutput()
	vcancel()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return uiErr("err_tool_verify_failed", "Failed to verify %s: %s", "tool", name, "detail", strings.TrimSpace(string(out))+": "+errorText(err))
	}
	if cfg := toolConfigDirFor(m.renv, tool); cfg != "" {
		_ = os.MkdirAll(cfg, 0o755)
	}
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	dst := toolBinaryFor(m.renv, tool)
	if err := os.Rename(tmpPath, dst); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	st := readToolState(m.renv, tool)
	st.Version = version
	if st.Latest == "" || compareVersion(version, st.Latest) >= 0 {
		st.Latest = version
	}
	if err := writeToolState(m.renv, tool, st); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	m.mu.Lock()
	m.sizes[tool+"@"+version] = m.computeToolSize(tool, version)
	m.mu.Unlock()
	logInfo("[runtime] installed %s %s (%s)", tool, version, action)
	return nil
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (m *OptionalRuntimeManager) installPython(ctx context.Context, version, action string) error {
	if !validPythonVersion(version, pythonSeries) {
		return uiErr("err_tool_version_invalid", "Invalid %s version: %s", "tool", "Python", "version", version)
	}
	m.setJobPhase(toolPython, "verifying", "msg_tool_verifying", "正在校验 %s %s", "tool", "Python", "version", version)
	art, err := findPythonArtifact(ctx, version, true)
	if err != nil {
		return uiErr("err_tool_checksum_fetch", "Failed to fetch %s %s checksum: %s", "tool", "Python", "version", version, "detail", err.Error())
	}
	root := toolRootFor(m.renv, toolPython)
	if err := os.MkdirAll(pythonVersionsDirFor(m.renv), 0o755); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", "Python", "version", version, "detail", err.Error())
	}
	archive := filepath.Join(root, ".download-python-"+version+".tar.gz")
	defer os.Remove(archive)
	m.setJobPhase(toolPython, "downloading", "msg_tool_downloading", "正在下载 %s %s", "tool", "Python", "version", version)
	if err := m.downloadVerified(ctx, toolPython, art.URL, version, archive, art.SHA256); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	m.setJobPhase(toolPython, "extracting", "msg_tool_extracting", "正在解压 %s %s", "tool", "Python", "version", version)
	stage := filepath.Join(pythonVersionsDirFor(m.renv), ".tmp-"+version)
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return uiErr("err_tool_extract_failed", "Failed to extract %s archive: %s", "tool", "Python", "detail", err.Error())
	}
	if err := extractTarGzStrip(archive, stage); err != nil {
		return uiErr("err_tool_extract_failed", "Failed to extract %s archive: %s", "tool", "Python", "detail", err.Error())
	}
	stagePy := filepath.Join(stage, "bin", "python3")
	if !regularFile(stagePy) {
		return uiErr("err_tool_verify_failed", "Failed to verify %s: %s", "tool", "Python", "detail", "extracted archive has no bin/python3")
	}
	vctx, vcancel := context.WithTimeout(ctx, 30*time.Second)
	out, err := exec.CommandContext(vctx, stagePy, "-V").CombinedOutput()
	vcancel()
	if err != nil || !strings.Contains(string(out), version) {
		return uiErr("err_tool_verify_failed", "Failed to verify %s: %s", "tool", "Python", "detail", strings.TrimSpace(string(out))+": "+errorText(err))
	}

	target := pythonVersionDirFor(m.renv, version)
	if err := swapDirReplacing(stage, target); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", "Python", "version", version, "detail", err.Error())
	}
	// 原子切换 current 软链（指向 versions/<版本>）。
	link := pythonCurrentLinkFor(m.renv)
	tmpLink := link + ".tmp"
	_ = os.Remove(tmpLink)
	if err := os.Symlink(filepath.Join("versions", version), tmpLink); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", "Python", "version", version, "detail", err.Error())
	}
	if err := os.Rename(tmpLink, link); err != nil {
		_ = os.Remove(tmpLink)
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", "Python", "version", version, "detail", err.Error())
	}
	// 清理其它旧版本目录（只保留当前生效版本）。
	if entries, err := os.ReadDir(pythonVersionsDirFor(m.renv)); err == nil {
		for _, e := range entries {
			if e.IsDir() && e.Name() != version && !strings.HasPrefix(e.Name(), ".") {
				_ = os.RemoveAll(filepath.Join(pythonVersionsDirFor(m.renv), e.Name()))
			}
		}
	}
	st := readToolState(m.renv, toolPython)
	st.Version = version
	if st.Latest == "" || compareVersion(version, st.Latest) >= 0 {
		st.Latest = version
	}
	if err := writeToolState(m.renv, toolPython, st); err != nil {
		return uiErr("err_tool_install_failed", "Failed to install %s %s: %s", "tool", "Python", "version", version, "detail", err.Error())
	}
	m.mu.Lock()
	m.sizes[toolPython+"@"+version] = dirSizeBytes(target)
	m.mu.Unlock()
	logInfo("[runtime] installed python %s (%s)", version, action)
	return nil
}

// toolMaxArchiveBytes 是可选运行时下载的体积上限（gh/glab 约 10~20MB，Python
// build-standalone 约 30~60MB 压缩包）。没有上限会被一个被挟持的镜像响应撑爆磁盘。
const toolMaxArchiveBytes int64 = 1 << 30 // 1 GiB

// downloadVerified 下载归档到 dst、流式更新进度并校验 SHA-256。
func (m *OptionalRuntimeManager) downloadVerified(ctx context.Context, tool, url, version, dst, wantSum string) error {
	name := toolDisplayName(tool)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	req.Header.Set("User-Agent", "harness-console")
	client := &http.Client{Transport: toolTransport(tool != toolPython)}
	resp, err := client.Do(req)
	if err != nil {
		return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	if resp.ContentLength > toolMaxArchiveBytes {
		return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", "archive too large")
	}
	f, err := os.Create(dst)
	if err != nil {
		return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", err.Error())
	}
	defer f.Close()
	m.setJob(tool, func(j *NodeInstallJob) {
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
			if written+int64(n) > toolMaxArchiveBytes {
				return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", "archive too large")
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", werr.Error())
			}
			h.Write(buf[:n])
			written += int64(n)
			m.setJob(tool, func(j *NodeInstallJob) { j.Progress = written })
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return uiErr("err_tool_download_failed", "Failed to download %s %s: %s", "tool", name, "version", version, "detail", rerr.Error())
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, wantSum) {
		return uiErr("err_tool_checksum", "%s archive checksum mismatch (expected %s, got %s)", "tool", name, "want", wantSum, "got", got)
	}
	return nil
}

// extractBinaryFromTarGz 从 tar.gz 里只抽出目标二进制（匹配 basename == tool）。
func extractBinaryFromTarGz(archivePath, tool, dst string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean := path.Clean(filepath.ToSlash(hdr.Name))
		if clean == tool || path.Base(clean) == tool {
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			return out.Close()
		}
	}
	return fmt.Errorf("archive has no %s binary", tool)
}
