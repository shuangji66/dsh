package main

// pnpm_home_test.go —— PNPM_HOME 的解析口径。
//
// 托管 pnpm 按 $PNPM_HOME/store/<版本> 定位 store（pnpm 的 getDataDir）。平台启动
// 脚本没导出 PNPM_HOME 时如果留空，store 会落到 $HOME/.local/share/pnpm/store，
// 与 profile 的 node_modules 记录的 storeDir 不一致，插件安装/更新直接失败
// （ERR_PNPM_UNEXPECTED_STORE：「You may change the global store location…」）。
// 这里锁死：环境变量优先；缺省时固定为 <数据目录>/pnpm（平台 corepack 时代的
// PNPM_HOME，现存 store 也在这里）；数据目录不是绝对路径时不拼相对路径。

import (
	"path/filepath"
	"testing"
)

func TestPnpmHomeDefaultsToDataDirPnpm(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	t.Setenv("PNPM_HOME", "")
	if got, want := loadRuntimeEnv().PnpmHome, filepath.Join(dataDir, "pnpm"); got != want {
		t.Fatalf("PNPM_HOME 缺省时 PnpmHome = %q, want %q", got, want)
	}
}

func TestPnpmHomeEnvWins(t *testing.T) {
	dataDir := t.TempDir()
	custom := filepath.Join(t.TempDir(), "my-pnpm")
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	t.Setenv("PNPM_HOME", custom)
	if got := loadRuntimeEnv().PnpmHome; got != custom {
		t.Fatalf("$PNPM_HOME 注入时 PnpmHome = %q, want %q", got, custom)
	}
}

func TestPnpmHomeStaysEmptyWithoutAbsoluteDataDir(t *testing.T) {
	t.Setenv("HARNESS_DATA_DIR", "")
	t.Setenv("TRIM_PKGVAR", "")
	t.Setenv("PNPM_HOME", "")
	if got := loadRuntimeEnv().PnpmHome; got != "" {
		t.Fatalf("数据目录不是绝对路径时 PnpmHome 应留空（不能拼出相对路径），实得 %q", got)
	}
}

// dsh 进程环境与终端环境都把 PnpmHome 下发成 PNPM_HOME —— 两处必须一致，
// 否则终端里装的插件与 dsh 进程（插件市场）看到的 store 会不一样。
func TestBuildEnvAndTerminalEnvExportPnpmHome(t *testing.T) {
	pnpmHome := filepath.Join(t.TempDir(), "pnpm")
	m := &DshManager{renv: &RuntimeEnv{PnpmHome: pnpmHome}}
	if got, _ := envValue(m.buildEnv(), "PNPM_HOME"); got != pnpmHome {
		t.Fatalf("buildEnv 的 PNPM_HOME = %q, want %q", got, pnpmHome)
	}
	if got, _ := envValue(terminalEnv(&RuntimeEnv{PnpmHome: pnpmHome}, t.TempDir()), "PNPM_HOME"); got != pnpmHome {
		t.Fatalf("terminalEnv 的 PNPM_HOME = %q, want %q", got, pnpmHome)
	}
}
