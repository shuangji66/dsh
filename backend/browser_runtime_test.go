package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeBrowserRuntime(t *testing.T, renv *RuntimeEnv, version, kernelVersion, kernelBuild string, selftestOK bool, problem string) {
	t.Helper()
	dir := browserVersionDirFor(renv, version)
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "playwright"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "playwright-core"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "browsers", browserKernelDirPrefix+"-"+kernelBuild), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "playwright", "package.json"), []byte(`{"name":"playwright","version":"`+version+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	meta := `{"browsers":[{"name":"` + browserKernelInstallName + `","revision":"` + kernelBuild + `","browserVersion":"` + kernelVersion + `"}]}`
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "playwright-core", "browsers.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, browserRunnerName), []byte("// runner\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := browserRuntimeState{
		Version:         version,
		KernelVersion:   kernelVersion,
		KernelBuild:     kernelBuild,
		SelfTestOK:      selftestOK,
		SelfTestProblem: problem,
	}
	if err := writeBrowserState(renv, st); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserRuntimeStatusAndDelete(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	writeFakeBrowserRuntime(t, renv, "1.66.1", "161.0.8219.4", "1260", true, "")
	mgr := newBrowserRuntimeManager(renv)
	st := mgr.Status()
	if !st.Installed || st.Version != "1.66.1" || st.KernelVersion != "161.0.8219.4" || st.KernelBuild != "1260" {
		t.Fatalf("status 不对: %+v", st)
	}
	if !st.Available || st.Problem != "" {
		t.Fatalf("自检通过时应 available: %+v", st)
	}
	if st.SizeBytes <= 0 || st.Root == "" {
		t.Fatalf("size/root 不对: %+v", st)
	}
	if err := mgr.Delete(); err != nil {
		t.Fatalf("delete: %v", err)
	}
	st = mgr.Status()
	if st.Installed {
		t.Fatalf("删除后仍 installed: %+v", st)
	}
	if err := mgr.Delete(); err == nil {
		t.Fatal("重复删除应报未安装")
	}
}

func TestBrowserRuntimeStatusSelftestProblem(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	writeFakeBrowserRuntime(t, renv, "1.66.1", "161.0.8219.4", "1260", false, "error while loading shared libraries: libnss3.so")
	st := newBrowserRuntimeManager(renv).Status()
	if !st.Installed || st.Available || !strings.Contains(st.Problem, "libnss3") {
		t.Fatalf("自检失败状态不对: %+v", st)
	}
}

func TestBrowserRuntimeRequiresManagedNode(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	mgr := newBrowserRuntimeManager(renv)
	if err := mgr.Install(); err == nil {
		t.Fatal("未安装托管 Node 时应拒绝安装浏览器运行时")
	}
	if err := mgr.Update(); err == nil {
		t.Fatal("未安装浏览器运行时时 update 应拒绝")
	}
	if _, _, _, err := browserRunnerCommand(renv); err == nil {
		t.Fatal("未安装浏览器运行时时不应能启动驱动")
	}
}

func TestEnsureBuiltinBrowserMcpDefaultsDisabled(t *testing.T) {
	renv, profilePatch, _ := setupMcpRuntimeTest(t, true)
	if err := ensureBuiltinMcpRows(renv); err != nil {
		t.Fatalf("ensure rows: %v", err)
	}
	raw, _ := os.ReadFile(profilePatch)
	text := string(raw)
	if !strings.Contains(text, "id: mcp-server-harness-browser") || !strings.Contains(text, "serverName: harness-browser") || !strings.Contains(text, "mcp-browser") {
		t.Fatalf("内置浏览器行未写入:\n%s", text)
	}
	if !strings.Contains(text, "id: mcp-server-harness-browser\n  disabled: true") {
		t.Fatalf("内置浏览器行默认应带 disabled: true:\n%s", text)
	}
	dsh := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	m := newAdminMux(renv, dsh, nil, nil, nil, nil)
	payload, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	v := mcpTestFind(t, payload, builtinBrowserMcpRowID)
	if !v.Builtin || v.Enabled || v.Editable || v.Removable || !v.Toggleable || v.ReadonlyReason != "builtin" {
		t.Fatalf("内置浏览器行状态不对: %+v", v)
	}
	// 用户启用后再次 ensure，不应把用户选择改回关闭。
	if _, err := m.mcpToggleServer(mcpToggleInput{Revision: payload.Revision, ID: builtinBrowserMcpRowID, Enabled: true}); err != nil {
		t.Fatalf("enable browser mcp: %v", err)
	}
	if err := ensureBuiltinMcpRows(renv); err != nil {
		t.Fatal(err)
	}
	payload, _, err = m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !mcpTestFind(t, payload, builtinBrowserMcpRowID).Enabled {
		t.Fatal("ensure 不应覆盖用户启用的内置浏览器 MCP")
	}
}

func TestBrowserRuntimeStateRoundTrip(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	st := browserRuntimeState{Version: "1.66.1", Latest: "1.70.0", SelfTestOK: true}
	if err := writeBrowserState(renv, st); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(browserStatePathFor(renv))
	var got browserRuntimeState
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != "1.66.1" || got.Latest != "1.70.0" || !got.SelfTestOK {
		t.Fatalf("state 往返不对: %+v", got)
	}
}

// 检查失败只附带在本次检查响应里，之后的状态快照不再显示旧错误。
func TestBrowserRuntimeCheckErrorIsTransient(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.ProxyPort = 0
	initConfig(&cfg)
	renv := &RuntimeEnv{DataDir: t.TempDir(), Home: t.TempDir()}
	m := &AdminMux{renv: renv}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	prevMirrors := npmMirrors
	npmMirrors = []npmMirror{{Name: "测试源", Slug: "test", URL: srv.URL}}
	t.Cleanup(func() { npmMirrors = prevMirrors })

	rec := httptest.NewRecorder()
	m.handleBrowserRuntimeCheck(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/browser/check", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("check status code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK      bool                 `json:"ok"`
		Browser BrowserRuntimeStatus `json:"browser"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析检查响应失败: %v", err)
	}
	if resp.Browser.CheckError == "" || resp.Browser.CheckErrorRef == nil || resp.Browser.CheckErrorRef.Code != "err_browser_check_failed" {
		t.Fatalf("检查失败应在本次响应里带 CheckError/CheckErrorRef: %+v", resp.Browser)
	}
	if st := m.browserRuntime().Status(); st.CheckError != "" || st.CheckErrorRef != nil {
		t.Fatalf("状态快照不应回放旧检查错误: %+v", st)
	}
	if b, err := os.ReadFile(browserStatePathFor(renv)); err == nil && strings.Contains(string(b), "checkError") {
		t.Fatalf("state.json 不应持久化 checkError: %s", b)
	}
}

func TestBrowserRuntimeInstallJobMarksDoneNotCancelled(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir(), Home: t.TempDir()}
	// 假的托管 Node 26.1.0：node 脚本按参数模拟 npm install / playwright CLI / 自检。
	nodeDir := nodeVersionDirFor(renv, "26.1.0")
	for _, p := range []string{
		filepath.Join(nodeDir, "bin"),
		filepath.Join(nodeDir, "lib", "node_modules", "npm", "bin"),
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
if [ "$1" = "-e" ]; then exit 0; fi
if [ "$1" = "--version" ] || [ "$1" = "-v" ]; then echo v26.1.0; exit 0; fi
case "$1" in
  *npm-cli.js)
    prefix=""
    prev=""
    for a in "$@"; do
      if [ "$prev" = "--prefix" ]; then prefix="$a"; fi
      prev="$a"
    done
    mkdir -p "$prefix/node_modules/playwright" "$prefix/node_modules/playwright-core"
    echo '{"name":"playwright"}' > "$prefix/node_modules/playwright/package.json"
    echo 'console.log(1)' > "$prefix/node_modules/playwright/cli.js"
    echo '{"browsers":[{"name":"chromium-headless-shell","revision":"1260","browserVersion":"161.0.8219.4"}]}' > "$prefix/node_modules/playwright-core/browsers.json"
    exit 0
    ;;
  *cli.js)
    mkdir -p "$PLAYWRIGHT_BROWSERS_PATH/chromium_headless_shell-1260"
    exit 0
    ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(nodeDir, "bin", "node"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nodeDir, "bin", "npm"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nodeNpmCliFor(renv, "26.1.0"), []byte("// npm cli\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := newBrowserRuntimeManager(renv)
	if err := mgr.Install(); err != nil {
		t.Fatalf("install: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := mgr.Status()
		if st.Job != nil && !st.Job.Running {
			if st.Job.Cancelled || st.Job.Phase != "done" {
				t.Fatalf("安装成功后任务状态不对（不应是取消）: %+v", st.Job)
			}
			if !st.Installed || !st.Available || st.Version != browserPlaywrightDefaultVersion {
				t.Fatalf("安装结果不对: %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("安装任务未结束: %+v", st.Job)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
