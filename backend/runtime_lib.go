package main

// runtime_lib.go —— 随控制台分发的托管运行时系统库（目前是 libatomic）。
//
// 官方 Node.js 26 的 linux-x64 / linux-arm64 构建都动态链接 libatomic.so.1，
// 而 fnOS 等最小系统未必装了 libatomic1（x86 主机缺少它时 `node --version`
// 直接报 `error while loading shared libraries: libatomic.so.1`，托管 Node.js
// 的自检阶段失败、dsh 无法启动）。这里把对应架构的 libatomic 打进二进制，
// 启动时释放到 `<数据目录>/runtime/lib/libatomic.so.1`，并把该目录前置进
// 所有托管 node/npm/pnpm 子进程的 LD_LIBRARY_PATH。
//
// 库文件来自 Debian bookworm 的 libatomic1（12.2.0-14+deb12u1）：
//   linux-amd64: sha256 107ab9f7661a1c47cddfb5cd1def99ec537a50a9a537fbe38cdde1b34b8ba280
//   linux-arm64: sha256 c90c21008853899dfa102eeaa43b703c2bf41553dd56b13aac6da2803d5884b7
// 两者只依赖 glibc（x64 >= 2.14，arm64 >= 2.17），与 Node.js 26 自身要求兼容。

import (
	"bytes"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

//go:embed libs/linux-amd64/libatomic.so.1 libs/linux-arm64/libatomic.so.1
var embeddedRuntimeLibs embed.FS

const libatomicFileName = "libatomic.so.1"

// runtimeLibDirFor 返回托管运行时系统库目录（<数据目录>/runtime/lib）。
func runtimeLibDirFor(renv *RuntimeEnv) string {
	return filepath.Join(runtimeRootFor(renv), "lib")
}

// embeddedLibatomicFor 返回当前架构内嵌的 libatomic 内容。
func embeddedLibatomicFor() ([]byte, error) {
	arch := ""
	switch runtime.GOARCH {
	case "amd64":
		arch = "linux-amd64"
	case "arm64":
		arch = "linux-arm64"
	default:
		return nil, fmt.Errorf("no bundled libatomic for %s", runtime.GOARCH)
	}
	return embeddedRuntimeLibs.ReadFile("libs/" + arch + "/" + libatomicFileName)
}

// ensureManagedRuntimeLibs 把内嵌的 libatomic 释放到 `<runtime>/lib/libatomic.so.1`。
// 内容已一致时不重写（避免每次启动都动磁盘），写入走临时文件 + rename。
func ensureManagedRuntimeLibs(renv *RuntimeEnv) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	data, err := embeddedLibatomicFor()
	if err != nil {
		return err
	}
	dir := runtimeLibDirFor(renv)
	dst := filepath.Join(dir, libatomicFileName)
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// managedLibPathFor 把 `<runtime>/lib` 前置到已有的 LD_LIBRARY_PATH（去重）。
func managedLibPathFor(renv *RuntimeEnv, existing string) string {
	dir := runtimeLibDirFor(renv)
	parts := []string{dir}
	for _, p := range strings.Split(existing, ":") {
		if p == "" || p == dir {
			continue
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ":")
}

// envLookupFirst 返回 env 中 key 的第一个值（与 POSIX getenv 的取值一致）。
func envLookupFirst(env []string, key string) string {
	prefix := key + "="
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			return strings.TrimPrefix(e, prefix)
		}
	}
	return ""
}

// withManagedLibEnv 在 env 里设置 LD_LIBRARY_PATH，确保托管运行时库目录排在最前。
func withManagedLibEnv(env []string, renv *RuntimeEnv) []string {
	return setEnv(env, "LD_LIBRARY_PATH", managedLibPathFor(renv, envLookupFirst(env, "LD_LIBRARY_PATH")))
}

// missingSharedLibRe 匹配动态链接器报出的「缺少共享库」诊断。
var missingSharedLibRe = regexp.MustCompile(`error while loading shared libraries: ([^:\s]+): cannot open shared object file`)

// missingSharedLibraryName 从 node 的失败输出里提取缺失的共享库名；没有则返回空串。
func missingSharedLibraryName(out string) string {
	m := missingSharedLibRe.FindStringSubmatch(out)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}
