package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupMcpRuntimeTest(t *testing.T, withProfileManifest bool) (*RuntimeEnv, string, string) {
	t.Helper()
	root := t.TempDir()
	dshHome := filepath.Join(root, ".dsh")
	profileDir := filepath.Join(dshHome, "profiles", "web")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if withProfileManifest {
		if err := os.WriteFile(filepath.Join(profileDir, "package.json"), []byte(`{"name":"dsh-profile-web","dsh":{"profile":{"bundles":["@deepseek-ai/dsh-web-app"]}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	profilePatch := filepath.Join(profileDir, "cordis.patch.yml")
	if err := os.WriteFile(profilePatch, []byte("# keep header\n- id: llm\n  config:\n    x: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	renv := &RuntimeEnv{Home: root, DshHome: dshHome, DataDir: dataDir, AdminSock: filepath.Join(root, "app.sock")}
	return renv, profilePatch, dataDir
}

func TestEnsureBuiltinRuntimeMcpRow(t *testing.T) {
	renv, profilePatch, _ := setupMcpRuntimeTest(t, true)
	if err := ensureBuiltinRuntimeMcp(renv); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	raw, _ := os.ReadFile(profilePatch)
	text := string(raw)
	if !strings.Contains(text, "# keep header") || !strings.Contains(text, "id: mcp-server-harness-runtime") {
		t.Fatalf("内置行未写入或破坏了其它内容:\n%s", text)
	}
	if !strings.Contains(text, "serverName: harness-runtime") || !strings.Contains(text, "mcp-runtime") ||
		!strings.Contains(text, "HARNESS_DATA_DIR") || !strings.Contains(text, "HARNESS_ADMIN_SOCK") {
		t.Fatalf("内置行配置不对:\n%s", text)
	}
	// 幂等：再次 ensure 不改文件。
	if err := ensureBuiltinRuntimeMcp(renv); err != nil {
		t.Fatalf("ensure again: %v", err)
	}
	raw2, _ := os.ReadFile(profilePatch)
	if string(raw2) != text {
		t.Fatalf("重复 ensure 不应改写文件:\n%s", raw2)
	}
	// MCP 列表里应标记 builtin，不可编辑/删除但可开关。
	dsh := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	m := newAdminMux(renv, dsh, nil, nil, nil, nil)
	payload, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	v := mcpTestFind(t, payload, builtinRuntimeMcpRowID)
	if !v.Builtin || v.Editable || v.Removable || !v.Toggleable || v.ReadonlyReason != "builtin" {
		t.Fatalf("内置行状态不对: %+v", v)
	}
	// 停用覆盖后，再次 ensure 不能把覆盖项删掉。
	if _, err := m.mcpToggleServer(mcpToggleInput{Revision: payload.Revision, ID: builtinRuntimeMcpRowID, Enabled: false}); err != nil {
		t.Fatalf("toggle builtin: %v", err)
	}
	if err := ensureBuiltinRuntimeMcp(renv); err != nil {
		t.Fatal(err)
	}
	payload, _, err = m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if mcpTestFind(t, payload, builtinRuntimeMcpRowID).Enabled {
		t.Fatal("ensure 不应恢复用户停用的内置行")
	}
}

func TestEnsureBuiltinRuntimeMcpWaitsForProfile(t *testing.T) {
	renv, _, _ := setupMcpRuntimeTest(t, false)
	if err := ensureBuiltinRuntimeMcp(renv); !errors.Is(err, errMcpProfileNotReady) {
		t.Fatalf("profile 未就绪时应返回 errMcpProfileNotReady，实得 %v", err)
	}
}

func TestMcpRuntimeTokenAndInternalAuth(t *testing.T) {
	renv, _, dataDir := setupMcpRuntimeTest(t, true)
	token, err := ensureMcpRuntimeToken(renv)
	if err != nil || len(token) != 64 {
		t.Fatalf("token = %q err=%v", token, err)
	}
	if fi, err := os.Stat(filepath.Join(dataDir, mcpRuntimeTokenFileName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token 文件权限应为 0600: %v %v", fi, err)
	}
	token2, err := ensureMcpRuntimeToken(renv)
	if err != nil || token2 != token {
		t.Fatalf("重复 ensure 应返回同一 token")
	}
	dsh := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	m := newAdminMux(renv, dsh, nil, nil, nil, nil)

	rec := httptest.NewRecorder()
	m.handleInternalRuntimeList(rec, httptest.NewRequest(http.MethodPost, "/api/internal/runtimes/list", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("无 token 应 403，实得 %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/internal/runtimes/list", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	m.handleInternalRuntimeList(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("错误 token 应 403，实得 %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/internal/runtimes/list", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	m.handleInternalRuntimeList(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("正确 token 应 200，实得 %d: %s", rec.Code, rec.Body.String())
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["toolchain"]; !ok {
		t.Fatalf("list 响应缺少 toolchain: %v", payload)
	}
}

func TestInternalRuntimeRegisterAndList(t *testing.T) {
	renv, _, dataDir := setupMcpRuntimeTest(t, true)
	token, _ := ensureMcpRuntimeToken(renv)
	stage := filepath.Join(dataDir, "stage")
	if err := os.MkdirAll(filepath.Join(stage, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "bin", "demo"), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dsh := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	m := newAdminMux(renv, dsh, nil, nil, nil, nil)

	body, _ := json.Marshal(customRuntimeRegisterRequest{
		Name: "demo", Version: "1.0.0", Description: "demo tool", SourceType: "url",
		SourceRef: "https://example.com/demo", StagingDir: stage,
		Bins: []customRuntimeBinLink{{Name: "demo-cmd", Path: "bin/demo"}},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/internal/runtimes/register", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	m.handleInternalRuntimeRegister(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("register 失败: %d %s", rec.Code, rec.Body.String())
	}
	var view customRuntimeView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Name != "demo" || len(view.Commands) != 1 || !strings.HasSuffix(view.Commands[0], "/custom/bin/demo-cmd") {
		t.Fatalf("register 响应不对: %+v", view)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/internal/runtimes/list", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	m.handleInternalRuntimeList(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list 失败: %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Custom []customRuntimeView `json:"custom"`
		BinDir string              `json:"bin_dir"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Custom) != 1 || payload.Custom[0].Name != "demo" || payload.BinDir == "" {
		t.Fatalf("list 响应不对: %+v", payload)
	}
}

func TestMcpRuntimeRPCInitializeAndTools(t *testing.T) {
	renv, _, _ := setupMcpRuntimeTest(t, true)
	resp, ok := handleMcpRuntimeRPC(renv, mcpRPCRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize"})
	if !ok || resp.Error != nil {
		t.Fatalf("initialize 失败: %+v ok=%v", resp, ok)
	}
	result, _ := resp.Result.(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocolVersion 不对: %v", result)
	}
	resp, ok = handleMcpRuntimeRPC(renv, mcpRPCRequest{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "tools/list"})
	if !ok || resp.Error != nil {
		t.Fatalf("tools/list 失败: %+v", resp)
	}
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), "runtime_list") || !strings.Contains(string(raw), "runtime_register") {
		t.Fatalf("tools/list 缺少工具: %s", raw)
	}
}

func TestRuntimePathIncludesCustomBin(t *testing.T) {
	renv, _, _ := setupMcpRuntimeTest(t, true)
	if err := os.MkdirAll(customRuntimeBinDirFor(renv), 0o755); err != nil {
		t.Fatal(err)
	}
	dirs := runtimePathDirsFor(renv)
	want := customRuntimeBinDirFor(renv)
	found := false
	for _, d := range dirs {
		if d == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("PATH 目录应包含 %s，实得 %v", want, dirs)
	}
}
