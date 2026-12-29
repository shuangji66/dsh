package main

// mcp.go —— 控制台对 dsh MCP 服务器的统一管理（直接读写 dsh 的 profile/home patch
// 与 credentials 文件，和 dsh 的 Connectors 页面共用同一份配置）。
//
// 对齐 dsh 的约定（见 @deepseek-ai/dsh-mcp-manager / dsh-client-ui-connectors）：
//   - 每个服务器是 profile patch 里的一条独立行：
//       id: mcp-server-<name>
//       name: '@deepseek-ai/dsh-mcp-manager/server'
//       config: { serverName, transport, command/args/env/cwd, url/headers, ... }
//   - 开关用顶层覆盖项 `{ id: mcp-server-<name>, disabled: true }`（行内不能带 enabled）；
//   - 秘密值不进 patch：值写进 $DSH_HOME/.credentials.yaml 的 refs，配置里只写
//     `${credential:MCP_<NAME>_<FIELD>}`；
//   - 写文件前按 dsh 的协议拿写锁（profile 的 package.json.lock、home patch 锁、
//     credentials 锁），写前重读并比对 revision；YAML 用节点级编辑保留注释/顺序/!!js；
//   - mcp-manager 的 config.servers 与 home patch 里的行只读展示（前者整份替换，
//     后者优先级高于 profile patch，dsh 自己的编辑也不动它们）。
//
// 不做的部分：OAuth 授权/登出、外部工具配置导入、实时连接状态、自定义运行时 MCP。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	mcpServerRowModule  = "@deepseek-ai/dsh-mcp-manager/server"
	mcpServerRowPrefix  = "mcp-server-"
	mcpManagerEntryID   = "mcp-manager"
	mcpPatchLockWait    = 5 * time.Second
	mcpCredentialsFile  = ".credentials.yaml"
	mcpProfileSubdir    = "profiles"
	mcpWebProfileName   = "web"
	mcpPatchFileName    = "cordis.patch.yml"
	mcpExpressionKey    = "__jsExpr"
	mcpDefaultTransport = "stdio"
)

var (
	mcpServerNameRe      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	mcpCredentialRefRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	mcpCredentialTokenRe = regexp.MustCompile(`\$\{credential:([A-Za-z_][A-Za-z0-9_]*)\}`)
	mcpCredentialExactRe = regexp.MustCompile(`^\$\{credential:([A-Za-z_][A-Za-z0-9_]*)\}$`)
)

// errMcpLockTimeout 表示等待 dsh 写锁超时（上层转成 busyf，HTTP 409）。
var errMcpLockTimeout = errors.New("timed out waiting for dsh writer lock")

// mcpKV 是 env / headers 的一行：普通值原样展示；秘密值只展示引用名与是否已配置。
type mcpKV struct {
	Key        string `json:"key"`
	Value      string `json:"value,omitempty"`
	Secret     bool   `json:"secret,omitempty"`
	Ref        string `json:"ref,omitempty"`
	Configured bool   `json:"configured,omitempty"`
}

// mcpServerView 是 MCP 管理页的一行。
type mcpServerView struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Origin         string   `json:"origin"` // profile | home | servers | external
	Transport      string   `json:"transport"`
	Command        string   `json:"command,omitempty"`
	Args           []string `json:"args,omitempty"`
	Env            []mcpKV  `json:"env,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	URL            string   `json:"url,omitempty"`
	Headers        []mcpKV  `json:"headers,omitempty"`
	Enabled        bool     `json:"enabled"`
	Editable       bool     `json:"editable"`
	Removable      bool     `json:"removable"`
	Toggleable     bool     `json:"toggleable"`
	ReadonlyReason string   `json:"readonlyReason,omitempty"`
	Unrecognized   bool     `json:"unrecognized,omitempty"`
	OAuth          bool     `json:"oauth,omitempty"`
	Builtin        bool     `json:"builtin,omitempty"`
}

type mcpListPayload struct {
	Available         bool            `json:"available"`
	ConnectorsEnabled bool            `json:"connectorsEnabled"`
	Revision          string          `json:"revision"`
	Servers           []mcpServerView `json:"servers"`
}

// mcpKVInput 是保存请求里的 env / headers 行。
type mcpKVInput struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
	Ref    string `json:"ref"`
}

type mcpSaveInput struct {
	Revision  string       `json:"revision"`
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Transport string       `json:"transport"`
	Command   string       `json:"command"`
	Args      []string     `json:"args"`
	Env       []mcpKVInput `json:"env"`
	Cwd       string       `json:"cwd"`
	URL       string       `json:"url"`
	Headers   []mcpKVInput `json:"headers"`
}

type mcpToggleInput struct {
	Revision string `json:"revision"`
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
}

type mcpDeleteInput struct {
	Revision string `json:"revision"`
	ID       string `json:"id"`
}

// --- 路径 ---

func mcpPathsFor(renv *RuntimeEnv) (dshHome, profilePatch, homePatch, credentials string, ok bool) {
	dshHome = dshHomeDir(renv)
	if dshHome == "" {
		return "", "", "", "", false
	}
	profilePatch = filepath.Join(dshHome, mcpProfileSubdir, mcpWebProfileName, mcpPatchFileName)
	homePatch = filepath.Join(dshHome, mcpPatchFileName)
	credentials = filepath.Join(dshHome, mcpCredentialsFile)
	return dshHome, profilePatch, homePatch, credentials, true
}

// mcpCredentialRef 与 dsh Connectors 同一套引用命名：大小写、-、_ 归一后相同即视为同一引用。
func mcpCredentialRef(server, field string) string {
	raw := "MCP_" + server + "_" + field
	raw = strings.ToUpper(raw)
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// --- 写锁（复刻 dsh-atomic-write 的 withFileLock：<file>.lock + wx + PID） ---

func mcpLockProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return !errors.Is(err, syscall.ESRCH)
}

func mcpAcquireFileLock(target string, wait time.Duration) (func(), error) {
	lockPath := target + ".lock"
	deadline := time.Now().Add(wait)
	delay := 20 * time.Millisecond
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
			_ = f.Close()
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if raw, rerr := os.ReadFile(lockPath); rerr == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && !mcpLockProcessAlive(pid) {
				_ = os.Remove(lockPath)
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, errMcpLockTimeout
		}
		time.Sleep(delay)
		if delay < 200*time.Millisecond {
			delay *= 2
			if delay > 200*time.Millisecond {
				delay = 200 * time.Millisecond
			}
		}
	}
}

func mcpBusyErr() error {
	return busyf("err_mcp_busy", "其他操作正在写入 dsh 配置，请稍后重试")
}

func mcpLockOrBusy(target string) (func(), error) {
	release, err := mcpAcquireFileLock(target, mcpPatchLockWait)
	if err != nil {
		if errors.Is(err, errMcpLockTimeout) {
			return nil, mcpBusyErr()
		}
		return nil, uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
	}
	return release, nil
}

// --- YAML 节点辅助 ---

type mcpPatchFile struct {
	path   string
	exists bool
	mode   os.FileMode
	doc    yaml.Node
	seq    *yaml.Node
	text   string
}

func mcpLoadPatchFile(path string) (*mcpPatchFile, error) {
	f := &mcpPatchFile{path: path, mode: 0o600}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			f.seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			f.doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{f.seq}}
			return f, nil
		}
		return nil, err
	}
	f.exists = true
	f.text = string(raw)
	if st, err := os.Stat(path); err == nil {
		f.mode = st.Mode().Perm()
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		f.seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		f.doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{f.seq}}
		return f, nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && (root.Tag == "!!null" || root.Value == "" || root.Value == "null") {
		root.Kind = yaml.SequenceNode
		root.Tag = "!!seq"
		root.Value = ""
		root.Content = nil
	}
	if root.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s must be a YAML sequence", path)
	}
	f.doc = doc
	f.seq = root
	return f, nil
}

func (f *mcpPatchFile) encode() ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&f.doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func yamlMapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func yamlMapHas(m *yaml.Node, key string) bool {
	return yamlMapGet(m, key) != nil
}

func yamlMapSet(m *yaml.Node, key string, val *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, yamlStringNode(key), val)
}

func yamlMapDelete(m *yaml.Node, key string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return true
		}
	}
	return false
}

func yamlScalarString(n *yaml.Node) (string, bool) {
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", false
	}
	return n.Value, true
}

func yamlScalarBool(n *yaml.Node) (bool, bool) {
	if n == nil || n.Kind != yaml.ScalarNode {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(n.Value)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

func yamlHasExpression(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	if n.Tag == "tag:yaml.org,2002:js" || n.Tag == "!!js" || strings.HasSuffix(n.Tag, ":js") {
		return true
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == mcpExpressionKey {
				return true
			}
			if yamlHasExpression(n.Content[i+1]) {
				return true
			}
		}
	}
	if n.Kind == yaml.SequenceNode {
		for _, c := range n.Content {
			if yamlHasExpression(c) {
				return true
			}
		}
	}
	return false
}

func yamlStringNode(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func yamlBoolNode(b bool) *yaml.Node {
	v := "false"
	if b {
		v = "true"
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: v}
}

func yamlStringSeq(items []string) *yaml.Node {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, s := range items {
		seq.Content = append(seq.Content, yamlStringNode(s))
	}
	return seq
}

func yamlStringMap(m map[string]string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		node.Content = append(node.Content, yamlStringNode(k), yamlStringNode(m[k]))
	}
	return node
}

func yamlNodeFromAny(v interface{}) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, err
	}
	return &n, nil
}

func yamlMapToGo(n *yaml.Node) (map[string]interface{}, error) {
	if n == nil {
		return map[string]interface{}{}, nil
	}
	var out map[string]interface{}
	if err := n.Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]interface{}{}
	}
	return out, nil
}

func yamlCollectCredentialRefs(n *yaml.Node, out map[string]bool) {
	if n == nil {
		return
	}
	if n.Kind == yaml.ScalarNode {
		for _, m := range mcpCredentialTokenRe.FindAllStringSubmatch(n.Value, -1) {
			out[m[1]] = true
		}
		return
	}
	for _, c := range n.Content {
		yamlCollectCredentialRefs(c, out)
	}
}

// --- 文件原子写与凭据文件行级手术 ---

func writeFileAtomicMode(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func mcpReadCredentialRefs(path string) map[string]string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Refs map[string]string `yaml:"refs"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	return doc.Refs
}

// mcpCredentialsEdit 只在 refs: 块内做行级增删改，保留文件其余字节与注释。
// sets 是新增/更新的 ref → 明文值；removes 是要删除的 ref 名。
func mcpCredentialsEdit(text string, sets map[string]string, removes map[string]bool) string {
	if text == "" {
		text = "version: 1\n"
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	lines := strings.SplitAfter(text, "\n")
	// SplitAfter 会产生末尾空串，去掉它，最后再补换行。
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	quote := func(v string) string { return strconv.Quote(v) }
	refsStart := -1
	for i, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmed, "refs:") && !strings.HasPrefix(trimmed, " ") && !strings.HasPrefix(trimmed, "\t") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "refs:"))
			if rest == "" || strings.HasPrefix(rest, "#") {
				refsStart = i
				break
			}
			// flow 风格（refs: { ... }）：行级手术处理不了，退回 yaml.v3 节点编辑。
			return mcpCredentialsEditYAML(text, sets, removes)
		}
	}
	remaining := map[string]string{}
	for k, v := range sets {
		remaining[k] = v
	}
	// refs 块的范围：[start+1, end)，遇到下一个顶格非空行结束。
	blockEnd := func(start int) int {
		end := start + 1
		for end < len(lines) {
			line := lines[end]
			if line == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "#") {
				end++
				continue
			}
			break
		}
		return end
	}
	keyLineRe := regexp.MustCompile(`^  ([A-Za-z_][A-Za-z0-9_]*):`)
	consumeContinuation := func(start int, end int) int {
		i := start + 1
		for i < end {
			line := lines[i]
			if strings.HasPrefix(line, "   ") || strings.HasPrefix(line, "\t") {
				i++
				continue
			}
			break
		}
		return i
	}
	if refsStart < 0 {
		if len(remaining) == 0 {
			return strings.Join(lines, "")
		}
		var ins []string
		ins = append(ins, "refs:\n")
		keys := make([]string, 0, len(remaining))
		for k := range remaining {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			ins = append(ins, "  "+k+": "+quote(remaining[k])+"\n")
		}
		// 插在 records: 之前，否则追加到文件末尾。
		idx := len(lines)
		for i, line := range lines {
			if strings.HasPrefix(line, "records:") {
				idx = i
				break
			}
		}
		out := make([]string, 0, len(lines)+len(ins))
		out = append(out, lines[:idx]...)
		out = append(out, ins...)
		out = append(out, lines[idx:]...)
		return strings.Join(out, "")
	}
	end := blockEnd(refsStart)
	var out []string
	out = append(out, lines[:refsStart+1]...)
	for i := refsStart + 1; i < end; {
		line := lines[i]
		if m := keyLineRe.FindStringSubmatch(line); m != nil {
			key := m[1]
			next := consumeContinuation(i, end)
			if removes[key] {
				i = next
				continue
			}
			if val, ok := remaining[key]; ok {
				out = append(out, "  "+key+": "+quote(val)+"\n")
				delete(remaining, key)
				i = next
				continue
			}
		}
		out = append(out, line)
		i++
	}
	if len(remaining) > 0 {
		keys := make([]string, 0, len(remaining))
		for k := range remaining {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, "  "+k+": "+quote(remaining[k])+"\n")
		}
	}
	out = append(out, lines[end:]...)
	return strings.Join(out, "")
}

// mcpCredentialsEditYAML 是 flow 风格 refs 的兜底：整份用 yaml.v3 节点编辑后重写。
func mcpCredentialsEditYAML(text string, sets map[string]string, removes map[string]bool) string {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil || doc.Kind == 0 || len(doc.Content) == 0 {
		return text
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return text
	}
	refs := yamlMapGet(root, "refs")
	if refs == nil || refs.Kind != yaml.MappingNode {
		refs = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlMapSet(root, "refs", refs)
	}
	for key := range removes {
		yamlMapDelete(refs, key)
	}
	for key, val := range sets {
		yamlMapSet(refs, key, yamlStringNode(val))
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return text
	}
	_ = enc.Close()
	return buf.String()
}

// --- patch 解析 ---

type mcpPatchIndex struct {
	file         *mcpPatchFile
	order        []string
	inserts      map[string]*yaml.Node
	insertLists  map[string]*yaml.Node
	insertItems  map[string]*yaml.Node
	overrides    map[string]*yaml.Node
	overrideList map[string][]*yaml.Node
	managerCfg   *yaml.Node
	hasManager   bool
}

func mcpIndexPatch(file *mcpPatchFile) *mcpPatchIndex {
	idx := &mcpPatchIndex{
		file:         file,
		inserts:      map[string]*yaml.Node{},
		insertLists:  map[string]*yaml.Node{},
		insertItems:  map[string]*yaml.Node{},
		overrides:    map[string]*yaml.Node{},
		overrideList: map[string][]*yaml.Node{},
	}
	seen := map[string]bool{}
	addOrder := func(id string) {
		if !seen[id] {
			seen[id] = true
			idx.order = append(idx.order, id)
		}
	}
	for _, item := range file.seq.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		if ins := yamlMapGet(item, "insert"); ins != nil && ins.Kind == yaml.SequenceNode {
			for _, row := range ins.Content {
				if row.Kind != yaml.MappingNode {
					continue
				}
				id, _ := yamlScalarString(yamlMapGet(row, "id"))
				name, _ := yamlScalarString(yamlMapGet(row, "name"))
				if id == "" {
					continue
				}
				if name == mcpServerRowModule || strings.HasPrefix(id, mcpServerRowPrefix) {
					idx.inserts[id] = row
					idx.insertLists[id] = ins
					idx.insertItems[id] = item
					addOrder(id)
				}
			}
			continue
		}
		id, _ := yamlScalarString(yamlMapGet(item, "id"))
		if id == "" {
			continue
		}
		if id == mcpManagerEntryID {
			if cfg := yamlMapGet(item, "config"); cfg != nil && cfg.Kind == yaml.MappingNode {
				idx.managerCfg = cfg
				idx.hasManager = true
			}
		}
		name, _ := yamlScalarString(yamlMapGet(item, "name"))
		if strings.HasPrefix(id, mcpServerRowPrefix) || name == mcpServerRowModule {
			idx.overrides[id] = item
			idx.overrideList[id] = append(idx.overrideList[id], item)
			addOrder(id)
		}
	}
	return idx
}

// --- 条目解码 / 视图 ---

type mcpEntryConfig struct {
	ServerName string            `yaml:"serverName"`
	Transport  string            `yaml:"transport"`
	Command    string            `yaml:"command"`
	Args       []string          `yaml:"args"`
	Env        map[string]string `yaml:"env"`
	Cwd        string            `yaml:"cwd"`
	URL        string            `yaml:"url"`
	Headers    map[string]string `yaml:"headers"`
	Enabled    *bool             `yaml:"enabled"`
}

func mcpDecodeEntry(node *yaml.Node) (mcpEntryConfig, bool) {
	var cfg mcpEntryConfig
	if node == nil || node.Kind != yaml.MappingNode {
		return cfg, false
	}
	if yamlHasExpression(node) {
		return cfg, false
	}
	if err := node.Decode(&cfg); err != nil {
		return cfg, false
	}
	return cfg, true
}

func mcpRowsFromMap(m map[string]string, refs map[string]string) []mcpKV {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]mcpKV, 0, len(keys))
	for _, k := range keys {
		v := m[k]
		if mm := mcpCredentialExactRe.FindStringSubmatch(v); mm != nil {
			_, configured := refs[mm[1]]
			out = append(out, mcpKV{Key: k, Secret: true, Ref: mm[1], Configured: configured})
		} else {
			out = append(out, mcpKV{Key: k, Value: v})
		}
	}
	return out
}

type mcpRowInfo struct {
	view               mcpServerView
	profileInsert      *yaml.Node
	profileInsertList  *yaml.Node
	profileInsertItem  *yaml.Node
	profileOverrides   []*yaml.Node
	profileOverride    *yaml.Node
	homeInsert         *yaml.Node
	homeOverride       *yaml.Node
	configNode         *yaml.Node
	profileConfigOwner *yaml.Node // 编辑时替换 config 的节点（profile 的 insert 行或 override 项）
	profileConfigIsRow bool
	previousConfig     map[string]interface{}
	previousConfigNode *yaml.Node
}

type mcpState struct {
	views   []mcpServerView
	rows    map[string]*mcpRowInfo
	servers map[string]bool // servers map 条目名（用于重名判断）
}

func mcpDisabledOf(node *yaml.Node) (bool, bool) {
	if node == nil {
		return false, false
	}
	return yamlScalarBool(yamlMapGet(node, "disabled"))
}

func mcpBuildState(profile, home *mcpPatchFile, refs map[string]string) (*mcpState, error) {
	pidx := mcpIndexPatch(profile)
	hidx := mcpIndexPatch(home)
	st := &mcpState{rows: map[string]*mcpRowInfo{}, servers: map[string]bool{}}
	var ids []string
	seen := map[string]bool{}
	for _, id := range append(append([]string{}, pidx.order...), hidx.order...) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		pRow := pidx.inserts[id]
		hRow := hidx.inserts[id]
		pOvr := pidx.overrides[id]
		hOvr := hidx.overrides[id]
		if pRow == nil && hRow == nil && pOvr == nil && hOvr == nil {
			continue
		}
		info := &mcpRowInfo{
			profileInsert:     pRow,
			profileInsertList: pidx.insertLists[id],
			profileInsertItem: pidx.insertItems[id],
			profileOverrides:  pidx.overrideList[id],
			profileOverride:   pOvr,
			homeInsert:        hRow,
			homeOverride:      hOvr,
		}
		// 生效 config：home override > profile override > home insert > profile insert。
		cfgNode := (*yaml.Node)(nil)
		if hOvr != nil {
			cfgNode = yamlMapGet(hOvr, "config")
		}
		if cfgNode == nil && pOvr != nil {
			cfgNode = yamlMapGet(pOvr, "config")
		}
		if cfgNode == nil && hRow != nil {
			cfgNode = yamlMapGet(hRow, "config")
		}
		if cfgNode == nil && pRow != nil {
			cfgNode = yamlMapGet(pRow, "config")
		}
		info.configNode = cfgNode
		if pRow != nil {
			if pOvr != nil && yamlMapGet(pOvr, "config") != nil {
				info.profileConfigOwner = pOvr
			} else {
				info.profileConfigOwner = pRow
				info.profileConfigIsRow = true
			}
		}
		// 生效 disabled：home override > profile override > 行自身。
		disabled := false
		if v, ok := mcpDisabledOf(pRow); ok {
			disabled = v
		}
		if v, ok := mcpDisabledOf(hRow); ok {
			disabled = v
		}
		if v, ok := mcpDisabledOf(pOvr); ok {
			disabled = v
		}
		if v, ok := mcpDisabledOf(hOvr); ok {
			disabled = v
		}
		homeBlocked := hRow != nil || hOvr != nil
		view := mcpServerView{
			ID:         id,
			Name:       strings.TrimPrefix(id, mcpServerRowPrefix),
			Origin:     "profile",
			Enabled:    !disabled,
			Editable:   pRow != nil && !homeBlocked,
			Removable:  pRow != nil && !homeBlocked,
			Toggleable: (pRow != nil || pOvr != nil) && !homeBlocked,
		}
		if pRow == nil {
			if hRow != nil {
				view.Origin = "home"
				view.ReadonlyReason = "home"
			} else {
				view.Origin = "external"
				view.ReadonlyReason = "external"
			}
		} else if homeBlocked {
			view.ReadonlyReason = "home"
		}
		// 解码配置。
		if cfgNode == nil {
			// 只有 override、看不到配置的行（bundle 等其它层提供的行）：只允许开关覆盖。
			if view.Origin == "external" {
				view.ReadonlyReason = "external"
			} else {
				view.Unrecognized = true
				view.ReadonlyReason = "unrecognized"
			}
			view.Transport = mcpDefaultTransport
		} else {
			if pRow != nil && yamlMapHas(cfgNode, "enabled") {
				// 独立行带 enabled 会被 dsh 拒绝激活：只读展示。
				view.Unrecognized = true
				view.ReadonlyReason = "unrecognized"
			}
			cfg, ok := mcpDecodeEntry(cfgNode)
			if !ok {
				view.Unrecognized = true
				view.ReadonlyReason = "unrecognized"
				view.Transport = mcpDefaultTransport
			} else {
				if cfg.ServerName != "" {
					view.Name = cfg.ServerName
				}
				view.Transport = cfg.Transport
				if view.Transport != "stdio" && view.Transport != "streamable-http" {
					view.Unrecognized = true
					view.ReadonlyReason = "unrecognized"
				}
				view.OAuth = yamlMapHas(cfgNode, "oauth")
				if view.Transport == "streamable-http" {
					view.URL = cfg.URL
					view.Headers = mcpRowsFromMap(cfg.Headers, refs)
				} else {
					view.Command = cfg.Command
					view.Args = cfg.Args
					view.Env = mcpRowsFromMap(cfg.Env, refs)
					view.Cwd = cfg.Cwd
				}
			}
		}
		if id == builtinRuntimeMcpRowID {
			view.Builtin = true
			view.Editable = false
			view.Removable = false
			if view.ReadonlyReason == "" {
				view.ReadonlyReason = "builtin"
			}
		}
		if view.Unrecognized {
			view.Editable = false
			view.Removable = false
			view.Toggleable = false
		}
		if pRow != nil {
			prev, _ := yamlMapToGo(cfgNode)
			info.previousConfig = prev
			info.previousConfigNode = cfgNode
		}
		info.view = view
		st.rows[id] = info
		st.views = append(st.views, view)
	}
	// mcp-manager 的 config.servers（home 覆盖 profile；整份替换）。
	var serversNode *yaml.Node
	if hidx.hasManager {
		serversNode = yamlMapGet(hidx.managerCfg, "servers")
	} else if pidx.hasManager {
		serversNode = yamlMapGet(pidx.managerCfg, "servers")
	}
	if serversNode != nil && serversNode.Kind == yaml.MappingNode {
		names := make([]string, 0, len(serversNode.Content)/2)
		entries := map[string]*yaml.Node{}
		for i := 0; i+1 < len(serversNode.Content); i += 2 {
			name := serversNode.Content[i].Value
			names = append(names, name)
			entries[name] = serversNode.Content[i+1]
		}
		sort.Strings(names)
		for _, name := range names {
			node := entries[name]
			st.servers[name] = true
			view := mcpServerView{
				ID:             "servers:" + name,
				Name:           name,
				Origin:         "servers",
				Transport:      mcpDefaultTransport,
				Enabled:        true,
				ReadonlyReason: "servers",
			}
			cfg, ok := mcpDecodeEntry(node)
			if !ok {
				view.Unrecognized = true
				view.ReadonlyReason = "unrecognized"
			} else {
				if cfg.Transport != "" {
					view.Transport = cfg.Transport
				}
				if cfg.Enabled != nil {
					view.Enabled = *cfg.Enabled
				}
				if view.Transport == "streamable-http" {
					view.URL = cfg.URL
					view.Headers = mcpRowsFromMap(cfg.Headers, refs)
				} else {
					view.Command = cfg.Command
					view.Args = cfg.Args
					view.Env = mcpRowsFromMap(cfg.Env, refs)
					view.Cwd = cfg.Cwd
				}
			}
			st.views = append(st.views, view)
		}
	}
	if st.views == nil {
		st.views = []mcpServerView{}
	}
	return st, nil
}

func mcpRevision(views []mcpServerView) string {
	raw, _ := json.Marshal(views)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func (m *AdminMux) mcpCurrentPayload() (*mcpListPayload, error) {
	payload, _, err := m.mcpSnapshot()
	return payload, err
}

// mcpConnectorsUIEnabled 报告 dsh 的「连接器」界面插件是否启用。
// 它只是实验性的管理 UI，与 MCP 实际运行无关；页面仅据此给一条提示。
func mcpConnectorsUIEnabled(renv *RuntimeEnv) bool {
	dshHome, _, _, _, ok := mcpPathsFor(renv)
	if !ok {
		return false
	}
	bundles, err := readProfileBundles(filepath.Join(dshHome, mcpProfileSubdir, mcpWebProfileName))
	if err != nil {
		return false
	}
	for _, b := range bundles {
		if b == "@deepseek-ai/dsh-client-ui-connectors" {
			return true
		}
	}
	return false
}

// mcpPatchRowDisabled 读取 patch 里针对某个行 id 的最后一次 disabled 覆盖。
func mcpPatchRowDisabled(seq *yaml.Node, id string) (bool, bool) {
	disabled, found := false, false
	for _, item := range seq.Content {
		if item.Kind != yaml.MappingNode || yamlMapHas(item, "insert") {
			continue
		}
		if v, _ := yamlScalarString(yamlMapGet(item, "id")); v != id {
			continue
		}
		if d, ok := mcpDisabledOf(item); ok {
			disabled, found = d, true
		}
	}
	return disabled, found
}

func (m *AdminMux) mcpSnapshot() (*mcpListPayload, *mcpState, error) {
	_, profilePatch, homePatch, credPath, ok := mcpPathsFor(m.renv)
	if !ok {
		return &mcpListPayload{Available: false, Servers: []mcpServerView{}}, nil, nil
	}
	profile, err := mcpLoadPatchFile(profilePatch)
	if err != nil {
		return nil, nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	home, err := mcpLoadPatchFile(homePatch)
	if err != nil {
		return nil, nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	refs := mcpReadCredentialRefs(credPath)
	st, err := mcpBuildState(profile, home, refs)
	if err != nil {
		return nil, nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	connectorsEnabled := mcpConnectorsUIEnabled(m.renv)
	if connectorsEnabled {
		if d, ok := mcpPatchRowDisabled(profile.seq, "client-ui-connectors"); ok && d {
			connectorsEnabled = false
		}
		if d, ok := mcpPatchRowDisabled(home.seq, "client-ui-connectors"); ok {
			connectorsEnabled = !d
		}
	}
	return &mcpListPayload{
		Available:         true,
		ConnectorsEnabled: connectorsEnabled,
		Revision:          mcpRevision(st.views),
		Servers:           st.views,
	}, st, nil
}

// --- 保存 / 开关 / 删除 ---

func mcpTrimArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		a = strings.TrimSpace(a)
		if a != "" {
			out = append(out, a)
		}
	}
	return out
}

func mcpKVMap(rows []mcpKVInput, name, prefix string, previousRefs map[string]bool, secrets map[string]string) (map[string]string, []string, error) {
	seenKeys := map[string]bool{}
	seenRefs := map[string]bool{}
	out := map[string]string{}
	var refs []string
	for _, row := range rows {
		key := strings.TrimSpace(row.Key)
		if key == "" {
			return nil, nil, uiErr("err_mcp_field_missing", "字段名不能为空")
		}
		if key == mcpExpressionKey {
			return nil, nil, uiErr("err_mcp_field_reserved", "字段名不能是 %s", "field", mcpExpressionKey)
		}
		normKey := mcpCredentialRef("", key)
		if seenKeys[normKey] {
			return nil, nil, uiErr("err_mcp_field_duplicate", "字段「%s」重复", "field", key)
		}
		seenKeys[normKey] = true
		if !row.Secret {
			out[key] = row.Value
			continue
		}
		ref := strings.TrimSpace(row.Ref)
		if ref == "" {
			ref = mcpCredentialRef(name, prefix+"_"+key)
		}
		if !mcpCredentialRefRe.MatchString(ref) {
			return nil, nil, uiErr("err_mcp_secret_ref_invalid", "凭据引用「%s」不合法", "ref", ref)
		}
		// 已有条目里用户手写的任意 ref 允许原样保留（与 dsh Connectors 一致）；
		// 新生成的引用必须落在该服务器自己的 MCP_<NAME>_ 前缀下。
		if !previousRefs[ref] && !strings.HasPrefix(ref, mcpCredentialRef(name, "")) {
			return nil, nil, uiErr("err_mcp_secret_ref_foreign", "凭据引用「%s」不属于该服务器", "ref", ref)
		}
		if seenRefs[ref] {
			return nil, nil, uiErr("err_mcp_field_duplicate", "字段「%s」重复", "field", key)
		}
		seenRefs[ref] = true
		if row.Value != "" {
			secrets[ref] = row.Value
		} else if !previousRefs[ref] {
			return nil, nil, uiErr("err_mcp_secret_missing", "密钥字段「%s」缺少值", "field", key)
		}
		out[key] = "${credential:" + ref + "}"
		refs = append(refs, ref)
	}
	return out, refs, nil
}

func mcpBuildConfigNode(name string, in mcpSaveInput, previous map[string]interface{}, previousRefs map[string]bool, secrets map[string]string) (*yaml.Node, []string, []string, error) {
	transport := strings.TrimSpace(in.Transport)
	if transport != "stdio" && transport != "streamable-http" {
		return nil, nil, nil, uiErr("err_mcp_transport_invalid", "不支持的传输类型")
	}
	owned := map[string]bool{
		"serverName": true, "transport": true, "command": true, "args": true,
		"env": true, "cwd": true, "url": true, "headers": true, "enabled": true,
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	add := func(k string, v *yaml.Node) {
		node.Content = append(node.Content, yamlStringNode(k), v)
	}
	add("serverName", yamlStringNode(name))
	add("transport", yamlStringNode(transport))
	var secretRefs []string
	if transport == "stdio" {
		command := strings.TrimSpace(in.Command)
		if command == "" {
			return nil, nil, nil, uiErr("err_mcp_command_required", "stdio 服务器必须填写命令")
		}
		envMap, refs, err := mcpKVMap(in.Env, name, "ENV", previousRefs, secrets)
		if err != nil {
			return nil, nil, nil, err
		}
		secretRefs = refs
		add("command", yamlStringNode(command))
		if args := mcpTrimArgs(in.Args); len(args) > 0 {
			add("args", yamlStringSeq(args))
		}
		if len(envMap) > 0 {
			add("env", yamlStringMap(envMap))
		}
		if cwd := strings.TrimSpace(in.Cwd); cwd != "" {
			add("cwd", yamlStringNode(cwd))
		}
	} else {
		rawURL := strings.TrimSpace(in.URL)
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, nil, nil, uiErr("err_mcp_url_invalid", "URL 必须是 http 或 https 地址")
		}
		headersMap, refs, err := mcpKVMap(in.Headers, name, "HEADER", previousRefs, secrets)
		if err != nil {
			return nil, nil, nil, err
		}
		secretRefs = refs
		add("url", yamlStringNode(rawURL))
		if len(headersMap) > 0 {
			add("headers", yamlStringMap(headersMap))
		}
	}
	// 保留表单不编辑的字段（oauth / reconnect / 超时 / toolLoading 等）。
	keys := make([]string, 0, len(previous))
	for k := range previous {
		if owned[k] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vn, err := yamlNodeFromAny(previous[k])
		if err != nil {
			return nil, nil, nil, uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
		}
		add(k, vn)
	}
	// 汇总条目里所有凭据引用（含保留字段与命令/URL 里的模板）。
	allRefsSet := map[string]bool{}
	yamlCollectCredentialRefs(node, allRefsSet)
	allRefs := make([]string, 0, len(allRefsSet))
	for r := range allRefsSet {
		allRefs = append(allRefs, r)
	}
	sort.Strings(allRefs)
	// owned 引用（以该服务器前缀开头）用于校验跨服务器冲突与清理。
	prefix := mcpCredentialRef(name, "")
	var ownedRefs []string
	for _, r := range allRefs {
		if strings.HasPrefix(r, prefix) {
			ownedRefs = append(ownedRefs, r)
		}
	}
	_ = secretRefs
	return node, ownedRefs, allRefs, nil
}

func mcpViewRefs(v mcpServerView) map[string]bool {
	out := map[string]bool{}
	addStr := func(s string) {
		for _, m := range mcpCredentialTokenRe.FindAllStringSubmatch(s, -1) {
			out[m[1]] = true
		}
	}
	addKV := func(rows []mcpKV) {
		for _, r := range rows {
			if r.Secret && r.Ref != "" {
				out[r.Ref] = true
			}
			addStr(r.Value)
		}
	}
	addStr(v.Command)
	addStr(v.URL)
	addStr(v.Cwd)
	for _, a := range v.Args {
		addStr(a)
	}
	addKV(v.Env)
	addKV(v.Headers)
	return out
}

func mcpFindOverrideItem(seq *yaml.Node, id string) *yaml.Node {
	for i := len(seq.Content) - 1; i >= 0; i-- {
		item := seq.Content[i]
		if item.Kind != yaml.MappingNode || yamlMapHas(item, "insert") {
			continue
		}
		if v, _ := yamlScalarString(yamlMapGet(item, "id")); v != id {
			continue
		}
		return item
	}
	return nil
}

func mcpOverrideIsOnlySwitch(item *yaml.Node) bool {
	if item == nil || item.Kind != yaml.MappingNode || item.Anchor != "" {
		return false
	}
	if len(item.Content)%2 != 0 {
		return false
	}
	for i := 0; i+1 < len(item.Content); i += 2 {
		k := item.Content[i]
		v := item.Content[i+1]
		if k.Anchor != "" || v.Anchor != "" || k.Kind != yaml.ScalarNode || v.Kind != yaml.ScalarNode {
			return false
		}
		if k.Value != "id" && k.Value != "disabled" {
			return false
		}
	}
	return true
}

func mcpAppendOverride(seq *yaml.Node, id string, disabled bool) {
	item := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	item.Content = append(item.Content,
		yamlStringNode("id"), yamlStringNode(id),
		yamlStringNode("disabled"), yamlBoolNode(disabled),
	)
	seq.Content = append(seq.Content, item)
}

func mcpRemoveNode(seq *yaml.Node, target *yaml.Node) {
	out := seq.Content[:0]
	for _, item := range seq.Content {
		if item == target {
			continue
		}
		out = append(out, item)
	}
	seq.Content = out
}

func mcpRemoveOverrideItems(seq *yaml.Node, id string) {
	out := seq.Content[:0]
	for _, item := range seq.Content {
		if item.Kind == yaml.MappingNode && !yamlMapHas(item, "insert") {
			if v, _ := yamlScalarString(yamlMapGet(item, "id")); v == id {
				continue
			}
		}
		out = append(out, item)
	}
	seq.Content = out
}

func mcpRemoveInsertRow(seq *yaml.Node, id string) {
	out := seq.Content[:0]
	for _, item := range seq.Content {
		if item.Kind == yaml.MappingNode {
			if ins := yamlMapGet(item, "insert"); ins != nil && ins.Kind == yaml.SequenceNode {
				kept := ins.Content[:0]
				for _, row := range ins.Content {
					if row.Kind == yaml.MappingNode {
						if v, _ := yamlScalarString(yamlMapGet(row, "id")); v == id {
							continue
						}
					}
					kept = append(kept, row)
				}
				ins.Content = kept
				if len(ins.Content) == 0 {
					continue
				}
			}
		}
		out = append(out, item)
	}
	seq.Content = out
}

func mcpAppendInsertRow(seq *yaml.Node, id string, config *yaml.Node) {
	row := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	row.Content = append(row.Content,
		yamlStringNode("id"), yamlStringNode(id),
		yamlStringNode("name"), yamlStringNode(mcpServerRowModule),
		yamlStringNode("config"), config,
	)
	// 与 dsh config-editor 的 insert() 一致：优先追加到最后一个 insert 项，否则新建一项。
	if n := len(seq.Content); n > 0 {
		last := seq.Content[n-1]
		if last.Kind == yaml.MappingNode && !yamlMapHas(last, "id") {
			if ins := yamlMapGet(last, "insert"); ins != nil && ins.Kind == yaml.SequenceNode {
				ins.Content = append(ins.Content, row)
				return
			}
		}
	}
	item := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	item.Content = append(item.Content, yamlStringNode("insert"), &yaml.Node{
		Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{row},
	})
	seq.Content = append(seq.Content, item)
}

func mcpPatchRefs(profile, home *mcpPatchFile) map[string]bool {
	refs := map[string]bool{}
	yamlCollectCredentialRefs(profile.seq, refs)
	yamlCollectCredentialRefs(home.seq, refs)
	return refs
}

func mcpWritePatchAndCredentials(profile *mcpPatchFile, home *mcpPatchFile, credPath string, credText string, credSets map[string]string, credRemoves map[string]bool) error {
	data, err := profile.encode()
	if err != nil {
		return uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
	}
	if err := writeFileAtomicMode(profile.path, data, profile.mode); err != nil {
		return uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
	}
	rollback := func() {
		if profile.exists {
			_ = writeFileAtomicMode(profile.path, []byte(profile.text), profile.mode)
		} else {
			_ = os.Remove(profile.path)
		}
	}
	if len(credSets) > 0 || len(credRemoves) > 0 {
		newCred := mcpCredentialsEdit(credText, credSets, credRemoves)
		credMode := os.FileMode(0o600)
		if st, err := os.Stat(credPath); err == nil {
			credMode = st.Mode().Perm()
		}
		if err := writeFileAtomicMode(credPath, []byte(newCred), credMode); err != nil {
			rollback()
			return uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
		}
	}
	_ = home
	return nil
}

func (m *AdminMux) mcpLockPatches(profilePatch, homePatch string) (func(), error) {
	profileDir := filepath.Dir(profilePatch)
	for _, dir := range []string{profileDir, filepath.Dir(homePatch)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
		}
	}
	// 与 dsh config-editor 相同的锁顺序：profile 写锁 → home patch 锁。
	r1, err := mcpLockOrBusy(filepath.Join(profileDir, "package.json"))
	if err != nil {
		return nil, err
	}
	r2, err := mcpLockOrBusy(homePatch)
	if err != nil {
		r1()
		return nil, err
	}
	return func() {
		r2()
		r1()
	}, nil
}

func (m *AdminMux) mcpLockAll(profilePatch, homePatch, credPath string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(credPath), 0o755); err != nil {
		return nil, uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
	}
	releasePatches, err := m.mcpLockPatches(profilePatch, homePatch)
	if err != nil {
		return nil, err
	}
	r3, err := mcpLockOrBusy(credPath)
	if err != nil {
		releasePatches()
		return nil, err
	}
	return func() {
		r3()
		releasePatches()
	}, nil
}

func (m *AdminMux) mcpSaveServer(in mcpSaveInput) (*mcpListPayload, error) {
	_, profilePatch, homePatch, credPath, ok := mcpPathsFor(m.renv)
	if !ok {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", "dsh home is unknown")
	}
	if m.pluginProfileWriteBusy() {
		return nil, mcpBusyErr()
	}
	release, err := m.mcpLockAll(profilePatch, homePatch, credPath)
	if err != nil {
		return nil, err
	}
	defer release()

	profile, err := mcpLoadPatchFile(profilePatch)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	home, err := mcpLoadPatchFile(homePatch)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	credText := ""
	if raw, err := os.ReadFile(credPath); err == nil {
		credText = string(raw)
	} else if !os.IsNotExist(err) {
		return nil, uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
	}
	refs := mcpReadCredentialRefs(credPath)
	st, err := mcpBuildState(profile, home, refs)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	if in.Revision != mcpRevision(st.views) {
		return nil, busyf("err_mcp_conflict", "MCP 配置已被修改，请刷新后重试")
	}

	var (
		name          string
		id            string
		previous      map[string]interface{}
		previousRefs  map[string]bool
		previousOwned []string
		editing       bool
		row           *mcpRowInfo
	)
	if strings.TrimSpace(in.ID) != "" {
		editing = true
		id = in.ID
		row = st.rows[id]
		if row == nil {
			return nil, uiErr("err_mcp_not_found", "MCP 服务器不存在或已被删除")
		}
		if !row.view.Editable {
			if row.view.Unrecognized {
				return nil, uiErr("err_mcp_unrecognized", "该条目无法识别（含表达式或缺少必要字段），不支持编辑")
			}
			return nil, uiErr("err_mcp_readonly", "该 MCP 服务器不可编辑")
		}
		name = row.view.Name
		if n := strings.TrimSpace(in.Name); n != "" && n != name {
			return nil, uiErr("err_mcp_name_immutable", "服务器创建后不能改名")
		}
		previous = row.previousConfig
		previousRefs = map[string]bool{}
		yamlCollectCredentialRefs(row.configNode, previousRefs)
		prevOwnedSet := map[string]bool{}
		yamlCollectCredentialRefs(row.configNode, prevOwnedSet)
		prefix := mcpCredentialRef(name, "")
		for r := range prevOwnedSet {
			if strings.HasPrefix(r, prefix) {
				previousOwned = append(previousOwned, r)
			}
		}
	} else {
		name = strings.TrimSpace(in.Name)
		if !mcpServerNameRe.MatchString(name) {
			return nil, uiErr("err_mcp_name_invalid", "名称只能包含字母、数字、-、_，长度 1-32")
		}
		id = mcpServerRowPrefix + name
		if st.rows[id] != nil || st.servers[name] {
			return nil, uiErr("err_mcp_name_taken", "名称与已有 MCP 服务器冲突（忽略大小写、- 和 _）")
		}
		prefix := mcpCredentialRef(name, "")
		for _, v := range st.views {
			if v.Name != "" && mcpCredentialRef(v.Name, "") == prefix {
				return nil, uiErr("err_mcp_name_taken", "名称与已有 MCP 服务器冲突（忽略大小写、- 和 _）")
			}
		}
		previous = map[string]interface{}{}
		previousRefs = map[string]bool{}
	}
	secrets := map[string]string{}
	configNode, ownedRefs, _, err := mcpBuildConfigNode(name, in, previous, previousRefs, secrets)
	if err != nil {
		return nil, err
	}
	// 跨服务器凭据引用冲突检查。
	for _, v := range st.views {
		if v.ID == id {
			continue
		}
		foreign := mcpViewRefs(v)
		for _, ref := range ownedRefs {
			if foreign[ref] {
				return nil, uiErr("err_mcp_secret_ref_shared", "凭据引用「%s」已被其他服务器使用", "ref", ref)
			}
		}
	}
	if editing {
		if row.profileConfigOwner == nil {
			return nil, uiErr("err_mcp_readonly", "该 MCP 服务器不可编辑")
		}
		if row.profileConfigIsRow {
			yamlMapSet(row.profileConfigOwner, "config", configNode)
		} else {
			yamlMapSet(row.profileConfigOwner, "config", configNode)
		}
	} else {
		mcpAppendInsertRow(profile.seq, id, configNode)
	}
	// 清理旧条目独占、且已不被任何配置引用的凭据引用。
	allRefsAfter := mcpPatchRefs(profile, home)
	newEntryRefs := map[string]bool{}
	yamlCollectCredentialRefs(configNode, newEntryRefs)
	credRemoves := map[string]bool{}
	for _, r := range previousOwned {
		if !newEntryRefs[r] && !allRefsAfter[r] {
			credRemoves[r] = true
		}
	}
	if err := mcpWritePatchAndCredentials(profile, home, credPath, credText, secrets, credRemoves); err != nil {
		return nil, err
	}
	if editing {
		logInfo("mcp: updated server %s", name)
	} else {
		logInfo("mcp: added server %s", name)
	}
	payload, _, err := m.mcpSnapshot()
	return payload, err
}

func (m *AdminMux) mcpToggleServer(in mcpToggleInput) (*mcpListPayload, error) {
	_, profilePatch, homePatch, credPath, ok := mcpPathsFor(m.renv)
	if !ok {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", "dsh home is unknown")
	}
	if m.pluginProfileWriteBusy() {
		return nil, mcpBusyErr()
	}
	release, err := m.mcpLockPatches(profilePatch, homePatch)
	if err != nil {
		return nil, err
	}
	defer release()
	profile, err := mcpLoadPatchFile(profilePatch)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	home, err := mcpLoadPatchFile(homePatch)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	refs := mcpReadCredentialRefs(credPath)
	st, err := mcpBuildState(profile, home, refs)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	if in.Revision != mcpRevision(st.views) {
		return nil, busyf("err_mcp_conflict", "MCP 配置已被修改，请刷新后重试")
	}
	row := st.rows[in.ID]
	if row == nil {
		return nil, uiErr("err_mcp_not_found", "MCP 服务器不存在或已被删除")
	}
	if !row.view.Toggleable {
		if row.view.Unrecognized {
			return nil, uiErr("err_mcp_unrecognized", "该条目无法识别（含表达式或缺少必要字段），不支持编辑")
		}
		return nil, uiErr("err_mcp_readonly", "该 MCP 服务器不可编辑")
	}
	if row.view.Enabled == in.Enabled {
		return m.mcpCurrentPayload()
	}
	target := mcpFindOverrideItem(profile.seq, in.ID)
	if target != nil {
		if in.Enabled && mcpOverrideIsOnlySwitch(target) {
			mcpRemoveNode(profile.seq, target)
		} else {
			yamlMapSet(target, "disabled", yamlBoolNode(!in.Enabled))
		}
	} else {
		// 行自身 disabled 与目标一致时无需覆盖；否则追加一条开关覆盖项。
		rowDisabled := false
		if v, ok := mcpDisabledOf(row.profileInsert); ok {
			rowDisabled = v
		}
		if rowDisabled != !in.Enabled {
			mcpAppendOverride(profile.seq, in.ID, !in.Enabled)
		}
	}
	if err := mcpWritePatchAndCredentials(profile, home, credPath, "", nil, nil); err != nil {
		return nil, err
	}
	logInfo("mcp: server %s %s", row.view.Name, map[bool]string{true: "enabled", false: "disabled"}[in.Enabled])
	return m.mcpCurrentPayload()
}

func (m *AdminMux) mcpDeleteServer(in mcpDeleteInput) (*mcpListPayload, error) {
	_, profilePatch, homePatch, credPath, ok := mcpPathsFor(m.renv)
	if !ok {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", "dsh home is unknown")
	}
	if m.pluginProfileWriteBusy() {
		return nil, mcpBusyErr()
	}
	release, err := m.mcpLockAll(profilePatch, homePatch, credPath)
	if err != nil {
		return nil, err
	}
	defer release()
	profile, err := mcpLoadPatchFile(profilePatch)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	home, err := mcpLoadPatchFile(homePatch)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	credText := ""
	if raw, err := os.ReadFile(credPath); err == nil {
		credText = string(raw)
	} else if !os.IsNotExist(err) {
		return nil, uiErr("err_mcp_write_failed", "写入 MCP 配置失败：%s", "detail", err.Error())
	}
	refs := mcpReadCredentialRefs(credPath)
	st, err := mcpBuildState(profile, home, refs)
	if err != nil {
		return nil, uiErr("err_mcp_load_failed", "读取 MCP 配置失败：%s", "detail", err.Error())
	}
	if in.Revision != mcpRevision(st.views) {
		return nil, busyf("err_mcp_conflict", "MCP 配置已被修改，请刷新后重试")
	}
	row := st.rows[in.ID]
	if row == nil {
		return nil, uiErr("err_mcp_not_found", "MCP 服务器不存在或已被删除")
	}
	if !row.view.Removable {
		if row.view.Unrecognized {
			return nil, uiErr("err_mcp_unrecognized", "该条目无法识别（含表达式或缺少必要字段），不支持编辑")
		}
		return nil, uiErr("err_mcp_readonly", "该 MCP 服务器不可编辑")
	}
	prevOwned := map[string]bool{}
	yamlCollectCredentialRefs(row.configNode, prevOwned)
	if row.profileInsert != nil {
		yamlCollectCredentialRefs(yamlMapGet(row.profileInsert, "config"), prevOwned)
	}
	for _, ovr := range row.profileOverrides {
		yamlCollectCredentialRefs(yamlMapGet(ovr, "config"), prevOwned)
	}
	prefix := mcpCredentialRef(row.view.Name, "")
	mcpRemoveInsertRow(profile.seq, in.ID)
	mcpRemoveOverrideItems(profile.seq, in.ID)
	allRefsAfter := mcpPatchRefs(profile, home)
	credRemoves := map[string]bool{}
	for r := range prevOwned {
		if strings.HasPrefix(r, prefix) && !allRefsAfter[r] {
			credRemoves[r] = true
		}
	}
	if err := mcpWritePatchAndCredentials(profile, home, credPath, credText, nil, credRemoves); err != nil {
		return nil, err
	}
	logInfo("mcp: deleted server %s", row.view.Name)
	return m.mcpCurrentPayload()
}
