package main

// cache_dirs_test.go —— npm / pnpm 工具链缓存目录的归拢口径。
//
// 这些缓存过去随各工具的默认值落在 $HOME（应用的共享目录 /vol1/@appshare/Harness）：
// npm 的 ~/.npm、pnpm 的 ~/.cache/pnpm 与 ~/.local/state/pnpm。现在统一归到数据
// 目录下的子目录，并且 buildEnv（dsh 进程）与 terminalEnv（终端）必须下发同一组
// 变量 —— 少一处，那一边的 npm/pnpm 又会写回 HOME。变量名不能按直觉改：npm 读
// npm_config_*，pnpm 的配置只认 pnpm_config_*。

import (
	"path/filepath"
	"testing"
)

func TestToolCacheDirsDeriveFromDataDir(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)

	renv := &RuntimeEnv{DataDir: dataDir}
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"npm cache", npmCacheDirFor(renv), filepath.Join(dataDir, "npm-cache")},
		{"pnpm cache", pnpmCacheDirFor(renv), filepath.Join(dataDir, "pnpm-cache")},
		{"pnpm state", pnpmStateDirFor(renv), filepath.Join(dataDir, "pnpm-state")},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	// 拿不到 RuntimeEnv 时按环境变量兜底，口径不变。
	if got, want := pnpmCacheDirFor(nil), filepath.Join(dataDir, "pnpm-cache"); got != want {
		t.Errorf("pnpmCacheDirFor(nil) = %q, want %q", got, want)
	}
}

func TestBuildEnvAndTerminalEnvExportToolCaches(t *testing.T) {
	dataDir := t.TempDir()
	renv := &RuntimeEnv{DataDir: dataDir, PnpmHome: filepath.Join(dataDir, "pnpm")}
	withTestConfig(t, AppConfig{DshMemAuto: true})

	want := map[string]string{
		"npm_config_cache":      filepath.Join(dataDir, "npm-cache"),
		"pnpm_config_cache_dir": filepath.Join(dataDir, "pnpm-cache"),
		"pnpm_config_state_dir": filepath.Join(dataDir, "pnpm-state"),
		"PNPM_HOME":             filepath.Join(dataDir, "pnpm"),
	}
	envs := map[string][]string{
		"buildEnv":    (&DshManager{renv: renv}).buildEnv(),
		"terminalEnv": terminalEnv(renv, t.TempDir()),
	}
	for label, env := range envs {
		for name, value := range want {
			got, ok := envValue(env, name)
			if !ok {
				t.Errorf("%s 未下发 %s", label, name)
				continue
			}
			if got != value {
				t.Errorf("%s 的 %s = %q, want %q", label, name, got, value)
			}
		}
	}
}

// 这组变量由控制台恒覆盖，自定义环境变量里写同名值只会被静默覆盖 —— 保存时就拒绝。
func TestToolCacheEnvNamesAreReserved(t *testing.T) {
	for _, name := range []string{"npm_config_cache", "pnpm_config_cache_dir", "pnpm_config_state_dir"} {
		if !isDshEnvReserved(name) {
			t.Errorf("%s 应被列为保留变量名", name)
		}
	}
}
