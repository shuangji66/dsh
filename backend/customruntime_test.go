package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupCustomRuntimeTest(t *testing.T) (*CustomRuntimeManager, *RuntimeEnv, string) {
	t.Helper()
	dataDir := t.TempDir()
	renv := &RuntimeEnv{DataDir: dataDir}
	return newCustomRuntimeManager(renv), renv, dataDir
}

func writeStagingTool(t *testing.T, dir, rel, body string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCustomRuntimeRegisterListRemove(t *testing.T) {
	mgr, renv, dataDir := setupCustomRuntimeTest(t)
	stage := filepath.Join(dataDir, "stage")
	toolPath := writeStagingTool(t, stage, "bin/demo", "#!/bin/sh\necho demo\n")
	_ = toolPath
	view, err := mgr.Register(customRuntimeRegisterRequest{
		Name:        "demo-cli",
		Version:     "1.2.3",
		Description: "demo command",
		SourceType:  "url",
		SourceRef:   "https://example.com/demo-1.2.3.tar.gz",
		StagingDir:  stage,
		Bins:        []customRuntimeBinLink{{Name: "demo-cli", Path: "bin/demo"}},
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if !view.Installed || view.Name != "demo-cli" || view.Version != "1.2.3" || len(view.Commands) != 1 {
		t.Fatalf("view 不对: %+v", view)
	}
	cmd := filepath.Join(customRuntimeBinDirFor(renv), "demo-cli")
	if view.Commands[0] != cmd {
		t.Fatalf("commands = %v, want %s", view.Commands, cmd)
	}
	target, err := os.Readlink(cmd)
	if err != nil {
		t.Fatalf("bin link 不存在: %v", err)
	}
	if !strings.Contains(target, filepath.Join("demo-cli", "1.2.3", "bin", "demo")) {
		t.Fatalf("link target = %s", target)
	}
	info, err := os.Stat(filepath.Join(mgr.root, "demo-cli", "1.2.3", "bin", "demo"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("落位后的命令应可执行: %v %v", info, err)
	}
	// staging 目录不能被删除。
	if _, err := os.Stat(stage); err != nil {
		t.Fatalf("staging 目录不应被删除: %v", err)
	}
	list := mgr.List()
	if len(list) != 1 || list[0].Name != "demo-cli" {
		t.Fatalf("list = %+v", list)
	}
	if err := mgr.Remove("demo-cli"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("删除后仍列出: %+v", mgr.List())
	}
	if _, err := os.Lstat(cmd); !os.IsNotExist(err) {
		t.Fatalf("删除后 bin link 仍存在: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mgr.root, "demo-cli")); !os.IsNotExist(err) {
		t.Fatalf("删除后版本目录仍存在: %v", err)
	}
	if err := mgr.Remove("demo-cli"); !errors.Is(err, errCustomRuntimeNotFound) {
		t.Fatalf("重复删除应返回 not found: %v", err)
	}
}

func TestCustomRuntimeShebangRewriteAndUpgrade(t *testing.T) {
	mgr, _, dataDir := setupCustomRuntimeTest(t)
	stage := filepath.Join(dataDir, "stage")
	script := "#!" + filepath.Join(stage, "bin/python3") + "\nprint('ok')\n"
	writeStagingTool(t, stage, "bin/ruff", script)
	req := customRuntimeRegisterRequest{
		Name: "ruff", Version: "0.14.0", Description: "python linter", SourceType: "pypi",
		StagingDir: stage, Bins: []customRuntimeBinLink{{Name: "ruff", Path: "bin/ruff"}},
	}
	if _, err := mgr.Register(req); err != nil {
		t.Fatalf("register v1: %v", err)
	}
	versionDir := filepath.Join(mgr.root, "ruff", "0.14.0")
	raw, err := os.ReadFile(filepath.Join(versionDir, "bin", "ruff"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), stage) || !strings.Contains(string(raw), versionDir) {
		t.Fatalf("shebang 未改写到落位目录:\n%s", raw)
	}
	// 同版本不 force 应拒绝。
	if _, err := mgr.Register(req); !errors.Is(err, errCustomRuntimeAlreadyInstalled) {
		t.Fatalf("同版本应拒绝: %v", err)
	}
	// 新版本自动替换并清掉旧版本目录。
	req.Version = "0.15.0"
	if _, err := mgr.Register(req); err != nil {
		t.Fatalf("register v2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mgr.root, "ruff", "0.14.0")); !os.IsNotExist(err) {
		t.Fatalf("旧版本目录应被清理: %v", err)
	}
	list := mgr.List()
	if len(list) != 1 || list[0].Version != "0.15.0" {
		t.Fatalf("list = %+v", list)
	}
}

func TestCustomRuntimeValidation(t *testing.T) {
	mgr, _, dataDir := setupCustomRuntimeTest(t)
	stage := filepath.Join(dataDir, "stage")
	writeStagingTool(t, stage, "bin/tool", "#!/bin/sh\n")
	writeStagingTool(t, stage, "bin/other", "#!/bin/sh\n")

	// 保留命令名
	_, err := mgr.Register(customRuntimeRegisterRequest{
		Name: "x", Version: "1.0.0", Description: "d", SourceType: "url", StagingDir: stage,
		Bins: []customRuntimeBinLink{{Name: "node", Path: "bin/tool"}},
	})
	if !errors.Is(err, errCustomRuntimeBadRequest) {
		t.Fatalf("保留名应拒绝: %v", err)
	}
	// 路径逃逸
	_, err = mgr.Register(customRuntimeRegisterRequest{
		Name: "x", Version: "1.0.0", Description: "d", SourceType: "url", StagingDir: stage,
		Bins: []customRuntimeBinLink{{Name: "x-tool", Path: "../etc/passwd"}},
	})
	if !errors.Is(err, errCustomRuntimeBadRequest) {
		t.Fatalf("路径逃逸应拒绝: %v", err)
	}
	// staging 与 runtime 目录重叠
	_, err = mgr.Register(customRuntimeRegisterRequest{
		Name: "x", Version: "1.0.0", Description: "d", SourceType: "url", StagingDir: mgr.root,
		Bins: []customRuntimeBinLink{{Name: "x-tool", Path: "bin/tool"}},
	})
	if !errors.Is(err, errCustomRuntimeBadRequest) {
		t.Fatalf("staging 重叠应拒绝: %v", err)
	}
	// 成功注册一个后，另一个运行时不能抢同名命令
	if _, err := mgr.Register(customRuntimeRegisterRequest{
		Name: "a", Version: "1.0.0", Description: "d", SourceType: "url", StagingDir: stage,
		Bins: []customRuntimeBinLink{{Name: "shared-cmd", Path: "bin/tool"}},
	}); err != nil {
		t.Fatal(err)
	}
	_, err = mgr.Register(customRuntimeRegisterRequest{
		Name: "b", Version: "1.0.0", Description: "d", SourceType: "url", StagingDir: stage,
		Bins: []customRuntimeBinLink{{Name: "shared-cmd", Path: "bin/other"}},
	})
	if !errors.Is(err, errCustomRuntimeBadRequest) {
		t.Fatalf("跨运行时重名命令应拒绝: %v", err)
	}
	// latest 版本拒绝
	_, err = mgr.Register(customRuntimeRegisterRequest{
		Name: "c", Version: "latest", Description: "d", SourceType: "url", StagingDir: stage,
		Bins: []customRuntimeBinLink{{Name: "c-tool", Path: "bin/tool"}},
	})
	if !errors.Is(err, errCustomRuntimeBadRequest) {
		t.Fatalf("latest 应拒绝: %v", err)
	}
}
