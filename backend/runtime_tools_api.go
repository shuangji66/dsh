package main

// runtime_tools_api.go —— 可选托管运行时（gh / glab / python）的 HTTP 接口。
//
//	GET  /api/runtime/tools                       状态快照（三个工具）
//	POST /api/runtime/tools/check                 并发检查三个工具的最新版本
//	POST /api/runtime/tools/{tool}/install        安装最新版本（未安装时）
//	POST /api/runtime/tools/{tool}/update         更新到最新版本
//	POST /api/runtime/tools/{tool}/cancel         取消正在进行的安装/更新
//	POST /api/runtime/tools/{tool}/delete         卸载（保留 gh/glab 登录配置）
//	POST /api/runtime/tools/{gh|glab}/login       Token 登录（令牌只经 stdin 传给 gh/glab）
//	POST /api/runtime/tools/{gh|glab}/logout      退出登录（只清本地凭据）

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (m *AdminMux) toolsStatusPayload() map[string]interface{} {
	return map[string]interface{}{"ok": true, "tools": m.optionalRuntime().Statuses()}
}

func (m *AdminMux) handleRuntimeToolsStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, m.toolsStatusPayload())
}

func (m *AdminMux) handleRuntimeToolsAuth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{"ok": true, "auth": m.optionalRuntime().AuthStatuses()})
}

func (m *AdminMux) handleRuntimeToolsCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{"ok": true, "tools": m.optionalRuntime().CheckAll()})
}

func (m *AdminMux) handleRuntimeToolAction(w http.ResponseWriter, r *http.Request, p string) {
	rest := strings.TrimPrefix(p, "/api/runtime/tools/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		http.NotFound(w, r)
		return
	}
	tool, action := parts[0], parts[1]
	if !validOptionalTool(tool) {
		writeErrU(w, http.StatusBadRequest, "err_tool_invalid", "Unknown runtime tool: %s", "tool", tool)
		return
	}
	rt := m.optionalRuntime()
	if (action == "login" || action == "logout") && tool != toolGH && tool != toolGlab {
		writeErrU(w, http.StatusBadRequest, "err_tool_auth_unsupported", "%s does not support sign-in", "tool", toolDisplayName(tool))
		return
	}
	switch action {
	case "login":
		var body struct {
			Token    string `json:"token"`
			Hostname string `json:"hostname"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil && err != io.EOF {
			writeErrU(w, http.StatusBadRequest, "err_bad_request", "Malformed request: %s", "detail", err.Error())
			return
		}
		st, err := rt.LoginWithToken(tool, body.Token, body.Hostname)
		if err != nil {
			writeErrOperation(w, err)
			return
		}
		writeJSON(w, map[string]interface{}{"ok": true, "auth": st})
	case "logout":
		var body struct {
			Hostname string `json:"hostname"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil && err != io.EOF {
				writeErrU(w, http.StatusBadRequest, "err_bad_request", "Malformed request: %s", "detail", err.Error())
				return
			}
		}
		st, err := rt.Logout(tool, body.Hostname)
		if err != nil {
			writeErrOperation(w, err)
			return
		}
		writeJSON(w, map[string]interface{}{"ok": true, "auth": st})
	case "install":
		if err := rt.Install(tool); err != nil {
			writeErrOperation(w, err)
			return
		}
		writeJSON(w, map[string]interface{}{"ok": true, "started": true, "tool": rt.Status(tool)})
	case "update":
		if err := rt.Update(tool); err != nil {
			writeErrOperation(w, err)
			return
		}
		writeJSON(w, map[string]interface{}{"ok": true, "started": true, "tool": rt.Status(tool)})
	case "cancel":
		cancelled := rt.Cancel(tool)
		writeJSON(w, map[string]interface{}{"ok": true, "cancelled": cancelled, "tool": rt.Status(tool)})
	case "delete":
		if err := rt.Delete(tool); err != nil {
			writeErrOperation(w, err)
			return
		}
		writeJSON(w, map[string]interface{}{"ok": true, "deleted": tool, "tool": rt.Status(tool)})
	default:
		http.NotFound(w, r)
	}
}
