package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserMCPInitializeAndTools(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	resp, ok := handleBrowserRPC(&browserRunner{renv: renv}, mcpRPCRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize"})
	if !ok || resp.Error != nil {
		t.Fatalf("initialize 失败: %+v", resp)
	}
	result, _ := resp.Result.(map[string]any)
	info, _ := result["serverInfo"].(map[string]any)
	if info["name"] != "harness-browser" {
		t.Fatalf("serverInfo 不对: %v", info)
	}
	resp, ok = handleBrowserRPC(&browserRunner{renv: renv}, mcpRPCRequest{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "tools/list"})
	if !ok || resp.Error != nil {
		t.Fatalf("tools/list 失败: %+v", resp)
	}
	raw, _ := json.Marshal(resp.Result)
	for _, tool := range []string{"browser_open", "browser_snapshot", "browser_text", "browser_click", "browser_type", "browser_press", "browser_screenshot", "browser_eval", "browser_status", "browser_close"} {
		if !strings.Contains(string(raw), `"`+tool+`"`) {
			t.Fatalf("tools/list 缺少 %s", tool)
		}
	}
}

func TestBrowserMCPStatusWithoutRuntime(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	r := &browserRunner{renv: renv}
	res := callBrowserTool(r, toolBrowserStatus, json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("status 不应报错: %+v", res)
	}
	text := res.Content[0]["text"].(string)
	if !strings.Contains(text, "浏览器运行时未安装") {
		t.Fatalf("status 文案不对: %s", text)
	}
	res = callBrowserTool(r, toolBrowserOpen, json.RawMessage(`{"url":"https://example.com"}`))
	if !res.IsError || !strings.Contains(res.Content[0]["text"].(string), "内置浏览器运行时未安装") {
		t.Fatalf("open 未安装时应返回安装提示: %+v", res)
	}
	res = callBrowserTool(r, toolBrowserClose, json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("close 应幂等成功: %+v", res)
	}
}

func TestBrowserArgsMapping(t *testing.T) {
	args, err := browserArgs(toolBrowserOpen, json.RawMessage(`{"url":"https://example.com","wait_until":"domcontentloaded","timeout_ms":5000}`))
	if err != nil {
		t.Fatal(err)
	}
	if args["url"] != "https://example.com" || args["waitUntil"] != "domcontentloaded" || args["timeoutMs"] != 5000 {
		t.Fatalf("open args 不对: %v", args)
	}
	if _, err := browserArgs(toolBrowserClick, json.RawMessage(`{}`)); err == nil {
		t.Fatal("click 缺少定位参数应报错")
	}
	args, err = browserArgs(toolBrowserScreenshot, json.RawMessage(`{"path":"shot.png","full_page":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if args["path"] != "shot.png" || args["fullPage"] != true {
		t.Fatalf("screenshot args 不对: %v", args)
	}
}

func TestBrowserScreenshotPathFence(t *testing.T) {
	root := t.TempDir()
	out, err := screenshotPath(root, "shots/a.png")
	if err != nil || out != filepath.Join(root, "shots", "a.png") {
		t.Fatalf("工作区内相对路径应允许: %q %v", out, err)
	}
	out, err = screenshotPath(root, filepath.Join(root, "abs.png"))
	if err != nil || out != filepath.Join(root, "abs.png") {
		t.Fatalf("工作区内绝对路径应允许: %q %v", out, err)
	}
	if _, err := screenshotPath(root, "/etc/passwd"); err == nil {
		t.Fatal("工作区外路径应拒绝")
	}
	// 符号链接逃逸也要拒绝。
	if err := os.Symlink("/etc", filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := screenshotPath(root, "escape/passwd"); err == nil {
		t.Fatal("经符号链接逃逸应拒绝")
	}
}
