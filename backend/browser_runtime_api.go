package main

// browser_runtime_api.go —— 运行时页「内置浏览器」卡片接口。
//
//	GET  /api/runtime/browser         状态快照（已装版本 / 自检结果 / 最近任务）
//	POST /api/runtime/browser/check   在线检查 playwright 最新版本
//	POST /api/runtime/browser/install 安装默认 playwright + Chromium headless shell
//	POST /api/runtime/browser/update  更新到最新版本
//	POST /api/runtime/browser/cancel  取消正在进行的安装/更新
//	POST /api/runtime/browser/delete  删除已安装的浏览器运行时

import (
	"context"
	"net/http"
	"time"
)

func (m *AdminMux) browserStatusPayload() map[string]interface{} {
	return map[string]interface{}{"ok": true, "browser": m.browserRuntime().Status()}
}

func (m *AdminMux) handleBrowserRuntimeStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, m.browserStatusPayload())
}

func (m *AdminMux) handleBrowserRuntimeCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := m.browserRuntime().CheckLatest(ctx); err != nil {
		writeErrFrom(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, m.browserStatusPayload())
}

func (m *AdminMux) handleBrowserRuntimeInstall(w http.ResponseWriter, r *http.Request) {
	if err := m.browserRuntime().Install(); err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, map[string]interface{}{"ok": true, "started": true, "browser": m.browserRuntime().Status()})
}

func (m *AdminMux) handleBrowserRuntimeUpdate(w http.ResponseWriter, r *http.Request) {
	if err := m.browserRuntime().Update(); err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, map[string]interface{}{"ok": true, "started": true, "browser": m.browserRuntime().Status()})
}

func (m *AdminMux) handleBrowserRuntimeCancel(w http.ResponseWriter, r *http.Request) {
	cancelled := m.browserRuntime().Cancel()
	writeJSON(w, map[string]interface{}{"ok": true, "cancelled": cancelled, "browser": m.browserRuntime().Status()})
}

func (m *AdminMux) handleBrowserRuntimeDelete(w http.ResponseWriter, r *http.Request) {
	if err := m.browserRuntime().Delete(); err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, map[string]interface{}{"ok": true, "deleted": true, "browser": m.browserRuntime().Status()})
}
