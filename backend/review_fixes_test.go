package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- 保存设置：空密码 = 未修改，clearPassword = 显式清除 ---

func TestSaveSettingsKeepsPasswordWhenEmpty(t *testing.T) {
	prev := GetConfig()
	t.Cleanup(func() { initConfig(&prev) })

	cfg := defaultConfig()
	cfg.Password = "Keep-Me-12_"
	cfg.AuthEnabled = true
	cfg.DshMemLimit = 2048
	initConfig(&cfg)

	renv := &RuntimeEnv{ConfigFile: filepath.Join(t.TempDir(), "config.json")}
	m := &AdminMux{renv: renv, dsh: newTestDshManager(t.TempDir(), ""), boot: newBootState()}

	save := func(mutate func(*AppConfig), clear bool) int {
		t.Helper()
		next := GetConfig()
		mutate(&next)
		body, _ := json.Marshal(map[string]interface{}{"config": next, "clearPassword": clear})
		rec := httptest.NewRecorder()
		m.handleSaveSettings(rec, httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(string(body))))
		return rec.Code
	}

	// 空密码（旧前端 / 清空输入框）：沿用已保存的口令，绝不能把鉴权抹成空。
	if code := save(func(c *AppConfig) { c.Password = "" }, false); code != http.StatusOK {
		t.Fatalf("空密码保存应成功，实际 %d", code)
	}
	if got := GetConfig().Password; got != "Keep-Me-12_" {
		t.Fatalf("空密码保存后口令被改掉: %q", got)
	}

	// clearPassword=true：显式清除。
	if code := save(func(c *AppConfig) { c.Password = "" }, true); code != http.StatusOK {
		t.Fatalf("清除密码应成功，实际 %d", code)
	}
	if got := GetConfig().Password; got != "" {
		t.Fatalf("clearPassword 后口令应为空，实际 %q", got)
	}
}

func TestGetSettingsNeverReturnsPlaintextPassword(t *testing.T) {
	prev := GetConfig()
	t.Cleanup(func() { initConfig(&prev) })
	cfg := defaultConfig()
	cfg.Password = "Secret-12_"
	initConfig(&cfg)

	m := &AdminMux{renv: &RuntimeEnv{}, dsh: newTestDshManager(t.TempDir(), "")}
	rec := httptest.NewRecorder()
	m.handleGetSettings(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("settings 状态码 = %d", rec.Code)
	}
	var resp struct {
		Config      AppConfig `json:"config"`
		HasPassword bool      `json:"hasPassword"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Config.Password != "" {
		t.Fatalf("settings 响应泄露了明文密码: %q", resp.Config.Password)
	}
	if !resp.HasPassword {
		t.Fatalf("hasPassword 应为 true")
	}
}

// --- 登录失败限速 ---

func TestLoginRateLimitedAfterFailures(t *testing.T) {
	prev := GetConfig()
	prevBase, prevMax, prevLock := loginFailBaseLock, loginFailMaxLock, loginFailMaxAttacks
	t.Cleanup(func() {
		initConfig(&prev)
		loginFailBaseLock, loginFailMaxLock, loginFailMaxAttacks = prevBase, prevMax, prevLock
	})
	loginFailBaseLock = time.Minute
	loginFailMaxLock = time.Minute
	loginFailMaxAttacks = 3

	cfg := defaultConfig()
	cfg.Password = "Abcd1234_"
	initConfig(&cfg)
	a := NewAuth()

	post := func(pwd string) *httptest.ResponseRecorder {
		form := strings.NewReader("password=" + url.QueryEscape(pwd))
		req := httptest.NewRequest(http.MethodPost, authLogin, form)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		rec := httptest.NewRecorder()
		if handled := a.handleAuthRoutes(rec, req, newProxyMount("")); !handled {
			t.Fatalf("POST %s 应被鉴权路由消费", authLogin)
		}
		return rec
	}

	for i := 0; i < 3; i++ {
		rec := post("wrong")
		if strings.Contains(rec.Body.String(), "尝试次数过多") {
			t.Fatalf("第 %d 次失败尚未到阈值，不应锁定", i+1)
		}
	}
	locked := post("Abcd1234_")
	if !strings.Contains(locked.Body.String(), "尝试次数过多") {
		t.Fatalf("达到阈值后正确口令也应被锁定: %s", locked.Body.String())
	}
}

// --- custom runtime：staging 内的符号链接不得指向 staging 外 ---

func TestCustomRuntimeRejectsEscapingSymlink(t *testing.T) {
	renv := &RuntimeEnv{DataDir: t.TempDir()}
	mgr := newCustomRuntimeManager(renv)
	stage := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stage, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(stage, "bin", "tool")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(stage, "escape")); err != nil {
		t.Fatal(err)
	}
	_, err := mgr.Register(customRuntimeRegisterRequest{
		Name: "tool", Version: "1.0.0", Description: "test", SourceType: "url",
		StagingDir: stage, Bins: []customRuntimeBinLink{{Name: "tool", Path: "bin/tool"}},
	})
	if err == nil || !strings.Contains(err.Error(), "outside staging_dir") {
		t.Fatalf("指向 staging 外的软链应被拒绝，实际 err=%v", err)
	}
	// 版本目录不得建出来：拒绝发生在复制阶段，删除半成品后只能剩父目录本身。
	if _, serr := os.Stat(filepath.Join(mgr.root, "tool", "1.0.0")); serr == nil {
		t.Fatalf("被拒的注册不应留下版本目录")
	}
}

// --- 日志下载（流式）仍可正常下发 ---

func TestDownloadLogStreamsContent(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "harness.log")
	if err := os.WriteFile(logPath, []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := &AdminMux{renv: &RuntimeEnv{LogFile: logPath}}
	rec := httptest.NewRecorder()
	m.handleDownloadLog(rec, httptest.NewRequest(http.MethodGet, "/api/logs/download", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Body.String(); got != "line1\nline2\n" {
		t.Fatalf("body = %q", got)
	}
}
