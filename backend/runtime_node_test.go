package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidNodeVersion(t *testing.T) {
	valid := []string{"26.0.0", "26.15.1", "26.99.99"}
	for _, v := range valid {
		if !validNodeVersion(v) {
			t.Fatalf("validNodeVersion(%q) = false, want true", v)
		}
	}
	invalid := []string{"", "v26.15.1", "25.0.0", "24.24.0", "26.15", "26.15.1.1", "26.x.1", "26..1", "../26.15.1"}
	for _, v := range invalid {
		if validNodeVersion(v) {
			t.Fatalf("validNodeVersion(%q) = true, want false", v)
		}
	}
}

func TestParseChecksumFor(t *testing.T) {
	sum := strings.Repeat("a", 64)
	text := "deadbeef  other.tar.gz\n" + sum + " *node-v26.15.1-linux-x64.tar.gz\n"
	got, err := parseChecksumFor(text, "node-v26.15.1-linux-x64.tar.gz")
	if err != nil || got != sum {
		t.Fatalf("parseChecksumFor = %q, %v; want %q", got, err, sum)
	}
	if _, err := parseChecksumFor(text, "missing.tar.gz"); err == nil {
		t.Fatal("缺少目标文件名时应报错")
	}
}

func TestFetchLatestNode26PicksHighest(t *testing.T) {
	arch, err := nodeArchName()
	if err != nil {
		t.Skipf("不支持的架构: %v", err)
	}
	index := []map[string]any{
		{"version": "v25.9.0", "files": []string{"linux-" + arch}},
		{"version": "v26.1.0", "files": []string{"linux-" + arch}},
		{"version": "v26.15.1", "files": []string{"linux-" + arch}},
		{"version": "v26.15.2", "files": []string{"osx-arm64-tar"}},
		{"version": "v26.15.0", "files": []string{"linux-" + arch}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.json" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(index)
	}))
	defer srv.Close()
	prevBase := nodeMirrorBase
	nodeMirrorBase = srv.URL
	t.Cleanup(func() { nodeMirrorBase = prevBase })

	got, err := fetchLatestNode26(context.Background())
	if err != nil {
		t.Fatalf("fetchLatestNode26: %v", err)
	}
	if got != "26.15.1" {
		t.Fatalf("fetchLatestNode26 = %q, want 26.15.1（26.15.2 没有 linux 构建）", got)
	}
}

// 托管 Node.js 的下载根必须跟随设置页选中的 npm 镜像源，而不是写死阿里云。
func TestNodeDownloadBaseFollowsSelectedNpmMirror(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	prevBase := nodeMirrorBase
	t.Cleanup(func() { nodeMirrorBase = prevBase })
	nodeMirrorBase = ""

	seen := map[string]bool{}
	for _, m := range npmMirrors {
		cfg := GetConfig()
		cfg.NpmRegistry = m.Slug
		initConfig(&cfg)
		got := nodeDownloadBase()
		if got == "" || got != m.NodeDist {
			t.Fatalf("npmRegistry=%q 时 Node.js 下载根 = %q, want %q", m.Slug, got, m.NodeDist)
		}
		if seen[got] {
			t.Fatalf("镜像源 %q 的 Node.js 下载根与其他源重复: %q", m.Slug, got)
		}
		seen[got] = true
	}

	// 单测覆盖值优先（httptest 服务器），尾斜杠会被去掉。
	nodeMirrorBase = "http://127.0.0.1:1/node/"
	if got := nodeDownloadBase(); got != "http://127.0.0.1:1/node" {
		t.Fatalf("单测覆盖值应优先且去掉尾斜杠，实得 %q", got)
	}
}

// fetchLatestNode26 必须向选中的镜像源（NodeDist）发请求，而不是固定阿里云。
func TestFetchLatestNode26UsesSelectedMirror(t *testing.T) {
	arch, err := nodeArchName()
	if err != nil {
		t.Skipf("不支持的架构: %v", err)
	}
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	prevMirrors := npmMirrors
	t.Cleanup(func() { npmMirrors = prevMirrors })
	prevBase := nodeMirrorBase
	t.Cleanup(func() { nodeMirrorBase = prevBase })
	nodeMirrorBase = ""

	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.json" {
			http.NotFound(w, r)
			return
		}
		hit = true
		json.NewEncoder(w).Encode([]map[string]any{
			{"version": "v26.15.1", "files": []string{"linux-" + arch}},
		})
	}))
	defer srv.Close()

	npmMirrors = []npmMirror{{Name: "测试源", Slug: "test", URL: "https://registry.example.test", NodeDist: srv.URL}}
	cfg := GetConfig()
	cfg.NpmRegistry = "test"
	initConfig(&cfg)

	got, err := fetchLatestNode26(context.Background())
	if err != nil {
		t.Fatalf("fetchLatestNode26: %v", err)
	}
	if !hit {
		t.Fatal("fetchLatestNode26 没有请求选中镜像源的 NodeDist")
	}
	if got != "26.15.1" {
		t.Fatalf("fetchLatestNode26 = %q, want 26.15.1", got)
	}
}

// fakeNodeArchive 生成一份最小可用的 Node.js 归档（顶层目录 + bin/node + bin/npm + npm-cli.js）。
func fakeNodeArchive(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	top := fmt.Sprintf("node-v%s-linux-x64", version)
	addDir := func(name string) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	addFile := func(name, body string, mode int64) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	addDir(top + "/")
	addDir(top + "/bin/")
	addDir(top + "/lib/")
	addDir(top + "/lib/node_modules/")
	addDir(top + "/lib/node_modules/npm/")
	addDir(top + "/lib/node_modules/npm/bin/")
	nodeScript := "#!/bin/sh\ncase \"$1\" in\n  --version) echo v" + version + "; exit 0 ;;\n  *npm-cli.js) echo 11.21.3; exit 0 ;;\nesac\nexec /bin/sh \"$@\"\n"
	addFile(top+"/bin/node", nodeScript, 0o755)
	addFile(top+"/bin/npm", "#!/bin/sh\nexit 0\n", 0o755)
	addFile(top+"/lib/node_modules/npm/bin/npm-cli.js", "// fake npm-cli.js\n", 0o644)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fakeNodeMirror struct {
	versions map[string][]byte // version -> archive
	index    []string          // versions in index
}

func (f *fakeNodeMirror) handler(t *testing.T) http.Handler {
	t.Helper()
	arch, err := nodeArchName()
	if err != nil {
		t.Skipf("不支持的架构: %v", err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.json":
			var entries []map[string]any
			for _, v := range f.index {
				entries = append(entries, map[string]any{"version": "v" + v, "files": []string{"linux-" + arch}})
			}
			json.NewEncoder(w).Encode(entries)
		case strings.HasSuffix(r.URL.Path, "/SHASUMS256.txt"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) != 2 || !strings.HasPrefix(parts[0], "v") {
				http.NotFound(w, r)
				return
			}
			v := strings.TrimPrefix(parts[0], "v")
			data, ok := f.versions[v]
			if !ok {
				http.NotFound(w, r)
				return
			}
			sum := sha256.Sum256(data)
			fmt.Fprintf(w, "%s  node-v%s-linux-%s.tar.gz\n", hex.EncodeToString(sum[:]), v, arch)
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) != 2 || !strings.HasPrefix(parts[0], "v") {
				http.NotFound(w, r)
				return
			}
			v := strings.TrimPrefix(parts[0], "v")
			data, ok := f.versions[v]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(data)
		default:
			http.NotFound(w, r)
		}
	})
}

func waitNodeJob(t *testing.T, m *NodeRuntimeManager) *NodeInstallJob {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st := m.Status()
		if st.Job != nil && !st.Job.Running {
			return st.Job
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := m.Status()
	t.Fatalf("Node.js 安装任务未在预期时间内结束: %+v", st.Job)
	return nil
}

func setupNodeRuntimeTest(t *testing.T) (*NodeRuntimeManager, *RuntimeEnv, string) {
	t.Helper()
	prevCfg := GetConfig()
	t.Cleanup(func() {
		initConfig(&prevCfg)
		resetNodeHeapCache()
	})
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.ProxyPort = 0
	cfg.NodeVersion = ""
	initConfig(&cfg)

	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	renv := &RuntimeEnv{DataDir: dataDir, ConfigFile: filepath.Join(dataDir, "config.json")}
	if err := SaveConfig(renv, &cfg, false); err != nil {
		t.Fatal(err)
	}
	m := newNodeRuntimeManager(renv)

	// 假 pnpm 安装：直接写出 pnpm CLI 文件（真安装要走 npm，单测不联网）。
	prevPnpm := nodeInstallPnpmFn
	nodeInstallPnpmFn = func(m *NodeRuntimeManager, ctx context.Context, nodeBin, npmCli string) error {
		p := pnpmCliFor(m.renv, pnpmVersion)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte("// fake pnpm.mjs\n"), 0o755)
	}
	t.Cleanup(func() { nodeInstallPnpmFn = prevPnpm })
	return m, renv, dataDir
}

func TestNodeRuntimeInstallUpdateAndDelete(t *testing.T) {
	if !nodeRuntimeSupported() {
		t.Skip("当前平台不支持托管 Node.js")
	}
	m, renv, _ := setupNodeRuntimeTest(t)
	mirror := &fakeNodeMirror{
		versions: map[string][]byte{"26.15.1": fakeNodeArchive(t, "26.15.1")},
		index:    []string{"26.15.1"},
	}
	srv := httptest.NewServer(mirror.handler(t))
	defer srv.Close()
	prevBase := nodeMirrorBase
	nodeMirrorBase = srv.URL
	t.Cleanup(func() { nodeMirrorBase = prevBase })

	if err := m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	job := waitNodeJob(t, m)
	if job.Phase != "done" || job.Error != "" {
		t.Fatalf("安装任务终态异常: %+v", job)
	}
	st := m.Status()
	if !st.Installed || st.Version != "26.15.1" {
		t.Fatalf("安装后状态 = %+v", st)
	}
	if !nodeVersionInstalled(renv, "26.15.1") || managedNodeBinFor(renv) == "" {
		t.Fatal("安装后托管 node 应可用")
	}
	if !st.PnpmInstalled || !fileExists(pnpmShimFor(renv)) {
		t.Fatal("pnpm 应随 Node.js 一并安装并建立稳定软链")
	}
	if cfg := GetConfig(); cfg.NodeVersion != "26.15.1" {
		t.Fatalf("配置里的生效版本 = %q, want 26.15.1", cfg.NodeVersion)
	}
	if _, err := os.Stat(filepath.Join(nodeRuntimeRootFor(renv), ".tmp-26.15.1")); !os.IsNotExist(err) {
		t.Fatal("安装成功后不应残留临时目录")
	}

	// 已安装后再次 Install 必须拒绝。
	if err := m.Install(); err == nil || !strings.Contains(err.Error(), "already installed") {
		t.Fatalf("已安装时 Install 应拒绝，实得 %v", err)
	}
	// 没有新版本时 Update 拒绝。
	if err := m.Update(); err == nil {
		t.Fatal("已是最新版本时 Update 应拒绝")
	}

	// 镜像出现新版本 → 检查更新 → 更新并切换。
	mirror.versions["26.15.2"] = fakeNodeArchive(t, "26.15.2")
	mirror.index = []string{"26.15.1", "26.15.2"}
	if err := m.CheckLatest(context.Background()); err != nil {
		t.Fatalf("CheckLatest: %v", err)
	}
	if st := m.Status(); st.Latest != "26.15.2" || !st.UpdateAvailable {
		t.Fatalf("检查更新后状态 = %+v", st)
	}
	if err := m.Update(); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if job := waitNodeJob(t, m); job.Phase != "done" {
		t.Fatalf("更新任务终态异常: %+v", job)
	}
	st = m.Status()
	if st.Version != "26.15.2" || len(st.Versions) != 2 || st.UpdateAvailable {
		t.Fatalf("更新后状态 = %+v", st)
	}
	if cfg := GetConfig(); cfg.NodeVersion != "26.15.2" {
		t.Fatalf("更新后配置生效版本 = %q", cfg.NodeVersion)
	}

	// 生效版本不能删，旧版本可以删。
	if err := m.Delete("26.15.2"); err == nil {
		t.Fatal("删除生效版本必须被拒绝")
	}
	if err := m.Delete("26.15.1"); err != nil {
		t.Fatalf("删除旧版本失败: %v", err)
	}
	if len(m.Status().Versions) != 1 {
		t.Fatalf("删除后剩余版本 = %+v", m.Status().Versions)
	}
}

func TestNodeRuntimeCancelCleansUp(t *testing.T) {
	if !nodeRuntimeSupported() {
		t.Skip("当前平台不支持托管 Node.js")
	}
	m, renv, _ := setupNodeRuntimeTest(t)
	arch, _ := nodeArchName()
	archive := fakeNodeArchive(t, "26.15.1")
	sum := sha256.Sum256(archive)
	started := make(chan struct{})
	var once bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.json":
			json.NewEncoder(w).Encode([]map[string]any{{"version": "v26.15.1", "files": []string{"linux-" + arch}}})
		case strings.HasSuffix(r.URL.Path, "SHASUMS256.txt"):
			fmt.Fprintf(w, "%s  node-v26.15.1-linux-%s.tar.gz\n", hex.EncodeToString(sum[:]), arch)
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			// 先写一部分再卡住，等取消信号。
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(archive)))
			w.Write(archive[:16])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if !once {
				once = true
				close(started)
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	prevBase := nodeMirrorBase
	nodeMirrorBase = srv.URL
	t.Cleanup(func() { nodeMirrorBase = prevBase })

	if err := m.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("下载请求未开始")
	}
	if !m.Cancel() {
		t.Fatal("Cancel 应报告已取消")
	}
	st := m.Status()
	if st.Job == nil || !st.Job.Cancelled || st.Job.Running {
		t.Fatalf("取消后任务状态 = %+v", st.Job)
	}
	if st.Installed || nodeVersionInstalled(renv, "26.15.1") {
		t.Fatal("取消后不应留下可用的安装版本")
	}
	if _, err := os.Stat(filepath.Join(nodeRuntimeRootFor(renv), ".tmp-node-26.15.1.tar.gz")); !os.IsNotExist(err) {
		t.Fatal("取消后应清理临时下载文件")
	}
	if m.Cancel() {
		t.Fatal("空闲时 Cancel 应返回 false")
	}
}

func TestDshStartAndCommandsRequireManagedNode(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	dataDir := t.TempDir()
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.DshVersion = "0.2.0"
	cfg.NodeVersion = ""
	initConfig(&cfg)
	// 造一份已安装的 dsh（脚本即可）：Start 会先过 dshBinPath，再检查托管 Node.js。
	bin := versionDshBinFor(&RuntimeEnv{DataDir: dataDir}, "0.2.0")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	renv := &RuntimeEnv{DataDir: dataDir, ConfigFile: filepath.Join(dataDir, "config.json"), Home: t.TempDir()}
	dsh := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	if err := dsh.Start(); err == nil || !strings.Contains(err.Error(), "Node.js runtime is not installed") {
		t.Fatalf("未安装托管 Node.js 时 Start 必须拒绝，实得 %v", err)
	}
	if _, err := dsh.runDshCmdTimeout(2*time.Second, "plugin", "--profile", "web", "list"); err == nil || !strings.Contains(err.Error(), "Node.js runtime is not installed") {
		t.Fatalf("未安装托管 Node.js 时命令必须拒绝，实得 %v", err)
	}
	// 服务器侧安装 dsh 版本同样必须拒绝（不回落系统 npm）。
	srv := newServerManager(renv, dsh, nil)
	if err := srv.Install("0.3.0-rc.2"); err == nil || !strings.Contains(err.Error(), "Node.js runtime is not installed") {
		t.Fatalf("未安装托管 Node.js 时安装 dsh 版本必须拒绝，实得 %v", err)
	}
}

func TestBuildEnvAndTerminalEnvPutManagedNodeFirst(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	dataDir := t.TempDir()
	nodeVersion := installFakeManagedNode(t, dataDir)
	fakeInstalledVersion(t, dataDir, "0.2.0")
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.DshVersion = "0.2.0"
	cfg.NodeVersion = nodeVersion
	initConfig(&cfg)

	renv := &RuntimeEnv{DataDir: dataDir, Path: "/usr/bin:/bin", Home: t.TempDir()}
	m := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	env := m.buildEnv()
	path, _ := envValue(env, "PATH")
	parts := strings.Split(path, ":")
	if len(parts) < 3 || parts[0] != managedNodeBinDirFor(renv) {
		t.Fatalf("buildEnv PATH 应以托管 node 的 bin 目录开头，实得 %q", path)
	}
	if !strings.Contains(path, runtimeBinDirFor(renv)) || !strings.Contains(path, versionBinDirFor(renv, "0.2.0")) {
		t.Fatalf("buildEnv PATH 缺少 runtime/bin 或 dsh 版本 bin: %q", path)
	}

	tenv := terminalEnv(renv, "")
	tpath := ""
	for _, e := range tenv {
		if strings.HasPrefix(e, "PATH=") {
			tpath = strings.TrimPrefix(e, "PATH=")
		}
	}
	tparts := strings.Split(tpath, ":")
	if len(tparts) < 3 || tparts[0] != managedNodeBinDirFor(renv) {
		t.Fatalf("terminalEnv PATH 应以托管 node 的 bin 目录开头，实得 %q", tpath)
	}
	if !strings.Contains(tpath, serverShimDirFor(renv)) {
		t.Fatalf("terminalEnv PATH 缺少 dsh 稳定入口目录: %q", tpath)
	}
}

func TestNodeRuntimeAPIHandlers(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg); resetNodeHeapCache() })
	dataDir := t.TempDir()
	nodeVersion := installFakeManagedNode(t, dataDir)
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.ProxyPort = 0
	cfg.NodeVersion = nodeVersion
	initConfig(&cfg)
	renv := &RuntimeEnv{DataDir: dataDir, ConfigFile: filepath.Join(dataDir, "config.json"), Home: t.TempDir()}
	m := &AdminMux{renv: renv, dsh: newTestDshManager(t.TempDir(), ""), auth: NewAuth(), boot: newBootState()}

	rec := httptest.NewRecorder()
	m.handleNodeRuntimeStatus(rec, httptest.NewRequest(http.MethodGet, "/api/runtime/node", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK   bool              `json:"ok"`
		Node NodeRuntimeStatus `json:"node"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析状态响应失败: %v", err)
	}
	if !resp.OK || !resp.Node.Installed || !resp.Node.Required || resp.Node.Version != nodeVersion || resp.Node.Series != "26" {
		t.Fatalf("node status = %+v", resp.Node)
	}
	// 删除生效版本：400（不是 409 —— 请求本身有问题）。
	body := strings.NewReader(`{"version":"` + nodeVersion + `"}`)
	rec = httptest.NewRecorder()
	m.handleNodeRuntimeDelete(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/node/delete", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("删除生效版本状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}
}

// 检查失败只附带在本次检查响应里，之后的状态快照不再显示旧错误。
func TestNodeRuntimeCheckErrorIsTransient(t *testing.T) {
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
	prevBase := nodeMirrorBase
	nodeMirrorBase = srv.URL
	t.Cleanup(func() { nodeMirrorBase = prevBase })

	rec := httptest.NewRecorder()
	m.handleNodeRuntimeCheck(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/node/check", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("check status code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK   bool              `json:"ok"`
		Node NodeRuntimeStatus `json:"node"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析检查响应失败: %v", err)
	}
	if resp.Node.CheckError == "" || resp.Node.CheckErrorRef == nil || resp.Node.CheckErrorRef.Code != "err_node_check_failed" {
		t.Fatalf("检查失败应在本次响应里带 CheckError/CheckErrorRef: %+v", resp.Node)
	}
	if st := m.nodeRuntime().Status(); st.CheckError != "" || st.CheckErrorRef != nil {
		t.Fatalf("状态快照不应回放旧检查错误: %+v", st)
	}
}

func TestSaveSettingsPreservesNodeVersion(t *testing.T) {
	prev := GetConfig()
	t.Cleanup(func() { initConfig(&prev) })
	dataDir := t.TempDir()
	nodeVersion := installFakeManagedNode(t, dataDir)
	cfg := defaultConfig()
	cfg.DshPort = closedPort(t)
	cfg.ProxyPort = closedPort(t)
	cfg.NodeVersion = nodeVersion
	initConfig(&cfg)
	m := &AdminMux{
		renv: &RuntimeEnv{DataDir: dataDir, ConfigFile: filepath.Join(dataDir, "config.json")},
		dsh:  newTestDshManager(t.TempDir(), ""),
		auth: NewAuth(),
		boot: newBootState(),
	}
	// 旧标签页拿过期快照保存设置：既不能清空也不能把生效版本改回旧值。
	for _, submitted := range []string{"", "26.1.0"} {
		code, resp := saveProxySettings(t, m, func(c *AppConfig) { c.NodeVersion = submitted })
		if code != http.StatusOK {
			t.Fatalf("保存设置失败: %d %v", code, resp)
		}
		if got := GetConfig().NodeVersion; got != nodeVersion {
			t.Fatalf("设置页提交 NodeVersion=%q 不得覆盖服务端生效版本，实得 %q", submitted, got)
		}
	}
}

// 平台没有下发 PATH（用户删掉 node 的 PATH 变量后可能整条 PATH 都没有）时，
// dsh 与终端的 PATH 仍必须包含 /usr/bin:/bin 等基础工具目录，否则 bash/sh 会 ENOENT；
// 同时托管 node 的 bin 必须仍在最前面，绝不回退到系统 node。
func TestSystemPathFallbackWhenPlatformPathMissing(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	dataDir := t.TempDir()
	nodeVersion := installFakeManagedNode(t, dataDir)
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.DshVersion = ""
	cfg.NodeVersion = nodeVersion
	initConfig(&cfg)

	renv := &RuntimeEnv{DataDir: dataDir, Home: t.TempDir(), Path: ""}
	m := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	path, _ := envValue(m.buildEnv(), "PATH")
	if !strings.HasPrefix(path, managedNodeBinDirFor(renv)+":") {
		t.Fatalf("buildEnv PATH 应以托管 node 开头，实得 %q", path)
	}
	for _, want := range []string{"/usr/bin", "/bin"} {
		if !strings.Contains(path, want) {
			t.Fatalf("buildEnv PATH 缺少系统兜底目录 %s: %q", want, path)
		}
	}

	tpath := ""
	for _, e := range terminalEnv(renv, "") {
		if strings.HasPrefix(e, "PATH=") {
			tpath = strings.TrimPrefix(e, "PATH=")
		}
	}
	if !strings.HasPrefix(tpath, managedNodeBinDirFor(renv)+":") {
		t.Fatalf("terminalEnv PATH 应以托管 node 开头，实得 %q", tpath)
	}
	for _, want := range []string{"/usr/bin", "/bin"} {
		if !strings.Contains(tpath, want) {
			t.Fatalf("terminalEnv PATH 缺少系统兜底目录 %s: %q", want, tpath)
		}
	}
	if got := withManagedRuntimePath(renv, ""); !strings.Contains(got, "/usr/bin") {
		t.Fatalf("withManagedRuntimePath(空 PATH) 应包含系统兜底目录，实得 %q", got)
	}
}

// pnpm 稳定软链必须指向 package.json 声明的 bin 目标 pnpm.mjs（有可执行位），
// 不能指向没有可执行位的兼容 shim pnpm.cjs —— 否则 dsh plugin-manager spawn
// `pnpm` 会 EACCES，表现为「执行插件列表失败: exit status 1」。
func TestPnpmShimTargetsExecutablePnpmMjs(t *testing.T) {
	dataDir := t.TempDir()
	installFakeManagedNode(t, dataDir)
	renv := &RuntimeEnv{DataDir: dataDir}
	target, err := os.Readlink(pnpmShimFor(renv))
	if err != nil {
		t.Fatalf("读取 pnpm 软链失败: %v", err)
	}
	want := filepath.Join("..", "pnpm", pnpmVersion, "node_modules", "pnpm", "bin", "pnpm.mjs")
	if target != want {
		t.Fatalf("pnpm 软链目标 = %q, want %q", target, want)
	}
	fi, err := os.Stat(pnpmCliFor(renv, pnpmVersion))
	if err != nil {
		t.Fatalf("stat pnpm.mjs 失败: %v", err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("pnpm.mjs 缺少可执行位: %v", fi.Mode())
	}
}
