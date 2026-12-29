package main

// mcp_api.go —— MCP 管理页的 HTTP 接口。
//
//	GET  /api/mcp          MCP 服务器列表（profile patch 行 + home 行 + servers 条目）
//	POST /api/mcp/save     新增 / 编辑（带 revision，冲突回 409）
//	POST /api/mcp/toggle   启停（写/删 disabled 覆盖项）
//	POST /api/mcp/delete   删除 profile patch 行并清理独占凭据

import (
	"encoding/json"
	"io"
	"net/http"
)

func mcpResponse(payload *mcpListPayload) map[string]interface{} {
	if payload == nil {
		payload = &mcpListPayload{Servers: []mcpServerView{}}
	}
	return map[string]interface{}{
		"ok":                true,
		"available":         payload.Available,
		"connectorsEnabled": payload.ConnectorsEnabled,
		"revision":          payload.Revision,
		"servers":           payload.Servers,
	}
}

func (m *AdminMux) handleMcpList(w http.ResponseWriter, r *http.Request) {
	payload, _, err := m.mcpSnapshot()
	if err != nil {
		writeErrFrom(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, mcpResponse(payload))
}

func (m *AdminMux) handleMcpSave(w http.ResponseWriter, r *http.Request) {
	var in mcpSaveInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil && err != io.EOF {
		writeErrU(w, http.StatusBadRequest, "err_bad_request", "Malformed request: %s", "detail", err.Error())
		return
	}
	payload, err := m.mcpSaveServer(in)
	if err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, mcpResponse(payload))
}

func (m *AdminMux) handleMcpToggle(w http.ResponseWriter, r *http.Request) {
	var in mcpToggleInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeErrU(w, http.StatusBadRequest, "err_bad_request", "Malformed request: %s", "detail", err.Error())
		return
	}
	payload, err := m.mcpToggleServer(in)
	if err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, mcpResponse(payload))
}

func (m *AdminMux) handleMcpDelete(w http.ResponseWriter, r *http.Request) {
	var in mcpDeleteInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeErrU(w, http.StatusBadRequest, "err_bad_request", "Malformed request: %s", "detail", err.Error())
		return
	}
	payload, err := m.mcpDeleteServer(in)
	if err != nil {
		writeErrOperation(w, err)
		return
	}
	writeJSON(w, mcpResponse(payload))
}
