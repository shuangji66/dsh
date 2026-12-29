package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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

func TestTagFromReleaseURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/cli/cli/releases/tag/v2.108.0":              "2.108.0",
		"https://gitlab.com/gitlab-org/cli/-/releases/v1.141.0":         "1.141.0",
		"https://gitlab.com/gitlab-org/cli/-/releases/v1.141.0?foo=bar": "1.141.0",
		"https://example.com/not-a-release":                             "",
		"https://github.com/cli/cli/releases/tag/latest":                "",
	}
	for u, want := range cases {
		if got := tagFromReleaseURL(u); got != want {
			t.Fatalf("tagFromReleaseURL(%q) = %q, want %q", u, got, want)
		}
	}
}

func TestPythonArtifactFromName(t *testing.T) {
	v, rel, ok := pythonArtifactFromName("cpython-3.14.11+20261215-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz", "x86_64", pythonSeries)
	if !ok || v != "3.14.11" || rel != "20261215" {
		t.Fatalf("解析结果 = %q %q %v", v, rel, ok)
	}
	for _, name := range []string{
		"cpython-3.13.1+20261215-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz",
		"cpython-3.14.11+20261215-aarch64-unknown-linux-gnu-install_only_stripped.tar.gz",
		"cpython-3.14.11+20261215-x86_64-unknown-linux-gnu-install_only.tar.gz",
		"python-3.14.11.tar.gz",
	} {
		if _, _, ok := pythonArtifactFromName(name, "x86_64", pythonSeries); ok {
			t.Fatalf("不应接受 %q", name)
		}
	}
}

// fakeToolArchive 生成只含一个可执行文件的 tar.gz（顶层目录任意）。
func fakeToolArchive(t *testing.T, topDir, binName, script string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name, body string, mode int64) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if topDir != "" {
		add(topDir+"/bin/"+binName, script, 0o755)
	} else {
		add("bin/"+binName, script, 0o755)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func waitToolJob(t *testing.T, m *OptionalRuntimeManager, tool string) *NodeInstallJob {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st := m.Status(tool)
		if st.Job != nil && !st.Job.Running {
			return st.Job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s 任务未在预期时间内结束: %+v", tool, m.Status(tool).Job)
	return nil
}

func setupOptionalToolsTest(t *testing.T) (*OptionalRuntimeManager, *RuntimeEnv, string) {
	t.Helper()
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.ProxyPort = 0
	cfg.NodeVersion = ""
	initConfig(&cfg)
	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	renv := &RuntimeEnv{DataDir: dataDir, ConfigFile: filepath.Join(dataDir, "config.json"), Home: t.TempDir()}
	if err := SaveConfig(renv, &cfg, false); err != nil {
		t.Fatal(err)
	}
	return newOptionalRuntimeManager(renv), renv, dataDir
}

func TestOptionalToolsGHInstallUpdateDelete(t *testing.T) {
	arch, err := optionalToolArch(toolGH)
	if err != nil {
		t.Skipf("不支持的架构: %v", err)
	}
	m, renv, _ := setupOptionalToolsTest(t)
	latest := "2.108.0"
	archives := map[string][]byte{
		"2.108.0": fakeToolArchive(t, "gh_2.108.0_linux_"+arch, "gh", "#!/bin/sh\necho 'gh version 2.108.0'\n"),
		"2.109.0": fakeToolArchive(t, "gh_2.109.0_linux_"+arch, "gh", "#!/bin/sh\necho 'gh version 2.109.0'\n"),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v"+latest, http.StatusFound)
		case strings.HasSuffix(r.URL.Path, "_checksums.txt"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			// releases/download/v<ver>/gh_<ver>_checksums.txt
			if len(parts) < 4 {
				http.NotFound(w, r)
				return
			}
			v := strings.TrimPrefix(parts[2], "v")
			data, ok := archives[v]
			if !ok {
				http.NotFound(w, r)
				return
			}
			sum := sha256.Sum256(data)
			fmt.Fprintf(w, "%s  gh_%s_linux_%s.tar.gz\n", hex.EncodeToString(sum[:]), v, arch)
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) < 4 {
				http.NotFound(w, r)
				return
			}
			v := strings.TrimPrefix(parts[2], "v")
			data, ok := archives[v]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	prevLatest, prevBase := ghLatestURL, ghReleaseBase
	ghLatestURL = srv.URL + "/releases/latest"
	ghReleaseBase = srv.URL + "/releases/download"
	t.Cleanup(func() { ghLatestURL, ghReleaseBase = prevLatest, prevBase })

	if err := m.Check(toolGH); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if st := m.Status(toolGH); st.Latest != "2.108.0" || st.Installed {
		t.Fatalf("检查后状态 = %+v", st)
	}
	if err := m.Install(toolGH); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if job := waitToolJob(t, m, toolGH); job.Phase != "done" || job.Error != "" {
		t.Fatalf("安装终态异常: %+v", job)
	}
	st := m.Status(toolGH)
	if !st.Installed || st.Version != "2.108.0" {
		t.Fatalf("安装后状态 = %+v", st)
	}
	bin := toolBinaryFor(renv, toolGH)
	if fi, err := os.Stat(bin); err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("gh 二进制不可用: %v", err)
	}
	if dir := toolBinDirFor(renv, toolGH); dir == "" {
		t.Fatal("装好后应返回 gh 的 PATH 目录")
	}
	if err := m.Install(toolGH); err == nil {
		t.Fatal("已安装后 Install 应拒绝")
	}
	if err := m.Update(toolGH); err == nil {
		t.Fatal("已是最新时 Update 应拒绝")
	}

	// 出现新版本 → 更新。
	latest = "2.109.0"
	if err := m.Check(toolGH); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if st := m.Status(toolGH); st.Latest != "2.109.0" || !st.UpdateAvailable {
		t.Fatalf("检查更新后状态 = %+v", st)
	}
	if err := m.Update(toolGH); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if job := waitToolJob(t, m, toolGH); job.Phase != "done" {
		t.Fatalf("更新终态异常: %+v", job)
	}
	if st := m.Status(toolGH); st.Version != "2.109.0" || st.UpdateAvailable {
		t.Fatalf("更新后状态 = %+v", st)
	}

	// 卸载：配置目录保留（不存在也算通过），二进制与状态清除。
	if err := os.MkdirAll(toolConfigDirFor(renv, toolGH), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(toolGH); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if st := m.Status(toolGH); st.Installed || st.Version != "" {
		t.Fatalf("卸载后状态 = %+v", st)
	}
	if _, err := os.Stat(toolConfigDirFor(renv, toolGH)); err != nil {
		t.Fatalf("卸载不应删除 gh 登录配置目录: %v", err)
	}
	if err := m.Delete(toolGH); err == nil {
		t.Fatal("重复卸载应拒绝")
	}
}

func TestOptionalToolsPythonInstallAndPath(t *testing.T) {
	arch, err := optionalToolArch(toolPython)
	if err != nil {
		t.Skipf("不支持的架构: %v", err)
	}
	m, renv, _ := setupOptionalToolsTest(t)
	const pyVer = "3.14.11"
	const release = "20261215"
	filename := fmt.Sprintf("cpython-%s+%s-%s-unknown-linux-gnu-install_only_stripped.tar.gz", pyVer, release, arch)
	script := "#!/bin/sh\nif [ \"$1\" = \"-V\" ]; then echo 'Python " + pyVer + "'; exit 0; fi\nexit 0\n"
	// python-build-standalone 的顶层目录是 python/（解包时剥掉一层）。
	archive := fakeToolArchive(t, "python", "python3", script)
	sum := sha256.Sum256(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			json.NewEncoder(w).Encode([]map[string]string{{"name": release + "/", "url": "http://" + r.Host + "/" + release + "/"}})
		case "/" + release + "/":
			json.NewEncoder(w).Encode([]map[string]string{{"name": filename, "url": "http://" + r.Host + "/" + release + "/" + filename}})
		case "/" + release + "/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), filename)
		case "/" + release + "/" + filename:
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	prevBase := pythonBuildBase
	pythonBuildBase = srv.URL
	t.Cleanup(func() { pythonBuildBase = prevBase })

	if err := m.Check(toolPython); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if st := m.Status(toolPython); st.Latest != pyVer {
		t.Fatalf("Python 最新版本 = %q, want %q", st.Latest, pyVer)
	}
	if err := m.Install(toolPython); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if job := waitToolJob(t, m, toolPython); job.Phase != "done" {
		t.Fatalf("Python 安装终态异常: %+v", job)
	}
	st := m.Status(toolPython)
	if !st.Installed || st.Version != pyVer || st.SizeBytes <= 0 {
		t.Fatalf("Python 安装后状态 = %+v", st)
	}
	target, err := os.Readlink(pythonCurrentLinkFor(renv))
	if err != nil || target != filepath.Join("versions", pyVer) {
		t.Fatalf("current 软链 = %q, %v", target, err)
	}
	if dir := toolBinDirFor(renv, toolPython); dir != pythonBinDirFor(renv) {
		t.Fatalf("Python PATH 目录 = %q, want %q", dir, pythonBinDirFor(renv))
	}
	if err := m.Delete(toolPython); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if m.Status(toolPython).Installed {
		t.Fatal("卸载后 Python 应显示未安装")
	}
}

func TestRuntimeToolsAPIAndEnv(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg) })
	dataDir := t.TempDir()
	nodeVersion := installFakeManagedNode(t, dataDir)
	cfg := defaultConfig()
	cfg.DshPort = 0
	cfg.ProxyPort = 0
	cfg.NodeVersion = nodeVersion
	initConfig(&cfg)
	renv := &RuntimeEnv{DataDir: dataDir, ConfigFile: filepath.Join(dataDir, "config.json"), Home: t.TempDir()}

	// 造一个已安装的 gh（直接写状态与二进制）。
	bin := toolBinaryFor(renv, toolGH)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho gh version 2.108.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeToolState(renv, toolGH, optionalToolState{Version: "2.108.0", Latest: "2.109.0"}); err != nil {
		t.Fatal(err)
	}

	m := &AdminMux{renv: renv, dsh: newTestDshManager(t.TempDir(), ""), auth: NewAuth(), boot: newBootState()}
	rec := httptest.NewRecorder()
	m.handleRuntimeToolsStatus(rec, httptest.NewRequest(http.MethodGet, "/api/runtime/tools", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK    bool                 `json:"ok"`
		Tools []OptionalToolStatus `json:"tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(resp.Tools) != 3 {
		t.Fatalf("应返回 3 个可选工具，实得 %d", len(resp.Tools))
	}
	gh := resp.Tools[0]
	if gh.Tool != toolGH || !gh.Installed || gh.Version != "2.108.0" || !gh.UpdateAvailable || gh.Required {
		t.Fatalf("gh 状态 = %+v", gh)
	}
	// 未知工具：400。
	rec = httptest.NewRecorder()
	m.handleRuntimeToolAction(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/tools/nope/install", nil), "/api/runtime/tools/nope/install")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("未知工具状态码 = %d", rec.Code)
	}

	// PATH 应包含已装的 gh 与登录配置目录。
	dsh := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	path, _ := envValue(dsh.buildEnv(), "PATH")
	if !strings.Contains(path, filepath.Join(toolRootFor(renv, toolGH), "bin")) {
		t.Fatalf("buildEnv PATH 缺少 gh 目录: %q", path)
	}
	if v, ok := envValue(dsh.buildEnv(), "GH_CONFIG_DIR"); !ok || v != toolConfigDirFor(renv, toolGH) {
		t.Fatalf("GH_CONFIG_DIR = %q (存在=%v)", v, ok)
	}
	tpath := ""
	for _, e := range terminalEnv(renv, "") {
		if strings.HasPrefix(e, "PATH=") {
			tpath = strings.TrimPrefix(e, "PATH=")
		}
	}
	if !strings.Contains(tpath, filepath.Join(toolRootFor(renv, toolGH), "bin")) {
		t.Fatalf("terminalEnv PATH 缺少 gh 目录: %q", tpath)
	}
}

// 检查失败的临时网络错误只属于本次检查：不写 state.json、不在状态快照里回放，
// 旧版本留下的 checkError 也不再显示。
func TestRuntimeToolsCheckErrorIsTransient(t *testing.T) {
	m, renv, _ := setupOptionalToolsTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	prevGH, prevBase, prevGlab, prevPy := ghLatestURL, ghReleaseBase, glabLatestURLs, pythonBuildBase
	ghLatestURL = srv.URL + "/releases/latest"
	ghReleaseBase = srv.URL + "/releases/download"
	glabLatestURLs = []string{srv.URL + "/releases/latest"}
	pythonBuildBase = srv.URL
	t.Cleanup(func() {
		ghLatestURL, ghReleaseBase, glabLatestURLs, pythonBuildBase = prevGH, prevBase, prevGlab, prevPy
	})

	// 检查接口的响应带本次错误（含 i18n code）。
	admin := &AdminMux{renv: renv}
	rec := httptest.NewRecorder()
	admin.handleRuntimeToolsCheck(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/tools/check", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("check status code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK    bool                 `json:"ok"`
		Tools []OptionalToolStatus `json:"tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析检查响应失败: %v", err)
	}
	if len(resp.Tools) != len(optionalToolsOrder) {
		t.Fatalf("应返回 %d 个工具，实得 %d", len(optionalToolsOrder), len(resp.Tools))
	}
	for _, st := range resp.Tools {
		if st.CheckError == "" || st.CheckErrorRef == nil || st.CheckErrorRef.Code != "err_tool_check_failed" {
			t.Fatalf("%s 检查失败应在本次响应里带 CheckError/CheckErrorRef: %+v", st.Tool, st)
		}
	}

	// 普通状态快照（进入运行时页时读的）不再带旧错误，磁盘也不留 checkError。
	for _, st := range m.Statuses() {
		if st.CheckError != "" || st.CheckErrorRef != nil {
			t.Fatalf("%s 状态快照不应回放旧检查错误: %+v", st.Tool, st)
		}
		if b, err := os.ReadFile(toolStatePathFor(renv, st.Tool)); err == nil && strings.Contains(string(b), "checkError") {
			t.Fatalf("%s 的 state.json 不应持久化 checkError: %s", st.Tool, b)
		}
	}

	// 旧版本写进 state.json 的 checkError 同样被忽略。
	legacyPath := toolStatePathFor(renv, toolGH)
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, []byte(`{"version":"2.108.0","latest":"2.109.0","checkError":"Get \"https://github.com/cli/cli/releases/latest\": EOF"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(toolGH); st.CheckError != "" || st.CheckErrorRef != nil {
		t.Fatalf("旧 state.json 里的 checkError 不应回放: %+v", st)
	}
}

func TestToolAuthStatusParsing(t *testing.T) {
	m, renv, _ := setupOptionalToolsTest(t)

	// gh：已登录，解析出 host / account。
	ghBin := toolBinaryFor(renv, toolGH)
	if err := os.MkdirAll(filepath.Dir(ghBin), 0o755); err != nil {
		t.Fatal(err)
	}
	ghScript := "#!/bin/sh\ncat <<'OUT'\ngithub.com\n  ✓ Logged in to github.com account octocat (keyring)\nOUT\nexit 0\n"
	if err := os.WriteFile(ghBin, []byte(ghScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeToolState(renv, toolGH, optionalToolState{Version: "2.108.0"}); err != nil {
		t.Fatal(err)
	}
	gh := m.AuthStatus(toolGH)
	if !gh.Installed || !gh.LoggedIn || gh.Host != "github.com" || gh.Account != "octocat" || gh.Error != "" {
		t.Fatalf("gh 登录状态 = %+v", gh)
	}

	// glab：未登录（退出码 1 属于正常「未登录」，不应报 Error）。
	glabBin := toolBinaryFor(renv, toolGlab)
	if err := os.MkdirAll(filepath.Dir(glabBin), 0o755); err != nil {
		t.Fatal(err)
	}
	glabScript := "#!/bin/sh\necho 'No hosts configured'\nexit 1\n"
	if err := os.WriteFile(glabBin, []byte(glabScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeToolState(renv, toolGlab, optionalToolState{Version: "1.141.0"}); err != nil {
		t.Fatal(err)
	}
	glab := m.AuthStatus(toolGlab)
	if !glab.Installed || glab.LoggedIn || glab.Error != "" {
		t.Fatalf("glab 登录状态 = %+v", glab)
	}
	// 未安装的 python 不参与登录状态。
	if all := m.AuthStatuses(); len(all) != 2 || all[0].Tool != toolGH || all[1].Tool != toolGlab {
		t.Fatalf("AuthStatuses = %+v", all)
	}
}

// installFakeAuthTool 写一个假 gh/glab 二进制：按子命令模拟 login / status / logout，
// 并把收到的参数、stdin 令牌与配置目录写进 stateDir 供断言。
func installFakeAuthTool(t *testing.T, renv *RuntimeEnv, tool, script string) string {
	t.Helper()
	bin := toolBinaryFor(renv, tool)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeToolState(renv, tool, optionalToolState{Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	return bin
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return string(b)
}

func TestToolTokenLoginAndLogoutGH(t *testing.T) {
	m, renv, _ := setupOptionalToolsTest(t)
	stateDir := t.TempDir()
	script := `#!/bin/sh
STATE="` + stateDir + `"
case "$1 $2" in
  "auth login")
    cat > "$STATE/token"
    printf '%s\n' "$@" > "$STATE/login_args"
    printf '%s' "$GH_CONFIG_DIR" > "$STATE/gh_config_dir"
    touch "$STATE/logged_in"
    echo "Logged in"
    exit 0
    ;;
  "auth status")
    if [ -f "$STATE/logged_in" ]; then
      echo "github.com"
      echo "  ✓ Logged in to github.com account octocat (keyring)"
      exit 0
    fi
    echo "You are not logged into any GitHub hosts."
    exit 1
    ;;
  "auth logout")
    printf '%s\n' "$@" > "$STATE/logout_args"
    rm -f "$STATE/logged_in"
    exit 0
    ;;
esac
exit 1
`
	installFakeAuthTool(t, renv, toolGH, script)

	const secret = "ghp_supersecret_token"
	st, err := m.LoginWithToken(toolGH, secret, "github.com")
	if err != nil {
		t.Fatalf("LoginWithToken: %v", err)
	}
	if !st.LoggedIn || st.Host != "github.com" || st.Account != "octocat" {
		t.Fatalf("登录后状态 = %+v", st)
	}
	if got := readFileString(t, filepath.Join(stateDir, "token")); got != secret+"\n" {
		t.Fatalf("stdin 令牌 = %q", got)
	}
	args := readFileString(t, filepath.Join(stateDir, "login_args"))
	for _, want := range []string{"--with-token", "--hostname", "github.com", "--git-protocol", "https", "--insecure-storage"} {
		if !strings.Contains(args, want) {
			t.Fatalf("gh 登录参数缺少 %q: %q", want, args)
		}
	}
	if strings.Contains(args, secret) {
		t.Fatalf("令牌不得出现在 argv 中: %q", args)
	}
	if got := readFileString(t, filepath.Join(stateDir, "gh_config_dir")); got != toolConfigDirFor(renv, toolGH) {
		t.Fatalf("GH_CONFIG_DIR = %q", got)
	}

	st, err = m.Logout(toolGH, "github.com")
	if err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if st.LoggedIn {
		t.Fatalf("退出登录后仍显示已登录: %+v", st)
	}
	logoutArgs := readFileString(t, filepath.Join(stateDir, "logout_args"))
	for _, want := range []string{"--hostname", "github.com", "--no-revoke"} {
		if !strings.Contains(logoutArgs, want) {
			t.Fatalf("gh 退出参数缺少 %q: %q", want, logoutArgs)
		}
	}

	// 空令牌 / 非法主机名 / 未安装都要给出带 code 的错误。
	if _, err := m.LoginWithToken(toolGH, "  ", ""); err == nil {
		t.Fatal("空令牌应报错")
	} else if msg, ok := uiMsgOf(err); !ok || msg.Code != "err_tool_token_required" {
		t.Fatalf("空令牌错误 = %v (%+v)", err, msg)
	}
	if _, err := m.LoginWithToken(toolGH, secret, "bad host"); err == nil {
		t.Fatal("非法主机名应报错")
	} else if msg, ok := uiMsgOf(err); !ok || msg.Code != "err_tool_host_invalid" {
		t.Fatalf("非法主机名错误 = %v (%+v)", err, msg)
	}
	fresh := newOptionalRuntimeManager(renv)
	if err := os.Remove(toolBinaryFor(renv, toolGH)); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.LoginWithToken(toolGH, secret, ""); err == nil {
		t.Fatal("未安装时应拒绝登录")
	} else if msg, ok := uiMsgOf(err); !ok || msg.Code != "err_tool_missing" {
		t.Fatalf("未安装错误 = %v (%+v)", err, msg)
	}
}

func TestToolTokenLoginRedactsToken(t *testing.T) {
	m, renv, _ := setupOptionalToolsTest(t)
	// 模拟子进程把令牌原样回显到输出里：错误文案与日志都不得带出令牌。
	script := `#!/bin/sh
cat > /dev/null
echo "error validating token ghp_leakme_12345: bad credentials"
exit 1
`
	installFakeAuthTool(t, renv, toolGH, script)
	_, err := m.LoginWithToken(toolGH, "ghp_leakme_12345", "")
	if err == nil {
		t.Fatal("登录失败应返回错误")
	}
	if strings.Contains(err.Error(), "ghp_leakme_12345") {
		t.Fatalf("错误文案泄露了令牌: %v", err)
	}
	if !strings.Contains(err.Error(), "***") || !strings.Contains(err.Error(), "bad credentials") {
		t.Fatalf("错误文案应保留脱敏后的命令输出: %v", err)
	}
	msg, ok := uiMsgOf(err)
	if !ok || msg.Code != "err_tool_login_failed" {
		t.Fatalf("错误 code = %+v (ok=%v)", msg, ok)
	}
	for _, v := range msg.Params {
		if strings.Contains(v, "ghp_leakme_12345") {
			t.Fatalf("错误参数泄露了令牌: %+v", msg.Params)
		}
	}
}

func TestToolTokenLoginAndLogoutGlab(t *testing.T) {
	m, renv, _ := setupOptionalToolsTest(t)
	stateDir := t.TempDir()
	script := `#!/bin/sh
STATE="` + stateDir + `"
case "$1 $2" in
  "auth login")
    cat > "$STATE/token"
    printf '%s\n' "$@" > "$STATE/login_args"
    printf '%s' "$GLAB_CONFIG_DIR" > "$STATE/glab_config_dir"
    if grep -q '^glpat-good' "$STATE/token"; then
      touch "$STATE/logged_in"
    fi
    echo "Stored your credentials in the configuration file."
    exit 0
    ;;
  "auth status")
    if [ -f "$STATE/logged_in" ]; then
      echo "gitlab.com"
      echo "  ✓ Logged in to gitlab.com as alice (/config.yml)"
      exit 0
    fi
    echo "No hosts configured"
    exit 1
    ;;
  "auth logout")
    printf '%s\n' "$@" > "$STATE/logout_args"
    rm -f "$STATE/logged_in"
    exit 0
    ;;
esac
exit 1
`
	installFakeAuthTool(t, renv, toolGlab, script)

	st, err := m.LoginWithToken(toolGlab, "glpat-good-token", "")
	if err != nil {
		t.Fatalf("glab LoginWithToken: %v", err)
	}
	if !st.LoggedIn || st.Host != "gitlab.com" || st.Account != "alice" {
		t.Fatalf("glab 登录后状态 = %+v", st)
	}
	args := readFileString(t, filepath.Join(stateDir, "login_args"))
	if !strings.Contains(args, "--stdin") || strings.Contains(args, "--token") {
		t.Fatalf("glab 应经 --stdin 传令牌，不能走 --token: %q", args)
	}
	if !strings.Contains(args, "--hostname") || !strings.Contains(args, "gitlab.com") {
		t.Fatalf("glab 登录参数缺少主机名: %q", args)
	}
	if got := readFileString(t, filepath.Join(stateDir, "token")); got != "glpat-good-token\n" {
		t.Fatalf("glab stdin 令牌 = %q", got)
	}

	st, err = m.Logout(toolGlab, "")
	if err != nil {
		t.Fatalf("glab Logout: %v", err)
	}
	if st.LoggedIn {
		t.Fatalf("glab 退出登录后仍显示已登录: %+v", st)
	}

	// glab 遇到无效令牌仍会写入配置：复核未登录后要清掉坏凭据并报错。
	if err := os.Remove(filepath.Join(stateDir, "logout_args")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoginWithToken(toolGlab, "glpat-bad", ""); err == nil {
		t.Fatal("glab 无效令牌应报错")
	} else if msg, ok := uiMsgOf(err); !ok || msg.Code != "err_tool_login_failed" {
		t.Fatalf("glab 无效令牌错误 = %v (%+v)", err, msg)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "logout_args")); err != nil {
		t.Fatalf("glab 无效令牌登录后应执行 logout 清理: %v", err)
	}
}

func TestRuntimeToolAuthAPI(t *testing.T) {
	_, renv, _ := setupOptionalToolsTest(t)
	stateDir := t.TempDir()
	script := `#!/bin/sh
STATE="` + stateDir + `"
case "$1 $2" in
  "auth login")
    cat > /dev/null
    touch "$STATE/logged_in"
    exit 0
    ;;
  "auth status")
    if [ -f "$STATE/logged_in" ]; then
      echo "  ✓ Logged in to github.com account octocat (keyring)"
      exit 0
    fi
    exit 1
    ;;
  "auth logout")
    rm -f "$STATE/logged_in"
    exit 0
    ;;
esac
exit 1
`
	installFakeAuthTool(t, renv, toolGH, script)
	admin := &AdminMux{renv: renv, dsh: newTestDshManager(t.TempDir(), ""), auth: NewAuth(), boot: newBootState()}

	const secret = "ghp_api_secret_999"
	body := strings.NewReader(`{"token":"` + secret + `","hostname":"github.com"}`)
	rec := httptest.NewRecorder()
	admin.handleRuntimeToolAction(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/tools/gh/login", body), "/api/runtime/tools/gh/login")
	if rec.Code != http.StatusOK {
		t.Fatalf("登录接口状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("响应不应回显令牌: %s", rec.Body.String())
	}
	var resp struct {
		OK   bool           `json:"ok"`
		Auth ToolAuthStatus `json:"auth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析登录响应失败: %v", err)
	}
	if !resp.OK || !resp.Auth.LoggedIn || resp.Auth.Account != "octocat" {
		t.Fatalf("登录响应 = %+v", resp)
	}

	rec = httptest.NewRecorder()
	admin.handleRuntimeToolAction(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/tools/gh/logout", strings.NewReader(`{"hostname":"github.com"}`)), "/api/runtime/tools/gh/logout")
	if rec.Code != http.StatusOK {
		t.Fatalf("退出登录接口状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析退出响应失败: %v", err)
	}
	if resp.Auth.LoggedIn {
		t.Fatalf("退出登录后仍显示已登录: %+v", resp)
	}

	// python 不支持登录 / 退出登录。
	rec = httptest.NewRecorder()
	admin.handleRuntimeToolAction(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/tools/python/login", strings.NewReader(`{"token":"x"}`)), "/api/runtime/tools/python/login")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "err_tool_auth_unsupported") {
		t.Fatalf("python 登录应被拒绝: %d %s", rec.Code, rec.Body.String())
	}
	// 非法 JSON → 400。
	rec = httptest.NewRecorder()
	admin.handleRuntimeToolAction(rec, httptest.NewRequest(http.MethodPost, "/api/runtime/tools/gh/login", strings.NewReader("{")), "/api/runtime/tools/gh/login")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 JSON 状态码 = %d", rec.Code)
	}
}
