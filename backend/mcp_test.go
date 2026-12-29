package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mcpTestProfilePatch = `# profile patch header
- id: llm-pi-ai
  name: "@deepseek-ai/dsh-llm-pi-ai"
  config:
    providers:
      demo:
        apiKeyEnv: DEMO_KEY
- insert:
    - id: mcp-server-github
      name: '@deepseek-ai/dsh-mcp-manager/server'
      config:
        serverName: github
        transport: stdio
        command: npx
        args: ['-y', '@modelcontextprotocol/server-github']
        env:
          GITHUB_TOKEN: '${credential:MCP_GITHUB_ENV_GITHUB_TOKEN}'
          PLAIN: value
- id: mcp-server-github
  disabled: false
`

const mcpTestHomePatch = `# home patch
- insert:
    - id: mcp-server-global
      name: '@deepseek-ai/dsh-mcp-manager/server'
      config:
        serverName: global
        transport: streamable-http
        url: https://mcp.example.com/mcp
- id: mcp-manager
  config:
    servers:
      inherited:
        transport: streamable-http
        url: https://inherited.example.com/mcp
        enabled: false
`

const mcpTestCredentials = `version: 1
refs:
  DEMO_KEY: demo-secret
  MCP_GITHUB_ENV_GITHUB_TOKEN: ghp_existing
records:
  client-connection/browser-session:
    kind: grant
    payload:
      secret: keepme
`

func setupMcpTest(t *testing.T, profile, home, creds string) (*AdminMux, string, string, string) {
	t.Helper()
	root := t.TempDir()
	dshHome := filepath.Join(root, ".dsh")
	profileDir := filepath.Join(dshHome, "profiles", "web")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(profileDir, "cordis.patch.yml")
	homePath := filepath.Join(dshHome, "cordis.patch.yml")
	credPath := filepath.Join(dshHome, ".credentials.yaml")
	if profile != "" {
		if err := os.WriteFile(profilePath, []byte(profile), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if home != "" {
		if err := os.WriteFile(homePath, []byte(home), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if creds != "" {
		if err := os.WriteFile(credPath, []byte(creds), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	renv := &RuntimeEnv{Home: root, DshHome: dshHome}
	dsh := &DshManager{renv: renv, logf: func(logLevel, string, ...interface{}) {}}
	m := newAdminMux(renv, dsh, nil, nil, nil, nil)
	return m, profilePath, homePath, credPath
}

func mcpTestFind(t *testing.T, payload *mcpListPayload, id string) mcpServerView {
	t.Helper()
	for _, v := range payload.Servers {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("列表里找不到 %s: %+v", id, payload.Servers)
	return mcpServerView{}
}

func TestMcpListReadsProfileHomeAndServers(t *testing.T) {
	m, _, _, _ := setupMcpTest(t, mcpTestProfilePatch, mcpTestHomePatch, mcpTestCredentials)
	payload, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !payload.Available || payload.Revision == "" {
		t.Fatalf("列表不可用或缺少 revision: %+v", payload)
	}
	gh := mcpTestFind(t, payload, "mcp-server-github")
	if gh.Origin != "profile" || !gh.Editable || !gh.Removable || !gh.Toggleable || !gh.Enabled {
		t.Fatalf("github 行状态不对: %+v", gh)
	}
	if gh.Name != "github" || gh.Transport != "stdio" || gh.Command != "npx" || len(gh.Args) != 2 {
		t.Fatalf("github 配置解析不对: %+v", gh)
	}
	if len(gh.Env) != 2 {
		t.Fatalf("env 行数不对: %+v", gh.Env)
	}
	var token, plain *mcpKV
	for i := range gh.Env {
		switch gh.Env[i].Key {
		case "GITHUB_TOKEN":
			token = &gh.Env[i]
		case "PLAIN":
			plain = &gh.Env[i]
		}
	}
	if token == nil || !token.Secret || token.Ref != "MCP_GITHUB_ENV_GITHUB_TOKEN" || !token.Configured || token.Value != "" {
		t.Fatalf("secret env 行不对: %+v", token)
	}
	if plain == nil || plain.Secret || plain.Value != "value" {
		t.Fatalf("普通 env 行不对: %+v", plain)
	}

	global := mcpTestFind(t, payload, "mcp-server-global")
	if global.Origin != "home" || global.Editable || global.Removable || global.Toggleable || global.ReadonlyReason != "home" {
		t.Fatalf("home 行应为只读: %+v", global)
	}
	inherited := mcpTestFind(t, payload, "servers:inherited")
	if inherited.Origin != "servers" || inherited.Enabled || inherited.Editable || inherited.Toggleable || inherited.ReadonlyReason != "servers" {
		t.Fatalf("servers 条目应只读且 disabled: %+v", inherited)
	}
}

func TestMcpCreateServerWritesPatchAndCredentials(t *testing.T) {
	m, profilePath, _, credPath := setupMcpTest(t, mcpTestProfilePatch, mcpTestHomePatch, mcpTestCredentials)
	before, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := m.mcpSaveServer(mcpSaveInput{
		Revision:  before.Revision,
		Name:      "demo",
		Transport: "streamable-http",
		URL:       "https://demo.example.com/mcp",
		Headers: []mcpKVInput{
			{Key: "Authorization", Value: "Bearer abc", Secret: true},
			{Key: "X-Trace", Value: "1"},
		},
	})
	if err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	demo := mcpTestFind(t, payload, "mcp-server-demo")
	if demo.Origin != "profile" || !demo.Editable || !demo.Enabled || demo.URL != "https://demo.example.com/mcp" {
		t.Fatalf("新行不对: %+v", demo)
	}
	if len(demo.Headers) != 2 {
		t.Fatalf("headers 不对: %+v", demo.Headers)
	}
	var auth *mcpKV
	for i := range demo.Headers {
		if demo.Headers[i].Key == "Authorization" {
			auth = &demo.Headers[i]
		}
	}
	if auth == nil || !auth.Secret || auth.Ref != "MCP_DEMO_HEADER_AUTHORIZATION" || !auth.Configured {
		t.Fatalf("secret header 不对: %+v", auth)
	}
	raw, _ := os.ReadFile(profilePath)
	text := string(raw)
	if !strings.Contains(text, "# profile patch header") || !strings.Contains(text, "apiKeyEnv: DEMO_KEY") {
		t.Fatalf("写 patch 破坏了其它内容:\n%s", text)
	}
	if !strings.Contains(text, "id: mcp-server-demo") || !strings.Contains(text, "${credential:MCP_DEMO_HEADER_AUTHORIZATION}") {
		t.Fatalf("新行未写入 patch:\n%s", text)
	}
	if strings.Contains(text, "Bearer abc") {
		t.Fatalf("秘密值不应明文进 patch:\n%s", text)
	}
	creds, _ := os.ReadFile(credPath)
	credText := string(creds)
	if !strings.Contains(credText, `MCP_DEMO_HEADER_AUTHORIZATION: "Bearer abc"`) {
		t.Fatalf("秘密值未写入 credentials:\n%s", credText)
	}
	if !strings.Contains(credText, "DEMO_KEY: demo-secret") || !strings.Contains(credText, "secret: keepme") {
		t.Fatalf("credentials 其它内容被破坏:\n%s", credText)
	}
	if fi, err := os.Stat(credPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials 权限应为 0600: %v %v", fi, err)
	}
}

func TestMcpEditPreservesOauthAndCleansOldSecret(t *testing.T) {
	profile := `- insert:
    - id: mcp-server-demo
      name: '@deepseek-ai/dsh-mcp-manager/server'
      config:
        serverName: demo
        transport: stdio
        command: node
        args: ['server.js']
        env:
          TOKEN: '${credential:MCP_DEMO_ENV_TOKEN}'
          OTHER: keep
        oauth:
          clientId: cid
          credentialKey: mcp-client/demo
`
	creds := `version: 1
refs:
  MCP_DEMO_ENV_TOKEN: old-token
  OTHER_KEY: other
`
	m, profilePath, _, credPath := setupMcpTest(t, profile, "", creds)
	before, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := m.mcpSaveServer(mcpSaveInput{
		Revision:  before.Revision,
		ID:        "mcp-server-demo",
		Name:      "demo",
		Transport: "stdio",
		Command:   "node",
		Args:      []string{"server.js"},
		Env: []mcpKVInput{
			{Key: "NEW_TOKEN", Value: "new-token", Secret: true},
			{Key: "OTHER", Value: "keep"},
		},
	})
	if err != nil {
		t.Fatalf("编辑失败: %v", err)
	}
	demo := mcpTestFind(t, payload, "mcp-server-demo")
	if demo.Name != "demo" || len(demo.Env) != 2 {
		t.Fatalf("编辑结果不对: %+v", demo)
	}
	raw, _ := os.ReadFile(profilePath)
	text := string(raw)
	if !strings.Contains(text, "credentialKey: mcp-client/demo") || !strings.Contains(text, "clientId: cid") {
		t.Fatalf("oauth 字段应保留:\n%s", text)
	}
	if !strings.Contains(text, "${credential:MCP_DEMO_ENV_NEW_TOKEN}") || strings.Contains(text, "MCP_DEMO_ENV_TOKEN") {
		t.Fatalf("env 凭据引用未更新:\n%s", text)
	}
	credsRaw, _ := os.ReadFile(credPath)
	credText := string(credsRaw)
	if strings.Contains(credText, "MCP_DEMO_ENV_TOKEN") {
		t.Fatalf("旧凭据应被清理:\n%s", credText)
	}
	if !strings.Contains(credText, `MCP_DEMO_ENV_NEW_TOKEN: "new-token"`) || !strings.Contains(credText, "OTHER_KEY: other") {
		t.Fatalf("新凭据或其它凭据不对:\n%s", credText)
	}
}

func TestMcpToggleWritesAndRemovesOverride(t *testing.T) {
	m, profilePath, _, _ := setupMcpTest(t, mcpTestProfilePatch, "", mcpTestCredentials)
	before, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := m.mcpToggleServer(mcpToggleInput{Revision: before.Revision, ID: "mcp-server-github", Enabled: false})
	if err != nil {
		t.Fatalf("停用失败: %v", err)
	}
	if mcpTestFind(t, payload, "mcp-server-github").Enabled {
		t.Fatal("停用后仍显示启用")
	}
	raw, _ := os.ReadFile(profilePath)
	if !strings.Contains(string(raw), "id: mcp-server-github\n  disabled: true") {
		t.Fatalf("未写入 disabled 覆盖项:\n%s", raw)
	}
	// 再启用：只含 id/disabled 的覆盖项应被删掉，且不破坏其它覆盖项。
	payload, err = m.mcpToggleServer(mcpToggleInput{Revision: payload.Revision, ID: "mcp-server-github", Enabled: true})
	if err != nil {
		t.Fatalf("启用失败: %v", err)
	}
	if !mcpTestFind(t, payload, "mcp-server-github").Enabled {
		t.Fatal("启用后仍显示停用")
	}
	raw, _ = os.ReadFile(profilePath)
	if strings.Contains(string(raw), "disabled: true") {
		t.Fatalf("启用后应删除只含开关的覆盖项:\n%s", raw)
	}
}

func TestMcpDeleteRemovesRowOverridesAndOwnedSecrets(t *testing.T) {
	profile := `# keep this comment
- id: other
  config:
    x: 1
- insert:
    - id: mcp-server-demo
      name: '@deepseek-ai/dsh-mcp-manager/server'
      config:
        serverName: demo
        transport: stdio
        command: node
        env:
          A: '${credential:MCP_DEMO_ENV_A}'
          B: '${credential:SHARED_KEY}'
- id: mcp-server-demo
  disabled: true
`
	creds := `version: 1
refs:
  MCP_DEMO_ENV_A: a
  SHARED_KEY: shared
`
	m, profilePath, _, credPath := setupMcpTest(t, profile, "", creds)
	before, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := m.mcpDeleteServer(mcpDeleteInput{Revision: before.Revision, ID: "mcp-server-demo"})
	if err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	for _, v := range payload.Servers {
		if v.ID == "mcp-server-demo" {
			t.Fatalf("删除后仍列出: %+v", v)
		}
	}
	raw, _ := os.ReadFile(profilePath)
	text := string(raw)
	if strings.Contains(text, "mcp-server-demo") {
		t.Fatalf("删除后 patch 仍残留行或覆盖项:\n%s", text)
	}
	if !strings.Contains(text, "# keep this comment") || !strings.Contains(text, "id: other") {
		t.Fatalf("删除破坏了其它配置:\n%s", text)
	}
	credsRaw, _ := os.ReadFile(credPath)
	credText := string(credsRaw)
	if strings.Contains(credText, "MCP_DEMO_ENV_A") {
		t.Fatalf("独占凭据应清理:\n%s", credText)
	}
	if !strings.Contains(credText, "SHARED_KEY: shared") {
		t.Fatalf("非本服务器前缀的引用不应清理:\n%s", credText)
	}
}

func TestMcpValidationAndConflict(t *testing.T) {
	m, _, _, _ := setupMcpTest(t, mcpTestProfilePatch, "", mcpTestCredentials)
	before, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.mcpSaveServer(mcpSaveInput{Revision: before.Revision, Name: "bad name!", Transport: "stdio", Command: "x"}); err == nil {
		t.Fatal("非法名称应被拒绝")
	}
	if _, err := m.mcpSaveServer(mcpSaveInput{Revision: before.Revision, Name: "github", Transport: "stdio", Command: "x"}); err == nil {
		t.Fatal("重名应被拒绝")
	}
	if _, err := m.mcpSaveServer(mcpSaveInput{Revision: before.Revision, Name: "demo", Transport: "stdio"}); err == nil {
		t.Fatal("stdio 缺少 command 应被拒绝")
	}
	if _, err := m.mcpSaveServer(mcpSaveInput{Revision: before.Revision, Name: "demo", Transport: "streamable-http", URL: "ftp://x"}); err == nil {
		t.Fatal("非法 URL 应被拒绝")
	}
	if _, err := m.mcpSaveServer(mcpSaveInput{Revision: "stale", Name: "demo", Transport: "stdio", Command: "x"}); err == nil || !isBusyErr(err) {
		t.Fatalf("过期 revision 应回冲突(409): %v", err)
	}
}

func TestMcpExpressionRowIsReadonly(t *testing.T) {
	profile := `- insert:
    - id: mcp-server-js
      name: '@deepseek-ai/dsh-mcp-manager/server'
      config:
        serverName: js
        transport: stdio
        command: !!js "process.env.CMD"
        args: []
`
	m, _, _, _ := setupMcpTest(t, profile, "", "")
	payload, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	v := mcpTestFind(t, payload, "mcp-server-js")
	if !v.Unrecognized || v.Editable || v.Removable || v.Toggleable || v.ReadonlyReason != "unrecognized" {
		t.Fatalf("含 !!js 的行应只读: %+v", v)
	}
}

func TestMcpConnectorsUIEnabledFlag(t *testing.T) {
	m, profilePath, _, _ := setupMcpTest(t, mcpTestProfilePatch, "", mcpTestCredentials)
	profileDir := filepath.Dir(profilePath)
	writeManifest := func(bundles string) {
		t.Helper()
		body := `{"name":"dsh-profile-web","dsh":{"profile":{"bundles":` + bundles + `}}}`
		if err := os.WriteFile(filepath.Join(profileDir, "package.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(`["@deepseek-ai/dsh-base","@deepseek-ai/dsh-web-app"]`)
	payload, _, err := m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if payload.ConnectorsEnabled {
		t.Fatal("未启用连接器插件时 connectorsEnabled 应为 false")
	}
	writeManifest(`["@deepseek-ai/dsh-base","@deepseek-ai/dsh-client-ui-connectors"]`)
	payload, _, err = m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !payload.ConnectorsEnabled {
		t.Fatal("启用连接器插件后 connectorsEnabled 应为 true")
	}
	// 行级 disabled 覆盖也应被识别。
	if err := os.WriteFile(profilePath, []byte(mcpTestProfilePatch+"- id: client-ui-connectors\n  disabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, _, err = m.mcpSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if payload.ConnectorsEnabled {
		t.Fatal("client-ui-connectors 行被 disabled 覆盖时 connectorsEnabled 应为 false")
	}
}
