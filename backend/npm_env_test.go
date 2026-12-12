package main

// npm_env_test.go —— 设置页「加速dsh」开关（AppConfig.NpmEnvEnabled）。
//
// 这条链路的两个事实由本文件的断言固定下来：
//  1. 开关打开时 buildEnv 同时下发 PNPM_CONFIG_REGISTRY 与 NPM_CONFIG_REGISTRY，
//     值取自 selectedNpmMirror()（与 dsh 安装 / 插件安装同一个源）；
//  2. 关闭时不注入 —— 也不剥除父进程里已有的同名变量（那是用户自己的环境）。
//
// 为什么两个名字都要有：pnpm 只认 pnpm_config_* / PNPM_CONFIG_* 前缀（不读
// npm_config_registry，实测 11.7 / 11.23 都忽略），npm 只认 npm_config_*。
// 少一个就会有一半命令仍直连官方源。

import (
	"os"
	"path/filepath"
	"testing"
)

// 开关打开（默认）时两个变量都指向所选镜像源。
func TestBuildEnvInjectsNpmRegistryEnv(t *testing.T) {
	// 父进程环境里可能已经带着同名变量（dsh 自己就是被注入的那个进程，它的工具 shell
	// 会继承下来）。打开时必须由控制台的值覆盖它，所以这里先放一个哨兵值。
	t.Setenv("PNPM_CONFIG_REGISTRY", "https://parent.example.com/npm")
	t.Setenv("NPM_CONFIG_REGISTRY", "https://parent.example.com/npm")
	withTestConfig(t, AppConfig{NpmRegistry: "aliyun", NpmEnvEnabled: true})
	m := newTestDshManager(t.TempDir(), "")

	env := m.buildEnv()
	for _, name := range []string{"PNPM_CONFIG_REGISTRY", "NPM_CONFIG_REGISTRY"} {
		got, ok := envValue(env, name)
		if !ok {
			t.Fatalf("buildEnv 未下发 %s", name)
		}
		if got != npmMirrors[0].URL {
			t.Fatalf("%s = %q, want %q", name, got, npmMirrors[0].URL)
		}
	}
}

// 换源后注入的是新源（不是写死的阿里云）。
func TestBuildEnvNpmRegistryFollowsSelectedMirror(t *testing.T) {
	withTestConfig(t, AppConfig{NpmRegistry: "tencent", NpmEnvEnabled: true})
	m := newTestDshManager(t.TempDir(), "")

	env := m.buildEnv()
	for _, name := range []string{"PNPM_CONFIG_REGISTRY", "NPM_CONFIG_REGISTRY"} {
		if got, _ := envValue(env, name); got != npmMirrors[1].URL {
			t.Fatalf("%s = %q, want %q", name, got, npmMirrors[1].URL)
		}
	}
}

// 开关关闭时不注入、也不剥除：父进程里的同名变量原样留着（那是用户自己的环境）。
func TestBuildEnvSkipsNpmRegistryEnvWhenDisabled(t *testing.T) {
	const userValue = "https://user.example.com/npm"
	t.Setenv("PNPM_CONFIG_REGISTRY", userValue)
	t.Setenv("NPM_CONFIG_REGISTRY", userValue)
	withTestConfig(t, AppConfig{NpmRegistry: "aliyun", NpmEnvEnabled: false})
	m := newTestDshManager(t.TempDir(), "")

	env := m.buildEnv()
	for _, name := range []string{"PNPM_CONFIG_REGISTRY", "NPM_CONFIG_REGISTRY"} {
		if got, _ := envValue(env, name); got != userValue {
			t.Fatalf("关闭时应保留用户自己的 %s（实得 %q）", name, got)
		}
	}
}

// 默认配置（无配置文件）里开关是打开的；配置文件里显式写的 false 必须保留。
func TestNpmEnvEnabledDefaultsOnAndPersists(t *testing.T) {
	if !defaultConfig().NpmEnvEnabled {
		t.Fatalf("默认配置应打开「加速dsh」")
	}

	dir := t.TempDir()
	renv := &RuntimeEnv{ConfigFile: filepath.Join(dir, "config.json")}

	// 旧配置（没有该字段）：按默认值播种，保持打开。
	if err := os.WriteFile(renv.ConfigFile, []byte(`{"npmRegistry":"aliyun"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadConfig(renv).NpmEnvEnabled; !got {
		t.Fatalf("旧配置缺字段时应回退默认（打开），实得 %v", got)
	}

	// 显式关闭：保存后重新加载仍是关闭。
	cfg := LoadConfig(renv)
	cfg.NpmEnvEnabled = false
	if err := SaveConfig(renv, &cfg, false); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if got := LoadConfig(renv).NpmEnvEnabled; got {
		t.Fatalf("保存 false 后重新加载应保持关闭，实得 %v", got)
	}
}
