package main

// runtime_node_api.go —— 运行时页的托管 Node.js 接口。
//
//	GET  /api/runtime/node          状态快照（已装版本 / 生效版本 / 最近任务）
//	POST /api/runtime/node/check    在线查询 26.x 最新版本
//	POST /api/runtime/node/install  安装最新 26.x（仅在尚未安装时）
//	POST /api/runtime/node/update   更新到最新 26.x 并切换生效
//	POST /api/runtime/node/cancel   取消正在进行的安装/更新
//	POST /api/runtime/node/delete   删除非生效版本的已安装目录

import (
	"context"
	"encoding/json"
	"net/http"
)

func (m *AdminMux) nodeStatusPayload() map[string]interface{} {
	return map[string]interface{}{"ok": true, "node": m.nodeRuntime().Status()}
}

func (m *AdminMux) handleNodeRuntimeStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, m.nodeStatusPayload())
}

func (m *AdminMux) handleNodeRuntimeCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), nodeCheckTimeout)
	defer cancel()
	if err := m.nodeRuntime().CheckLatest(ctx); err != nil {
		writeErrFrom(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, m.nodeStatusPayload())
}

func (m *AdminMux) handleNodeRuntimeInstall(w http.ResponseWriter, r *http.Request) {
	if err := m.nodeRuntime().Install(); err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, map[string]interface{}{
		"ok":      true,
		"started": true,
		"node":    m.nodeRuntime().Status(),
	})
}

func (m *AdminMux) handleNodeRuntimeUpdate(w http.ResponseWriter, r *http.Request) {
	if err := m.nodeRuntime().Update(); err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, map[string]interface{}{
		"ok":      true,
		"started": true,
		"node":    m.nodeRuntime().Status(),
	})
}

func (m *AdminMux) handleNodeRuntimeCancel(w http.ResponseWriter, r *http.Request) {
	cancelled := m.nodeRuntime().Cancel()
	writeJSON(w, map[string]interface{}{
		"ok":        true,
		"cancelled": cancelled,
		"node":      m.nodeRuntime().Status(),
	})
}

func (m *AdminMux) handleNodeRuntimeDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.Version == "" {
		writeErrU(w, http.StatusBadRequest, "err_need_version", "缺少 version")
		return
	}
	if err := m.nodeRuntime().Delete(body.Version); err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, map[string]interface{}{
		"ok":      true,
		"deleted": body.Version,
		"node":    m.nodeRuntime().Status(),
	})
}
