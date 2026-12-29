package main

// mcp_runtime.go —— 内置运行时 MCP 子命令：`harness mcp-runtime`。
//
// 以 stdio（换行分隔的 JSON-RPC 2.0）跑在 dsh 的 mcp-manager 下，提供两个工具：
//   - runtime_list：只读，列出托管运行时（Node / Python / gh / glab）的路径与版本、
//     已注册的自定义运行时与 custom/bin 目录；
//   - runtime_register：把模型用 Bash 下载并验证好的暂存目录落位成自定义运行时，
//     只把声明过的 bins 软链进 <数据目录>/runtime/custom/bin。
//
// 子进程不直接碰运行时目录：所有操作经本机 admin unix socket 调主进程内部接口
// （Bearer token 来自数据目录下 0600 的 mcp-runtime.token）。stdout 只放协议帧，
// 日志一律走 stderr。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const mcpRuntimeInstructions = "内置运行时管理（runtime_list / runtime_register）。\n\n" +
	"**什么时候用**：用户需要某个命令行工具（如 ffmpeg、ruff、prettier、jq 等），" +
	"且工作区内局部安装不够用、运行时页的内置托管项（Node.js / Python / gh / glab）里没有时：\n" +
	"1. 先调 `runtime_list` 查内置托管运行时的版本与绝对路径、已注册的自定义运行时，别重复装。" +
	"Node.js 是控制台必选底座；Python / gh / glab 未安装时先告诉用户去控制台「运行时」页面安装，或用静态二进制替代。\n" +
	"2. 用 Bash 把工具备好到一个全新的暂存目录（如 `/tmp/harness-rt-<name>/payload`），" +
	"**不要直接写控制台的数据目录**（`custom` 目录只由 runtime_register 落位）：\n" +
	"   - url 来源：下载到暂存目录外层后用 `sha256sum` 核对摘要再解压进 `payload`（裸二进制放进 `payload/bin/` 并 `chmod +x`）；\n" +
	"   - npm 包：用 runtime_list 返回的托管 npm 执行 `npm install --prefix <payload> --cache /tmp/harness-rt-npm-cache --registry <npm_registry> <pkg>@<精确版本>`" +
	"（严禁 latest 或 ^/~ 范围），入口是 `<payload>/node_modules/.bin/<cmd>`；\n" +
	"   - pypi 包：用托管 Python 在 `payload` 里建 venv 并安装固定版本（如 `<python> -m venv <payload> && <payload>/bin/python3 -m pip install <pkg>==<精确版本>`），入口是 `<payload>/bin/<cmd>`。\n" +
	"3. 备好并亲自用 `--version` 或 `-V` 在暂存目录里验证能跑后，调 `runtime_register`：" +
	"传 `name`（小写字母/数字/连字符）、精确 `version`、`description`（必填，一句话写清它是什么）、" +
	"`source_type`（url/npm/pypi/other）、`source_ref`（原始 URL 或 pkg@版本）、" +
	"`staging_dir`（payload 绝对路径）与 `bins`（[{name, path}]，path 相对 staging_dir）。\n" +
	"4. 升级/重装同一个工具直接再次调 `runtime_register`（新版本号自动替换并清理旧目录；同版本覆盖需 `force=true`）。" +
	"注册成功后**本轮直接用返回的绝对路径执行命令**；命令软链已放进 custom/bin（已加入 dsh 与终端 PATH，新进程直接可用；若当前 dsh 进程是在该目录加入 PATH 之前启动的，重启 dsh 后生效）。"

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpToolContent struct {
	Content []map[string]any `json:"content"`
	IsError bool             `json:"isError,omitempty"`
}

func mcpRuntimeOK(text string) mcpToolContent {
	return mcpToolContent{Content: []map[string]any{{"type": "text", "text": text}}}
}

func mcpRuntimeErr(msg string) mcpToolContent {
	return mcpToolContent{Content: []map[string]any{{"type": "text", "text": msg}}, IsError: true}
}

func runMcpRuntime() int {
	renv := loadRuntimeEnv()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64<<10), 4<<20)
	out := bufio.NewWriter(os.Stdout)
	defer func() { _ = out.Flush() }()
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		var req mcpRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			writeMcpRPC(out, mcpRPCResponse{JSONRPC: "2.0", Error: &mcpRPCError{Code: -32700, Message: "parse error: " + err.Error()}})
			continue
		}
		if resp, ok := handleMcpRuntimeRPC(&renv, req); ok {
			writeMcpRPC(out, resp)
		}
	}
	if err := in.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "harness mcp-runtime: read stdin: %v\n", err)
		return 1
	}
	return 0
}

func writeMcpRPC(w io.Writer, resp mcpRPCResponse) {
	if resp.JSONRPC == "" {
		resp.JSONRPC = "2.0"
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = w.Write(append(b, '\n'))
	if bw, ok := w.(*bufio.Writer); ok {
		_ = bw.Flush()
	}
}

func handleMcpRuntimeRPC(renv *RuntimeEnv, req mcpRPCRequest) (mcpRPCResponse, bool) {
	id := req.ID
	isNotification := len(req.ID) == 0
	switch req.Method {
	case "initialize":
		version := harnessVersion
		if version == "" {
			version = "dev"
		}
		return mcpRPCResponse{ID: id, Result: map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": builtinRuntimeMcpServerName, "version": version},
			"instructions":    mcpRuntimeInstructions,
		}}, true
	case "notifications/initialized", "initialized", "notifications/cancelled":
		return mcpRPCResponse{}, false
	case "ping":
		if isNotification {
			return mcpRPCResponse{}, false
		}
		return mcpRPCResponse{ID: id, Result: map[string]any{}}, true
	case "tools/list":
		return mcpRPCResponse{ID: id, Result: map[string]any{"tools": mcpRuntimeToolDefs()}}, true
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &params)
		return mcpRPCResponse{ID: id, Result: callMcpRuntimeTool(renv, params.Name, params.Arguments)}, true
	default:
		if isNotification {
			return mcpRPCResponse{}, false
		}
		return mcpRPCResponse{ID: id, Error: &mcpRPCError{Code: -32601, Message: "unknown method: " + req.Method}}, true
	}
}

func mcpRuntimeToolDefs() []map[string]any {
	return []map[string]any{
		{
			"name": "runtime_list",
			"description": "列出运行时状态（只读）：内置托管运行时（Node.js / Python / gh / glab / 内置浏览器）的安装状态、版本与绝对路径，" +
				"npm 镜像地址，以及已注册的自定义命令行运行时（版本、说明、来源、命令绝对路径）。装第三方命令行工具前先调它查重并确认底座可用。",
			"inputSchema": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			"name": "runtime_register",
			"description": "把已经用 Bash 下载并验证好的命令行工具目录落位注册为自定义运行时（本工具只搬运与登记，不负责下载）。" +
				"调用前必须先用 Bash 把文件备进暂存目录（如 /tmp/harness-rt-<name>/payload，不要直接写控制台数据目录）并在暂存目录里跑通验证。" +
				"同名新版本会自动替换并清理旧版本；同名同版本默认报错，确需重装传 force=true。" +
				"注册后会写入可执行文件，请确认来源与版本；返回每个命令的绝对路径，本轮请用绝对路径执行。" +
				"完整下载备货规范见本服务 instructions。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string", "description": "工具名（小写字母或数字开头，仅 [a-z0-9-]，最长 64），如 ffmpeg、ruff"},
					"version":     map[string]any{"type": "string", "description": "精确版本号（如 7.1.1、0.14.0），禁止 latest 或范围写法"},
					"description": map[string]any{"type": "string", "description": "必填：一句话说明这个运行时是什么/给谁用（≤200 字），显示在运行时页"},
					"source_type": map[string]any{"type": "string", "enum": []string{"url", "npm", "pypi", "other"}, "description": "来源类型：url 直链 / npm 包 / pypi 包 / other 其它"},
					"source_ref":  map[string]any{"type": "string", "description": "来源引用：下载 URL、npm 的 pkg@version 或 pypi 的 pkg==version，便于界面展示与追溯"},
					"staging_dir": map[string]any{"type": "string", "description": "Bash 备好的暂存目录绝对路径（如 /tmp/harness-rt-<name>/payload），会复制进托管目录，原目录不会被删除"},
					"force":       map[string]any{"type": "boolean", "description": "同名同版本已存在时是否强制覆盖重装，默认 false"},
					"bins": map[string]any{
						"type":     "array",
						"minItems": 1,
						"maxItems": customRuntimeMaxBins,
						"items": map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"required":             []string{"name", "path"},
							"properties": map[string]any{
								"name": map[string]any{"type": "string", "description": "对外暴露的命令名（如 ffmpeg、ruff）；不得抢占 node/npm/python3/pip/dsh/harness 等保留命令名"},
								"path": map[string]any{"type": "string", "description": "相对 staging_dir 的可执行文件路径（如 bin/ruff、node_modules/.bin/prettier）"},
							},
						},
						"description": "要注册成命令的文件清单（只把这些软链到 custom/bin，绝不整目录加进 PATH）",
					},
				},
				"required":             []string{"name", "version", "description", "source_type", "staging_dir", "bins"},
				"additionalProperties": false,
			},
		},
	}
}

func callMcpRuntimeTool(renv *RuntimeEnv, name string, rawArgs json.RawMessage) mcpToolContent {
	switch name {
	case "runtime_list":
		return mcpRuntimeListTool(renv)
	case "runtime_register":
		return mcpRuntimeRegisterTool(renv, rawArgs)
	default:
		return mcpRuntimeErr("unknown tool: " + name)
	}
}

func postInternalRuntime(renv *RuntimeEnv, path string, body any, out any, timeout time.Duration) error {
	if renv == nil || strings.TrimSpace(renv.AdminSock) == "" {
		return errors.New("admin socket is unknown (HARNESS_ADMIN_SOCK is empty)")
	}
	token, err := readMcpRuntimeToken(renv)
	if err != nil || token == "" {
		return fmt.Errorf("internal token is unavailable: %v", err)
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := &net.Dialer{Timeout: 5 * time.Second}
			return d.DialContext(ctx, "unix", renv.AdminSock)
		},
		Proxy: nil,
	}
	defer transport.CloseIdleConnections()
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, "http://unix"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Transport: transport, Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to console failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var payload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
			return errors.New(payload.Error)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

func mcpRuntimeListTool(renv *RuntimeEnv) mcpToolContent {
	var payload map[string]any
	if err := postInternalRuntime(renv, "/api/internal/runtimes/list", map[string]any{}, &payload, 15*time.Second); err != nil {
		return mcpRuntimeErr("query runtime status failed: " + err.Error())
	}
	pretty, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return mcpRuntimeErr("encode runtime status failed: " + err.Error())
	}
	return mcpRuntimeOK(string(pretty))
}

func mcpRuntimeRegisterTool(renv *RuntimeEnv, raw json.RawMessage) mcpToolContent {
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return mcpRuntimeErr("parse arguments failed: " + err.Error())
	}
	var view struct {
		Name        string   `json:"name"`
		Version     string   `json:"version"`
		Description string   `json:"description"`
		Commands    []string `json:"commands"`
	}
	if err := postInternalRuntime(renv, "/api/internal/runtimes/register", args, &view, 180*time.Second); err != nil {
		return mcpRuntimeErr("register runtime failed: " + err.Error())
	}
	cmdLines := make([]string, 0, len(view.Commands))
	for _, p := range view.Commands {
		cmdLines = append(cmdLines, "  - "+p)
	}
	binDir := customRuntimeBinDirFor(renv)
	return mcpRuntimeOK(fmt.Sprintf(
		"已注册自定义运行时 %s@%s（%s）。\n可直接执行的命令绝对路径（本轮请用这些路径调用）：\n%s\n"+
			"说明：命令软链已放进 %s（custom/bin 已加入 dsh 与终端 PATH；若当前 dsh 进程是在该目录加入 PATH 之前启动的，重启 dsh 后生效）；旧版本已清理。",
		view.Name, view.Version, view.Description, strings.Join(cmdLines, "\n"), binDir))
}
