package main

// customruntime.go —— 自定义命令行运行时（模型用 Bash 备货到暂存目录，内置 MCP 的
// runtime_register 落位到这里）。
//
// 与参考实现（claudecode-webui 的 internal/customruntime）保持同一套口径：
//   - 只负责落位：下载、解压、npm/pip 安装由模型自己的 Bash 完成（受 dsh 的权限与
//     审批约束），主进程不替模型下载执行；
//   - 目录布局：<数据目录>/runtime/custom/<name>/<version>/ + manifest.json；
//     对外只通过 <数据目录>/runtime/custom/bin/<cmd> 软链暴露声明过的 bins；
//   - 只把 custom/bin 加进 PATH（排在托管 node/python/gh/glab 之后），绝不把整个
//     payload 目录塞进 PATH，也不允许抢注 node/npm/python/dsh/harness 等保留命令名；
//   - 落位用临时目录 + 原子 rename，失败回滚；同名新版本自动替换并清旧目录；
//     绝不删除模型传来的 staging 目录。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	errCustomRuntimeBadRequest       = errors.New("custom runtime: bad request")
	errCustomRuntimeAlreadyInstalled = errors.New("custom runtime: version already installed")
	errCustomRuntimeNotFound         = errors.New("custom runtime: runtime not found")
)

var (
	customRuntimeNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	customRuntimeVersionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	customRuntimeBinRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// customRuntimeReservedBins 是不允许自定义运行时抢注的命令名：会顶掉托管运行时、
// 控制台底座或宿主基础命令（custom/bin 排在系统 PATH 前面）。
var customRuntimeReservedBins = map[string]bool{
	"node": true, "npm": true, "npx": true, "pnpm": true, "corepack": true,
	"python": true, "python3": true, "python3-config": true, "pip": true, "pip3": true, "uv": true,
	"gh": true, "glab": true, "dsh": true, "harness": true,
	"bwrap": true, "bubblewrap": true,
	"sh": true, "bash": true, "dash": true, "zsh": true, "fish": true, "ash": true, "ksh": true, "csh": true, "tcsh": true,
	"env": true, "git": true, "curl": true, "wget": true, "tar": true, "gzip": true, "gunzip": true,
	"bzip2": true, "bunzip2": true, "xz": true, "unxz": true, "zstd": true, "unzstd": true, "unzip": true, "zip": true,
	"cat": true, "ls": true, "cp": true, "mv": true, "rm": true, "rmdir": true, "mkdir": true,
	"chmod": true, "chown": true, "chgrp": true, "ln": true, "readlink": true, "realpath": true,
	"basename": true, "dirname": true, "pwd": true, "echo": true, "printf": true, "test": true,
	"sed": true, "awk": true, "gawk": true, "mawk": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"find": true, "xargs": true, "tee": true, "head": true, "tail": true, "cut": true, "tr": true,
	"sort": true, "uniq": true, "wc": true, "which": true, "id": true, "whoami": true, "uname": true,
	"hostname": true, "date": true, "sleep": true, "kill": true, "pkill": true, "ps": true, "top": true,
	"df": true, "du": true, "mount": true, "umount": true, "touch": true, "stat": true, "file": true,
	"diff": true, "patch": true, "make": true, "gcc": true, "cc": true, "clang": true, "ld": true,
	"ssh": true, "scp": true, "sftp": true, "rsync": true, "sudo": true, "su": true,
	"ip": true, "ss": true, "ping": true, "openssl": true, "jq": true, "nohup": true, "timeout": true,
}

const (
	customRuntimeSourceURL   = "url"
	customRuntimeSourceNPM   = "npm"
	customRuntimeSourcePyPI  = "pypi"
	customRuntimeSourceOther = "other"
	customRuntimeMaxBins     = 64
)

type customRuntimeBinLink struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type customRuntimeEntry struct {
	Name        string                 `json:"name"`
	Version     string                 `json:"version"`
	Description string                 `json:"description"`
	SourceType  string                 `json:"source_type"`
	SourceRef   string                 `json:"source_ref,omitempty"`
	Bins        []customRuntimeBinLink `json:"bins"`
	InstalledAt time.Time              `json:"installed_at"`
}

type customRuntimeView struct {
	customRuntimeEntry
	Installed bool     `json:"installed"`
	Missing   []string `json:"missing,omitempty"`
	Commands  []string `json:"commands"`
	SizeBytes int64    `json:"size_bytes,omitempty"`
}

type customRuntimeRegisterRequest struct {
	Name        string                 `json:"name"`
	Version     string                 `json:"version"`
	Description string                 `json:"description"`
	SourceType  string                 `json:"source_type"`
	SourceRef   string                 `json:"source_ref"`
	StagingDir  string                 `json:"staging_dir"`
	Bins        []customRuntimeBinLink `json:"bins"`
	Force       bool                   `json:"force"`
}

type customRuntimeManifest struct {
	Entries []customRuntimeEntry `json:"entries"`
}

type CustomRuntimeManager struct {
	root     string
	binDir   string
	manifest string
	mu       sync.Mutex
}

func customRuntimeRootFor(renv *RuntimeEnv) string {
	return filepath.Join(runtimeRootFor(renv), "custom")
}

func customRuntimeBinDirFor(renv *RuntimeEnv) string {
	return filepath.Join(customRuntimeRootFor(renv), "bin")
}

func newCustomRuntimeManager(renv *RuntimeEnv) *CustomRuntimeManager {
	root := customRuntimeRootFor(renv)
	return &CustomRuntimeManager{
		root:     root,
		binDir:   filepath.Join(root, "bin"),
		manifest: filepath.Join(root, "manifest.json"),
	}
}

func (m *AdminMux) customRuntime() *CustomRuntimeManager {
	m.customRTMu.Lock()
	defer m.customRTMu.Unlock()
	if m.customRT == nil {
		m.customRT = newCustomRuntimeManager(m.renv)
	}
	return m.customRT
}

func (m *CustomRuntimeManager) List() []customRuntimeView {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries := m.readManifest()
	views := make([]customRuntimeView, 0, len(entries))
	for _, e := range entries {
		views = append(views, m.viewOf(e))
	}
	return views
}

func (m *CustomRuntimeManager) Register(req customRuntimeRegisterRequest) (customRuntimeView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	clean, err := normalizeCustomRuntimeRequest(req)
	if err != nil {
		return customRuntimeView{}, err
	}
	realStage, err := m.checkStaging(clean.StagingDir)
	if err != nil {
		return customRuntimeView{}, err
	}
	if err := m.checkBins(realStage, clean.Bins); err != nil {
		return customRuntimeView{}, err
	}

	entries := m.readManifest()
	var prev *customRuntimeEntry
	var kept []customRuntimeEntry
	for _, e := range entries {
		if e.Name == clean.Name {
			cp := e
			prev = &cp
			continue
		}
		kept = append(kept, e)
	}
	if prev != nil && prev.Version == clean.Version && !clean.Force {
		return customRuntimeView{}, fmt.Errorf("%w: %s@%s (pass force=true to overwrite)", errCustomRuntimeAlreadyInstalled, clean.Name, clean.Version)
	}
	for _, other := range kept {
		for _, ob := range other.Bins {
			for _, nb := range clean.Bins {
				if ob.Name == nb.Name {
					return customRuntimeView{}, fmt.Errorf("%w: command %q is already used by custom runtime %s", errCustomRuntimeBadRequest, nb.Name, other.Name)
				}
			}
		}
	}

	versionDir := filepath.Join(m.root, clean.Name, clean.Version)
	parentDir := filepath.Join(m.root, clean.Name)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return customRuntimeView{}, fmt.Errorf("create runtime directory: %w", err)
	}
	stageDst, err := os.MkdirTemp(parentDir, ".staging-*")
	if err != nil {
		return customRuntimeView{}, fmt.Errorf("create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDst) }()

	if err := copyTree(realStage, stageDst); err != nil {
		return customRuntimeView{}, fmt.Errorf("copy staging directory: %w", err)
	}
	if err := rewriteShebangs(stageDst, realStage, versionDir); err != nil {
		return customRuntimeView{}, fmt.Errorf("rewrite script shebangs: %w", err)
	}
	for _, b := range clean.Bins {
		p := filepath.Join(stageDst, filepath.FromSlash(b.Path))
		if info, statErr := os.Stat(p); statErr == nil && info.Mode().IsRegular() {
			_ = os.Chmod(p, info.Mode().Perm()|0o111)
		}
	}

	backupDir := ""
	if _, statErr := os.Stat(versionDir); statErr == nil {
		backupDir = filepath.Join(parentDir, fmt.Sprintf(".backup-%d", time.Now().UnixNano()))
		if err := os.Rename(versionDir, backupDir); err != nil {
			return customRuntimeView{}, fmt.Errorf("stage old version aside: %w", err)
		}
	}
	rollback := func() {
		if backupDir != "" {
			_ = os.RemoveAll(versionDir)
			_ = os.Rename(backupDir, versionDir)
		}
	}
	if err := os.Rename(stageDst, versionDir); err != nil {
		rollback()
		return customRuntimeView{}, fmt.Errorf("move staged version into place: %w", err)
	}

	entry := customRuntimeEntry{
		Name:        clean.Name,
		Version:     clean.Version,
		Description: clean.Description,
		SourceType:  clean.SourceType,
		SourceRef:   clean.SourceRef,
		Bins:        clean.Bins,
		InstalledAt: time.Now().UTC(),
	}
	kept = append(kept, entry)
	sort.Slice(kept, func(i, j int) bool { return kept[i].Name < kept[j].Name })
	if err := m.commitLocked(kept); err != nil {
		_ = os.RemoveAll(versionDir)
		rollback()
		_ = m.writeLinks(entries)
		return customRuntimeView{}, fmt.Errorf("write manifest or links: %w", err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	m.pruneOtherVersions(clean.Name, clean.Version)
	return m.viewOf(entry), nil
}

func (m *CustomRuntimeManager) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	name = strings.TrimSpace(name)
	if !customRuntimeNameRe.MatchString(name) {
		return fmt.Errorf("%w: invalid name %q", errCustomRuntimeBadRequest, name)
	}
	entries := m.readManifest()
	var kept []customRuntimeEntry
	found := false
	for _, e := range entries {
		if e.Name == name {
			found = true
			continue
		}
		kept = append(kept, e)
	}
	if !found {
		return errCustomRuntimeNotFound
	}
	if err := m.commitLocked(kept); err != nil {
		return fmt.Errorf("update links or manifest: %w", err)
	}
	if err := os.RemoveAll(filepath.Join(m.root, name)); err != nil {
		return fmt.Errorf("remove runtime directory: %w", err)
	}
	return nil
}

/* ---------------------------------------------------------------- 内部实现 */

func normalizeCustomRuntimeRequest(req customRuntimeRegisterRequest) (customRuntimeRegisterRequest, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.Version = strings.TrimSpace(req.Version)
	req.Description = strings.TrimSpace(req.Description)
	req.SourceType = strings.TrimSpace(req.SourceType)
	req.SourceRef = strings.TrimSpace(req.SourceRef)
	if !customRuntimeNameRe.MatchString(req.Name) {
		return req, fmt.Errorf("%w: name %q must be lowercase letters/digits/hyphens (max 64)", errCustomRuntimeBadRequest, req.Name)
	}
	if !customRuntimeVersionRe.MatchString(req.Version) || strings.Contains(req.Version, "..") || strings.EqualFold(req.Version, "latest") {
		return req, fmt.Errorf("%w: version %q must be an exact version, not latest or a range", errCustomRuntimeBadRequest, req.Version)
	}
	if req.Description == "" {
		return req, fmt.Errorf("%w: description is required", errCustomRuntimeBadRequest)
	}
	if len([]rune(req.Description)) > 200 {
		return req, fmt.Errorf("%w: description is too long (max 200 characters)", errCustomRuntimeBadRequest)
	}
	switch req.SourceType {
	case customRuntimeSourceURL, customRuntimeSourceNPM, customRuntimeSourcePyPI, customRuntimeSourceOther:
	default:
		return req, fmt.Errorf("%w: source_type must be url, npm, pypi or other", errCustomRuntimeBadRequest)
	}
	if len(req.SourceRef) > 500 {
		return req, fmt.Errorf("%w: source_ref is too long", errCustomRuntimeBadRequest)
	}
	if len(req.Bins) == 0 || len(req.Bins) > customRuntimeMaxBins {
		return req, fmt.Errorf("%w: bins must contain 1-%d commands", errCustomRuntimeBadRequest, customRuntimeMaxBins)
	}
	seen := map[string]bool{}
	for i := range req.Bins {
		b := &req.Bins[i]
		b.Name = strings.TrimSpace(b.Name)
		b.Path = strings.TrimSpace(b.Path)
		if !customRuntimeBinRe.MatchString(b.Name) || customRuntimeReservedBins[b.Name] {
			return req, fmt.Errorf("%w: command name %q is invalid or reserved", errCustomRuntimeBadRequest, b.Name)
		}
		if seen[b.Name] {
			return req, fmt.Errorf("%w: duplicate command name %q", errCustomRuntimeBadRequest, b.Name)
		}
		seen[b.Name] = true
		if b.Path == "" || filepath.IsAbs(b.Path) {
			return req, fmt.Errorf("%w: bins[%d].path must be relative to staging_dir", errCustomRuntimeBadRequest, i)
		}
		rel := filepath.ToSlash(filepath.Clean(b.Path))
		if rel == ".." || strings.HasPrefix(rel, "../") {
			return req, fmt.Errorf("%w: bins[%d].path escapes staging_dir", errCustomRuntimeBadRequest, i)
		}
		b.Path = rel
	}
	return req, nil
}

func (m *CustomRuntimeManager) checkStaging(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: staging_dir must be an absolute path", errCustomRuntimeBadRequest)
	}
	clean := filepath.Clean(dir)
	if clean == "/" {
		return "", fmt.Errorf("%w: staging_dir cannot be the root directory", errCustomRuntimeBadRequest)
	}
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("%w: staging_dir does not exist: %v", errCustomRuntimeBadRequest, err)
	}
	realRoot := m.root
	if r, rerr := filepath.EvalSymlinks(m.root); rerr == nil {
		realRoot = r
	}
	sep := string(os.PathSeparator)
	if real == realRoot || strings.HasPrefix(real, realRoot+sep) || strings.HasPrefix(realRoot, real+sep) {
		return "", fmt.Errorf("%w: staging_dir must not overlap the harness runtime directory", errCustomRuntimeBadRequest)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: staging_dir is not a directory", errCustomRuntimeBadRequest)
	}
	return real, nil
}

func (m *CustomRuntimeManager) checkBins(realStage string, bins []customRuntimeBinLink) error {
	for _, b := range bins {
		target := filepath.Join(realStage, filepath.FromSlash(b.Path))
		realTarget, err := filepath.EvalSymlinks(target)
		if err != nil {
			return fmt.Errorf("%w: command file %s not found: %v", errCustomRuntimeBadRequest, b.Path, err)
		}
		if realTarget != realStage && !strings.HasPrefix(realTarget, realStage+string(os.PathSeparator)) {
			return fmt.Errorf("%w: command %s resolves outside staging_dir (%s)", errCustomRuntimeBadRequest, b.Path, realTarget)
		}
		info, err := os.Stat(realTarget)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: command %s is not a regular file", errCustomRuntimeBadRequest, b.Path)
		}
	}
	return nil
}

func (m *CustomRuntimeManager) viewOf(e customRuntimeEntry) customRuntimeView {
	v := customRuntimeView{customRuntimeEntry: e, Installed: true, Commands: make([]string, 0, len(e.Bins))}
	vDir := filepath.Join(m.root, e.Name, e.Version)
	for _, b := range e.Bins {
		p := filepath.Join(vDir, filepath.FromSlash(b.Path))
		if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
			v.Installed = false
			v.Missing = append(v.Missing, b.Name)
		}
		v.Commands = append(v.Commands, filepath.Join(m.binDir, b.Name))
	}
	if v.Installed {
		v.SizeBytes = dirSizeBytes(vDir)
	}
	return v
}

func (m *CustomRuntimeManager) readManifest() []customRuntimeEntry {
	raw, err := os.ReadFile(m.manifest)
	if err != nil {
		return nil
	}
	var mf customRuntimeManifest
	if json.Unmarshal(raw, &mf) != nil {
		return nil
	}
	out := mf.Entries
	if out == nil {
		out = []customRuntimeEntry{}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *CustomRuntimeManager) commitLocked(entries []customRuntimeEntry) error {
	if entries == nil {
		entries = []customRuntimeEntry{}
	}
	if err := m.writeLinks(entries); err != nil {
		return err
	}
	data, err := json.MarshalIndent(customRuntimeManifest{Entries: entries}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomicMode(m.manifest, data, 0o644)
}

func (m *CustomRuntimeManager) writeLinks(entries []customRuntimeEntry) error {
	if err := os.MkdirAll(m.root, 0o755); err != nil {
		return err
	}
	next, err := os.MkdirTemp(m.root, ".bin-next-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(next) }()
	for _, e := range entries {
		vDir := filepath.Join(m.root, e.Name, e.Version)
		for _, b := range e.Bins {
			link := filepath.Join(next, b.Name)
			target := filepath.Join(vDir, filepath.FromSlash(b.Path))
			if err := os.Symlink(target, link); err != nil {
				return err
			}
		}
	}
	old := filepath.Join(m.root, fmt.Sprintf(".bin-old-%d", time.Now().UnixNano()))
	hadOld := false
	if _, err := os.Lstat(m.binDir); err == nil {
		if err := os.Rename(m.binDir, old); err != nil {
			return err
		}
		hadOld = true
	}
	if err := os.Rename(next, m.binDir); err != nil {
		if hadOld {
			_ = os.Rename(old, m.binDir)
		}
		return err
	}
	if hadOld {
		_ = os.RemoveAll(old)
	}
	return nil
}

func (m *CustomRuntimeManager) pruneOtherVersions(name, keepVersion string) {
	base := filepath.Join(m.root, name)
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keepVersion || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		_ = os.RemoveAll(filepath.Join(base, e.Name()))
	}
}

const (
	customRuntimeMaxCopyDepth = 64
	customRuntimeMaxCopyBytes = 2 << 30 // 2 GiB per registration
)

type customRuntimeCopyBudget struct {
	bytes int64
	// root 是 staging 目录的真实路径（检查符号链接目标是否仍在其中）。
	root string
}

// checkStagingSymlinkTarget 确认 linkPath 处的符号链接 target 仍落在 staging 根内。
//
// 相对目标按链接所在目录解析，绝对目标原样解析；两者都要求最终真实路径在 root 里。
// 悬空链接（目标不存在）按字面路径判断：不允许指向 root 之外。
func checkStagingSymlinkTarget(root, linkPath, target string) error {
	if root == "" {
		return nil
	}
	abs := target
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(filepath.Dir(linkPath), target)
	}
	abs = filepath.Clean(abs)
	// 先按字面判，再用 EvalSymlinks（若存在）判一次：root 本身可能已解析过符号链接。
	rel, err := filepath.Rel(root, abs)
	if err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))) {
		return nil
	}
	if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		if rel, rerr := filepath.Rel(root, resolved); rerr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))) {
			return nil
		}
	}
	return fmt.Errorf("%w: symlink %s points outside staging_dir (%s)", errCustomRuntimeBadRequest, filepath.Base(linkPath), target)
}

func copyTree(src, dst string) error {
	root, err := filepath.EvalSymlinks(src)
	if err != nil {
		root = filepath.Clean(src)
	}
	return copyTreeBudget(src, dst, 0, &customRuntimeCopyBudget{root: root})
}

// copyTreeBudget 把 staging 目录整棵复制进版本目录。
//
// 符号链接按原目标重建（Python venv 的 bin 链接、npm 的 .bin 软链都要靠它保留），
// 但目标必须仍落在 staging 目录内：模型给的 staging 目录里若藏着指向 /etc 或宿主
// 其它可写路径的软链，注册后它就会被原样搬进数据目录，而 runtime 目录在 PATH 里。
// 拒绝时按 bad request 报（注册失败，不产生任何副作用）。
func copyTreeBudget(src, dst string, depth int, budget *customRuntimeCopyBudget) error {
	if depth > customRuntimeMaxCopyDepth {
		return fmt.Errorf("staging directory is nested too deeply (over %d levels)", customRuntimeMaxCopyDepth)
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()|0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		sp := filepath.Join(src, e.Name())
		dp := filepath.Join(dst, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(sp)
			if err != nil {
				return err
			}
			if err := checkStagingSymlinkTarget(budget.root, sp, target); err != nil {
				return err
			}
			if err := os.Symlink(target, dp); err != nil {
				return err
			}
		case e.IsDir():
			if err := copyTreeBudget(sp, dp, depth+1, budget); err != nil {
				return err
			}
		default:
			fi, err := e.Info()
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			budget.bytes += fi.Size()
			if budget.bytes > customRuntimeMaxCopyBytes {
				return fmt.Errorf("staging directory exceeds the 2 GiB copy limit")
			}
			if err := copyFilePerm(sp, dp, fi.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFilePerm(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm|0o400)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// rewriteShebangs 把脚本首行 shebang 里指向旧 staging 路径的前缀替换成落位目录。
// Python venv 的 console script（如 bin/ruff）shebang 写死旧路径，目录一搬就坏。
func rewriteShebangs(dir, oldStage, newStage string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil
		}
		f, openErr := os.Open(p)
		if openErr != nil {
			return nil
		}
		head := make([]byte, 512)
		n, _ := f.Read(head)
		_ = f.Close()
		head = head[:n]
		if !bytes.HasPrefix(head, []byte("#!")) {
			return nil
		}
		nl := bytes.IndexByte(head, '\n')
		if nl < 0 {
			nl = len(head)
		}
		line := string(head[2:nl])
		if !strings.Contains(line, oldStage) {
			return nil
		}
		newLine := strings.ReplaceAll(line, oldStage, newStage)
		data, readErr := os.ReadFile(p)
		if readErr != nil || len(data) < nl {
			return nil
		}
		updated := append([]byte("#!"+newLine), data[nl:]...)
		return os.WriteFile(p, updated, info.Mode().Perm()|0o100)
	})
}
