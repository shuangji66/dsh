package main

// mcp_runtime_api.go —— 内置运行时 MCP（harness mcp-runtime）的主进程侧接口与
// 自定义运行时管理接口，以及内置 MCP 行的注入。
//
//	GET  /api/runtime/custom             自定义运行时列表（运行时页）
//	POST /api/runtime/custom/delete      删除自定义运行时（运行时页）
//	POST /api/internal/runtimes/list     MCP runtime_list（仅 Bearer 内部 token）
//	POST /api/internal/runtimes/register MCP runtime_register（仅 Bearer 内部 token）
//
// 内置 MCP 行 `mcp-server-harness-runtime` 由控制台启动时 ensure，指向当前 harness
// 可执行文件（`harness mcp-runtime`）；它通过本机 admin unix socket 调上面两个内部
// 接口，token 放在数据目录下 0600 的 mcp-runtime.token 里，不写进 patch。

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	builtinRuntimeMcpRowID      = "mcp-server-harness-runtime"
	builtinRuntimeMcpServerName = "harness-runtime"
	builtinBrowserMcpRowID      = "mcp-server-harness-browser"
	builtinBrowserMcpServerName = "harness-browser"
	mcpRuntimeTokenFileName     = "mcp-runtime.token"
)

func isBuiltinMcpRowID(id string) bool {
	return id == builtinRuntimeMcpRowID || id == builtinBrowserMcpRowID
}

// errMcpProfileNotReady 表示 dsh 的 web profile 还没生成（刚重置插件或首次启动），
// 调用方应稍后重试注入内置行。
var errMcpProfileNotReady = errors.New("dsh web profile is not ready")

func mcpRuntimeTokenPath(renv *RuntimeEnv) string {
	dir := ""
	if renv != nil && renv.DataDir != "" {
		dir = renv.DataDir
	} else {
		dir = dataDirFromEnv()
	}
	return filepath.Join(dir, mcpRuntimeTokenFileName)
}

// ensureMcpRuntimeToken 读取或生成内置 MCP 用的内部 token（0600 落盘）。
func ensureMcpRuntimeToken(renv *RuntimeEnv) (string, error) {
	path := mcpRuntimeTokenPath(renv)
	if raw, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(raw)); len(token) >= 32 {
			_ = os.Chmod(path, 0o600)
			return token, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	if err := writeFileAtomicMode(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	return token, nil
}

func readMcpRuntimeToken(renv *RuntimeEnv) (string, error) {
	raw, err := os.ReadFile(mcpRuntimeTokenPath(renv))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func (m *AdminMux) internalRuntimeAuthorized(r *http.Request) bool {
	token, err := readMcpRuntimeToken(m.renv)
	if err != nil || token == "" {
		return false
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func writeCustomRuntimeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errCustomRuntimeBadRequest):
		detail := strings.TrimSpace(strings.TrimPrefix(err.Error(), errCustomRuntimeBadRequest.Error()+":"))
		writeErrU(w, http.StatusBadRequest, "err_custom_runtime_invalid", "自定义运行时参数不合法：%s", "detail", detail)
	case errors.Is(err, errCustomRuntimeAlreadyInstalled):
		writeErrU(w, http.StatusConflict, "err_custom_runtime_exists", "该自定义运行时版本已存在，如需覆盖请传 force=true")
	case errors.Is(err, errCustomRuntimeNotFound):
		writeErrU(w, http.StatusNotFound, "err_custom_runtime_not_found", "自定义运行时不存在")
	default:
		writeErrU(w, http.StatusInternalServerError, "err_custom_runtime_failed", "自定义运行时操作失败：%s", "detail", err.Error())
	}
}

func (m *AdminMux) handleCustomRuntimeList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{
		"ok":     true,
		"custom": m.customRuntime().List(),
		"binDir": customRuntimeBinDirFor(m.renv),
	})
}

func (m *AdminMux) handleCustomRuntimeDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeErrU(w, http.StatusBadRequest, "err_bad_request", "Malformed request: %s", "detail", err.Error())
		return
	}
	if err := m.customRuntime().Remove(body.Name); err != nil {
		writeCustomRuntimeErr(w, err)
		return
	}
	logInfo("runtime: removed custom runtime %s", strings.TrimSpace(body.Name))
	writeJSON(w, map[string]interface{}{
		"ok":     true,
		"custom": m.customRuntime().List(),
	})
}

func (m *AdminMux) internalRuntimeListPayload() map[string]interface{} {
	toolchain := map[string]interface{}{}
	builtin := make([]map[string]interface{}, 0, 1+len(optionalToolsOrder))

	nodeVersion := selectedNodeVersionFor(m.renv)
	nodeInfo := map[string]interface{}{
		"installed": nodeVersion != "",
		"version":   nodeVersion,
	}
	if nodeVersion != "" {
		nodeInfo["bin"] = nodeBinFor(m.renv, nodeVersion)
		nodeInfo["bin_dir"] = managedNodeBinDirFor(m.renv)
		nodeInfo["npm"] = filepath.Join(managedNodeBinDirFor(m.renv), "npm")
		nodeInfo["npm_cli"] = nodeNpmCliFor(m.renv, nodeVersion)
		if pnpm := managedPnpmCliFor(m.renv); pnpm != "" {
			nodeInfo["pnpm"] = pnpm
		}
	}
	toolchain["node"] = nodeInfo
	builtin = append(builtin, map[string]interface{}{
		"id":        "node",
		"version":   nodeVersion,
		"installed": nodeVersion != "",
		"required":  true,
	})

	for _, tool := range optionalToolsOrder {
		st := m.optionalRuntime().Status(tool)
		info := map[string]interface{}{
			"installed": st.Installed,
			"version":   st.Version,
		}
		if dir := toolBinDirFor(m.renv, tool); dir != "" {
			info["bin_dir"] = dir
		}
		if tool == toolPython {
			info["python"] = pythonBinFor(m.renv)
		} else {
			info["bin"] = toolBinaryFor(m.renv, tool)
		}
		toolchain[tool] = info
		builtin = append(builtin, map[string]interface{}{
			"id":        tool,
			"version":   st.Version,
			"installed": st.Installed,
			"required":  false,
		})
	}
	browserStatus := m.browserRuntime().Status()
	toolchain["browser"] = map[string]interface{}{
		"installed":      browserStatus.Installed,
		"version":        browserStatus.Version,
		"kernel_version": browserStatus.KernelVersion,
		"available":      browserStatus.Available,
		"problem":        browserStatus.Problem,
	}
	builtin = append(builtin, map[string]interface{}{
		"id":        "browser",
		"version":   browserStatus.Version,
		"installed": browserStatus.Installed,
		"required":  false,
	})
	toolchain["npm_registry"] = selectedNpmMirror().URL
	return map[string]interface{}{
		"builtin":   builtin,
		"toolchain": toolchain,
		"custom":    m.customRuntime().List(),
		"bin_dir":   customRuntimeBinDirFor(m.renv),
	}
}

func (m *AdminMux) handleInternalRuntimeList(w http.ResponseWriter, r *http.Request) {
	if !m.internalRuntimeAuthorized(r) {
		writeErr(w, "unauthorized", http.StatusForbidden)
		return
	}
	writeJSON(w, m.internalRuntimeListPayload())
}

func (m *AdminMux) handleInternalRuntimeRegister(w http.ResponseWriter, r *http.Request) {
	if !m.internalRuntimeAuthorized(r) {
		writeErr(w, "unauthorized", http.StatusForbidden)
		return
	}
	var req customRuntimeRegisterRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeErrU(w, http.StatusBadRequest, "err_bad_request", "Malformed request: %s", "detail", err.Error())
		return
	}
	view, err := m.customRuntime().Register(req)
	if err != nil {
		writeCustomRuntimeErr(w, err)
		return
	}
	logInfo("runtime: registered custom runtime %s@%s", view.Name, view.Version)
	writeJSON(w, view)
}

// --- 内置 MCP 行注入 ---

func selfExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = real
	}
	return filepath.Abs(exe)
}

func builtinMcpConfigMap(renv *RuntimeEnv, serverName, arg string, withAdminSock bool) (map[string]interface{}, error) {
	exe, err := selfExecutablePath()
	if err != nil {
		return nil, err
	}
	dataDir := ""
	if renv != nil && renv.DataDir != "" {
		dataDir = renv.DataDir
	} else {
		dataDir = dataDirFromEnv()
	}
	if dataDir == "" {
		return nil, errors.New("data directory is unknown")
	}
	env := map[string]interface{}{"HARNESS_DATA_DIR": dataDir}
	if withAdminSock {
		adminSock := ""
		if renv != nil {
			adminSock = renv.AdminSock
		}
		env["HARNESS_ADMIN_SOCK"] = adminSock
	}
	return map[string]interface{}{
		"serverName": serverName,
		"transport":  "stdio",
		"command":    exe,
		"args":       []interface{}{arg},
		"env":        env,
	}, nil
}

func builtinRuntimeMcpConfigMap(renv *RuntimeEnv) (map[string]interface{}, error) {
	return builtinMcpConfigMap(renv, builtinRuntimeMcpServerName, "mcp-runtime", true)
}

func builtinRuntimeMcpConfigNode(cfg map[string]interface{}) (*yaml.Node, error) {
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	add := func(k string, v interface{}) error {
		vn, err := yamlNodeFromAny(v)
		if err != nil {
			return err
		}
		node.Content = append(node.Content, yamlStringNode(k), vn)
		return nil
	}
	if err := add("serverName", cfg["serverName"]); err != nil {
		return nil, err
	}
	if err := add("transport", cfg["transport"]); err != nil {
		return nil, err
	}
	if err := add("command", cfg["command"]); err != nil {
		return nil, err
	}
	if err := add("args", cfg["args"]); err != nil {
		return nil, err
	}
	if err := add("env", cfg["env"]); err != nil {
		return nil, err
	}
	return node, nil
}

// ensureBuiltinMcpRow 确保 profile patch 里有指定的内置 MCP 行；内容与当前
// harness 路径/数据目录一致时不动文件。dsh 的 web profile 还没生成时返回
// errMcpProfileNotReady，由调用方稍后重试。
//
// defaultDisabled=true 时，仅在首次创建、且没有任何启停覆盖项时写一条
// disabled: true（默认关闭）；之后不再改用户的启停选择。
func ensureBuiltinMcpRow(renv *RuntimeEnv, rowID string, desired map[string]interface{}, defaultDisabled bool, label string) error {
	_, profilePatch, homePatch, _, ok := mcpPathsFor(renv)
	if !ok {
		return nil
	}
	profileDir := filepath.Dir(profilePatch)
	if _, err := os.Stat(filepath.Join(profileDir, "package.json")); err != nil {
		if os.IsNotExist(err) {
			return errMcpProfileNotReady
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(homePatch), 0o755); err != nil {
		return err
	}
	releaseProfile, err := mcpAcquireFileLock(filepath.Join(profileDir, "package.json"), mcpPatchLockWait)
	if err != nil {
		return err
	}
	defer releaseProfile()
	releaseHome, err := mcpAcquireFileLock(homePatch, mcpPatchLockWait)
	if err != nil {
		return err
	}
	defer releaseHome()

	profile, err := mcpLoadPatchFile(profilePatch)
	if err != nil {
		return err
	}
	home, err := mcpLoadPatchFile(homePatch)
	if err != nil {
		return err
	}
	hidx := mcpIndexPatch(home)
	if hidx.inserts[rowID] != nil {
		// home patch 自己声明了同名行（优先级更高），不覆盖。
		return nil
	}
	pidx := mcpIndexPatch(profile)
	row := pidx.inserts[rowID]
	changed := false
	if row == nil {
		cfgNode, err := builtinRuntimeMcpConfigNode(desired)
		if err != nil {
			return err
		}
		mcpAppendInsertRow(profile.seq, rowID, cfgNode)
		changed = true
		if defaultDisabled && mcpFindOverrideItem(profile.seq, rowID) == nil {
			mcpAppendOverride(profile.seq, rowID, true)
		}
	} else {
		existingNode := yamlMapGet(row, "config")
		existing, decodeErr := yamlMapToGo(existingNode)
		if decodeErr != nil || !reflect.DeepEqual(existing, desired) {
			cfgNode, err := builtinRuntimeMcpConfigNode(desired)
			if err != nil {
				return err
			}
			yamlMapSet(row, "config", cfgNode)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	data, err := profile.encode()
	if err != nil {
		return err
	}
	if err := writeFileAtomicMode(profile.path, data, profile.mode); err != nil {
		return err
	}
	logInfo("mcp: ensured builtin %s server row", label)
	return nil
}

// ensureBuiltinRuntimeMcp 确保 profile patch 里有内置运行时 MCP 行。
func ensureBuiltinRuntimeMcp(renv *RuntimeEnv) error {
	desired, err := builtinRuntimeMcpConfigMap(renv)
	if err != nil {
		return err
	}
	return ensureBuiltinMcpRow(renv, builtinRuntimeMcpRowID, desired, false, "runtime")
}

// ensureBuiltinBrowserMcp 确保 profile patch 里有内置浏览器 MCP 行（首次创建默认关闭）。
func ensureBuiltinBrowserMcp(renv *RuntimeEnv) error {
	desired, err := builtinMcpConfigMap(renv, builtinBrowserMcpServerName, "mcp-browser", false)
	if err != nil {
		return err
	}
	return ensureBuiltinMcpRow(renv, builtinBrowserMcpRowID, desired, true, "browser")
}

func ensureBuiltinMcpRows(renv *RuntimeEnv) error {
	if err := ensureBuiltinRuntimeMcp(renv); err != nil {
		return err
	}
	return ensureBuiltinBrowserMcp(renv)
}

func waitAndEnsureBuiltinMcpRows(renv *RuntimeEnv) {
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := ensureBuiltinMcpRows(renv)
		if err == nil {
			return
		}
		if !errors.Is(err, errMcpProfileNotReady) && !errors.Is(err, errMcpLockTimeout) {
			logWarn("[mcp-runtime] failed to ensure builtin MCP server row: %v", err)
			return
		}
		if time.Now().After(deadline) {
			logWarn("[mcp-runtime] dsh web profile did not appear; builtin MCP server row was not added")
			return
		}
		time.Sleep(time.Second)
	}
}
