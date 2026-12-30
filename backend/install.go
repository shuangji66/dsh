package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ensureNodePty 把 node-pty 固定到 1.2.0-beta.15 并清理旧的 patch 产物。
//
// 与旧的「检测缺失→安装→pnpm patch→拷贝 prebuilds→patch-commit」修补逻辑不同，
// 新逻辑只做最小改动：
//
//  1. 检测 ~/.dsh/profiles/web/pnpm-workspace.yaml 是否存在 overrides 里的
//     `node-pty: 1.2.0-beta.15`；缺失则写入该字段。
//  2. 检测是否残留 patchedDependencies 里的 `node-pty@1.1.0`；存在则删除该内容。
//  3. 删除 ~/.dsh/profiles/web/patches 与
//     ~/.dsh/profiles/web/node_modules/.pnpm_patches/node-pty@1.1.0。
//  4. 只有发现了旧的 patch 依赖条目或旧 patch 目录时，才执行 pnpm install 并
//     标记“需要重启 dsh”。
//
// 初次安装（既无 overrides 也无旧 patch）只写 pnpm-workspace.yaml，跳过
// pnpm install：之后用户安装的插件若引用 node-pty，会按 overrides 自动装上
// 固定版本。
//
// 返回的 bool 表示是否需要重启 dsh（仅在执行了 pnpm install 时为真），由调用方
// 在 pnpm install 完成后按该标记重启 dsh。
func ensureNodePty(renv *RuntimeEnv, home string) (restartNeeded bool, err error) {
	// 主目录不可切换（见 DshManager.effectiveHome）：调用方没给就回退到启动时解析出的
	// 主目录，再不行才用平台约定路径。
	if home == "" && renv != nil {
		home = renv.Home
	}
	if home == "" {
		home = "/var/apps/Harness/shares/Harness"
	}

	// pnpm 由托管 Node.js 的安装流程一并装好（<数据目录>/runtime/pnpm/<版本>）：
	// 不再等待平台 PATH 里的 pnpm，也不回退系统 node。缺失说明 Node.js 运行时
	// 不完整，直接报错（调用方只记 WARN，不阻塞控制台）。
	nodeBin := managedNodeBinFor(renv)
	pnpmCli := managedPnpmCliFor(renv)
	if nodeBin == "" || pnpmCli == "" {
		return false, fmt.Errorf("managed Node.js runtime or pnpm is not installed")
	}

	webDir := filepath.Join(home, ".dsh", "profiles", "web")
	webTimeout := time.After(2 * time.Minute)
	webTicker := time.NewTicker(3 * time.Second)
	defer webTicker.Stop()
	for {
		select {
		case <-webTimeout:
			return false, fmt.Errorf("timed out waiting for web dir %s", webDir)
		case <-webTicker.C:
			if _, err := os.Stat(webDir); err == nil {
				goto setup
			} else if !os.IsNotExist(err) {
				return false, fmt.Errorf("checking web dir existence: %w", err)
			}
		}
	}

setup:
	// 1) 确保 overrides 固定 node-pty 版本；2) 清理 patchedDependencies。
	_, hadPatched, err := ensureWorkspaceYAML(webDir)
	if err != nil {
		return false, fmt.Errorf("update pnpm-workspace.yaml: %w", err)
	}

	// 3) 删除旧的 patch 产物目录。
	hadPatchArtifacts := false
	patchesDir := filepath.Join(webDir, "patches")
	if _, err := os.Stat(patchesDir); err == nil {
		hadPatchArtifacts = true
		if rerr := os.RemoveAll(patchesDir); rerr != nil {
			return false, fmt.Errorf("remove %s: %w", patchesDir, rerr)
		}
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("stat %s: %w", patchesDir, err)
	}
	pnpmPatchesDir := filepath.Join(webDir, "node_modules", ".pnpm_patches", "node-pty@1.1.0")
	if _, err := os.Stat(pnpmPatchesDir); err == nil {
		hadPatchArtifacts = true
		if rerr := os.RemoveAll(pnpmPatchesDir); rerr != nil {
			return false, fmt.Errorf("remove %s: %w", pnpmPatchesDir, rerr)
		}
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("stat %s: %w", pnpmPatchesDir, err)
	}

	// 4) 只有发现旧的 patch 依赖条目或旧 patch 目录时，才需要重建依赖并重启 dsh。
	//    初次安装（既无 overrides 也无旧 patch）只写 pnpm-workspace.yaml 即可：
	//    之后用户安装的插件若引用 node-pty，会按 overrides 自动装上固定版本。
	needRebuild := hadPatched || hadPatchArtifacts
	restartNeeded = needRebuild

	if !needRebuild {
		// 只写了 pnpm-workspace.yaml，没有实际重装动作，不记日志。
		return restartNeeded, nil
	}

	// 5) 进入 web 目录执行 pnpm install，让 node-pty 1.2.0-beta.15 真正生效。
	cmd := exec.Command(nodeBin, pnpmCli, "install", "--no-frozen-lockfile")
	cmd.Dir = webDir
	cmd.Env = os.Environ()
	if renv != nil && renv.PnpmHome != "" {
		cmd.Env = setEnv(cmd.Env, "PNPM_HOME", renv.PnpmHome)
	}
	// pnpm 的元数据缓存与状态同样落在数据目录（见 config.go）。
	cmd.Env = setEnv(cmd.Env, "pnpm_config_cache_dir", pnpmCacheDirFor(renv))
	cmd.Env = setEnv(cmd.Env, "pnpm_config_state_dir", pnpmStateDirFor(renv))
	cmd.Env = setEnv(cmd.Env, "PATH", withManagedRuntimePath(renv, os.Getenv("PATH")))
	cmd.Env = withManagedLibEnv(cmd.Env, renv)
	// 清理了残留的 patchedDependencies 条目后，node_modules 目录会被 pnpm 移除
	// 重建；在无 TTY 环境下需显式放行，否则会触发
	// ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY 而中止安装。已在上一步把顶层
	// confirmModulesPurge:false 写入 pnpm-workspace.yaml（主手段）；此处再以
	// 环境变量兜底（覆盖同名旧值，避免 POSIX getenv 取到首个旧条目而失效）。
	if hadPatched {
		cmd.Env = setEnv(cmd.Env, "npm_config_confirm_modules_purge", "false")
		cmd.Env = setEnv(cmd.Env, "CI", "true")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("pnpm install failed: %w, output:\n%s", err, out)
	}
	logInfo("[node-pty] dependencies reinstalled, node-pty pinned to 1.2.0-beta.15 (dsh restart required)")
	return restartNeeded, nil
}

// setEnv 在 env 切片中把键 key 的值设为 value：先剔除已有的同名条目再追加，
// 避免环境变量列表中残留旧值（POSIX getenv 返回首个匹配项，旧值在前会遮蔽
// 新值，导致 pnpm 等子进程读不到新配置）。
func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return append(out, key+"="+value)
}

// ensureWorkspaceYAML 确保 pnpm-workspace.yaml 里 overrides 固定 node-pty 版本、
// allowBuilds 放行 node-pty 构建，并删除 patchedDependencies 残留的
// `node-pty@1.1.0` 条目。返回是否发生了改动、以及是否删除了残留的 patched 条目。
// 文件不存在时创建最小配置。
func ensureWorkspaceYAML(webDir string) (changed bool, hadPatched bool, err error) {
	path := filepath.Join(webDir, "pnpm-workspace.yaml")
	content, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return false, false, err
		}
		// 文件不存在：创建固定版本 + 放行构建的最小配置。
		base := "overrides:\n  node-pty: 1.2.0-beta.15\nallowBuilds:\n  node-pty: true\n"
		if werr := os.WriteFile(path, []byte(base), 0o644); werr != nil {
			return false, false, werr
		}
		return true, false, nil
	}

	lines := strings.Split(string(content), "\n")
	changed = false
	hadPatched = false

	// --- overrides：固定 node-pty 版本 ---
	var ovChanged bool
	lines, ovChanged = ensureSetting(lines, "overrides", "  node-pty: 1.2.0-beta.15")
	if ovChanged {
		changed = true
	}

	// --- allowBuilds：放行 node-pty 构建，防止 pnpm install 被阻止 ---
	var abChanged bool
	lines, abChanged = ensureSetting(lines, "allowBuilds", "  node-pty: true")
	if abChanged {
		changed = true
	}

	// --- patchedDependencies：清理残留的 node-pty@1.1.0 ---
	if pdStart, pdEnd, pdFound := findSection(lines, "patchedDependencies"); pdFound {
		newLines, removed := removePatchedEntry(lines, pdStart, pdEnd)
		if removed {
			changed = true
			hadPatched = true
			// 若该区块已无任何条目，连同 patchedDependencies 键一并删除。
			if pds, pde, ok := findSection(newLines, "patchedDependencies"); ok {
				empty := true
				for i := pds + 1; i < pde; i++ {
					t := strings.TrimSpace(newLines[i])
					if t != "" && !strings.HasPrefix(t, "#") {
						empty = false
						break
					}
				}
				if empty {
					newLines = append(append([]string{}, newLines[:pds]...), newLines[pds+1:]...)
				}
			}
			lines = newLines
			// 残留 patch 被清理会触发 node_modules 目录移除重装；pnpm 在无 TTY
			// 环境下会弹确认并中止（ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY）。
			// 在 pnpm-workspace.yaml 顶层写入 confirmModulesPurge: false 显式放行
			// （settings 在 pnpm-workspace.yaml 是顶层键，不能包在 settings: 里）。
			var seChanged bool
			lines, seChanged = ensureTopLevelScalar(lines, "confirmModulesPurge", "false")
			if seChanged {
				changed = true
			}
		}
	}

	if !changed {
		return false, hadPatched, nil
	}
	if werr := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); werr != nil {
		return false, hadPatched, werr
	}
	return true, hadPatched, nil
}

// ensureSetting 确保顶层键 sectionKey 下的条目 entryLine 存在且值一致。
// 区块缺失则新建；键存在但值不同则改写；缺失则插入。返回新的行集合与是否改动。
// node-pty 相关配置（overrides 固定版本、allowBuilds 放行构建）复用本函数。
func ensureSetting(lines []string, sectionKey, entryLine string) ([]string, bool) {
	entryKey := strings.TrimSpace(strings.SplitN(entryLine, ":", 2)[0])
	entryVal := strings.TrimSpace(strings.SplitN(entryLine, ":", 2)[1])
	start, end, found := findSection(lines, sectionKey)
	if !found {
		if lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
		lines = append(lines, sectionKey+":", entryLine, "")
		return lines, true
	}
	for i := start + 1; i < end; i++ {
		parts := strings.SplitN(lines[i], ":", 2)
		if len(parts) == 2 && strings.TrimSpace(parts[0]) == entryKey {
			if strings.TrimSpace(parts[1]) == entryVal {
				return lines, false
			}
			// 必须原样写回 entryLine：调用方传入的 entryLine **已经带 2 格缩进**
			// （如 "  node-pty: 1.2.0-beta.15"），这里再补两格会让该条目比同区其它
			// 条目深一级 —— YAML 块映射一旦混排缩进即 ParserError（"mapping values
			// are not allowed in this context"），pnpm install 会持续失败到手工修
			// 文件为止。触发条件就是「文件里已有同键但值不同」：升级固定版本时必现。
			lines[i] = entryLine
			return lines, true
		}
	}
	return insertSectionEntry(lines, start, entryLine)
}

// ensureTopLevelScalar 确保顶层存在形如 `key: value` 的标量键（如
// confirmModulesPurge: false）。缺失则追加到文件末尾；值不同则改写原行。
// 返回新的行集合与是否改动。
func ensureTopLevelScalar(lines []string, key, value string) ([]string, bool) {
	want := key + ": " + value
	for i := 0; i < len(lines); i++ {
		if k, ok := topLevelKey(lines[i]); ok && k == key {
			if strings.TrimSpace(lines[i]) == want {
				return lines, false
			}
			lines[i] = want
			return lines, true
		}
	}
	if lines[len(lines)-1] != "" {
		lines = append(lines, "")
	}
	lines = append(lines, want, "")
	return lines, true
}

// insertSectionEntry 把 entryLine 插入到 start 所指顶层键行的下一行。
func insertSectionEntry(lines []string, start int, entryLine string) ([]string, bool) {
	insert := []string{entryLine}
	lines = append(lines, "")
	copy(lines[start+1+len(insert):], lines[start+1:])
	copy(lines[start+1:], insert)
	return lines, true
}

// topLevelKey 判断一行是否为顶层键（无缩进、形如 `key:` 的行），并返回键名。
func topLevelKey(ln string) (string, bool) {
	if strings.HasPrefix(ln, " ") || strings.HasPrefix(ln, "\t") {
		return "", false
	}
	if idx := strings.Index(ln, ":"); idx > 0 {
		return strings.TrimSpace(ln[:idx]), true
	}
	return "", false
}

// findSection 在行集合中定位顶层键 key 对应的区块，返回起始行号、结束行号
// （下一顶层键行号，或行集合长度）以及是否找到。
func findSection(lines []string, key string) (start, end int, found bool) {
	for i := 0; i < len(lines); i++ {
		if k, ok := topLevelKey(lines[i]); ok && k == key {
			start = i
			end = len(lines)
			for j := i + 1; j < len(lines); j++ {
				if _, ok := topLevelKey(lines[j]); ok {
					end = j
					break
				}
			}
			return start, end, true
		}
	}
	return 0, 0, false
}

// removePatchedEntry 删除 patchedDependencies 区块内的 `node-pty@1.1.0` 条目
// （连同其缩进的子行）。返回新的行集合与是否删除了条目。
func removePatchedEntry(lines []string, start, end int) ([]string, bool) {
	entryStart, entryEnd := -1, -1
	for i := start + 1; i < end; i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "node-pty@1.1.0:") {
			entryStart = i
			entryEnd = i + 1
			// 仅吞并比该条目本身缩进更深的子行，避免误删同级的其它条目。
			entryIndent := indentOf(lines[i])
			for j := i + 1; j < end; j++ {
				if indentOf(lines[j]) > entryIndent {
					entryEnd = j + 1
				} else {
					break
				}
			}
			break
		}
	}
	if entryStart < 0 {
		return lines, false
	}
	newLines := append([]string{}, lines[:entryStart]...)
	newLines = append(newLines, lines[entryEnd:]...)
	return newLines, true
}

// indentOf 返回一行前导空白字符的数量（用于 YAML 缩进层级判断）。
func indentOf(ln string) int {
	n := 0
	for _, c := range ln {
		if c == ' ' || c == '\t' {
			n++
		} else {
			break
		}
	}
	return n
}

// copyDir 递归拷贝目录（保持权限，保留符号链接本身）。用于更新/替换时的资源拷贝
// （server 产物、插件市场包）。
func copyDir(src, dst string) error {
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !srcInfo.IsDir() {
		return fmt.Errorf("%s is not a directory", src)
	}
	if err := os.MkdirAll(dst, srcInfo.Mode()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		fi, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			// 复制符号链接本身，不解析成链接指向的内容。
			link, err := os.Readlink(srcPath)
			if err != nil {
				return err
			}
			os.Remove(dstPath)
			if err := os.Symlink(link, dstPath); err != nil {
				return err
			}
		case fi.IsDir():
			if err := copyDir(srcPath, dstPath); err != nil {
				return err
			}
		default:
			srcFile, err := os.Open(srcPath)
			if err != nil {
				return err
			}
			dstFile, err := os.Create(dstPath)
			if err != nil {
				srcFile.Close()
				return err
			}
			_, err = io.Copy(dstFile, srcFile)
			srcFile.Close()
			dstFile.Close()
			if err != nil {
				return err
			}
			if info, err := os.Stat(srcPath); err == nil {
				os.Chmod(dstPath, info.Mode())
			}
		}
	}
	return nil
}
