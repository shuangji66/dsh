package main

// runtime_node_helpers_test.go —— 单测用的「假托管 Node.js」。
//
// 生产代码不再回退系统 PATH：所有走 node/npm/pnpm 的链路都要求托管运行时已安装。
// 这里在临时数据目录里造一份最小可用的托管 Node.js（一个 shell 版 node，按参数
// 分派：--version / -e 堆探测 / 其它脚本交给 /bin/sh 执行）与 pnpm 入口，供既有
// 测试的假 dsh 脚本继续跑通。

import (
	"os"
	"path/filepath"
	"testing"
)

func installFakeManagedNode(t *testing.T, dataDir string) string {
	t.Helper()
	const version = "26.15.1"
	renv := &RuntimeEnv{DataDir: dataDir}
	nodeDir := nodeVersionDirFor(renv, version)
	binDir := filepath.Join(nodeDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  --version) echo v" + version + "; exit 0 ;;\n" +
		"  -e) echo 2147483648; exit 0 ;;\n" +
		"  *npm-cli.js|*pnpm.mjs) echo 11.21.3; exit 0 ;;\n" +
		"esac\n" +
		"exec /bin/sh \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "npm"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	npmCli := nodeNpmCliFor(renv, version)
	if err := os.MkdirAll(filepath.Dir(npmCli), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(npmCli, []byte("// fake npm-cli.js\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pnpmCli := pnpmCliFor(renv, pnpmVersion)
	if err := os.MkdirAll(filepath.Dir(pnpmCli), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pnpmCli, []byte("// fake pnpm.mjs\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syncPnpmShim(renv); err != nil {
		t.Fatal(err)
	}
	resetNodeHeapCache()
	return version
}
