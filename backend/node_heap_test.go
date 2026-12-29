package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// bytesToMB：字节数折算为最接近的整数 MB。
func TestBytesToMB(t *testing.T) {
	const mb = 1 << 20
	cases := []struct {
		in   int64
		want int
	}{
		{0, 0},
		{1, 0},
		{mb/2 - 1, 0}, // 0.499… MB → 0
		{mb / 2, 1},   // 0.5 MB → 1
		{mb - 1, 1},   // 0.999… MB → 1
		{mb, 1},
		{mb + mb/2 - 1, 1}, // 1.499… MB → 1
		{mb + mb/2, 2},     // 1.5 MB → 2
		{2248146944, 2144}, // node 实测默认堆上限
		{4344760320, 4143}, // ≈4143.49 MB → 4143
	}
	for _, tc := range cases {
		if got := bytesToMB(tc.in); got != tc.want {
			t.Fatalf("bytesToMB(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// detectNodeHeapLimitMB 只探测托管 Node.js（不再回退系统 PATH），结果按版本缓存。
func TestDetectNodeHeapLimitMBUsesManagedNode(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg); resetNodeHeapCache() })
	initConfig(&AppConfig{})
	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	installFakeManagedNode(t, dataDir)
	// 假 node 对 -e 输出 2147483648 字节 = 2048 MB。
	for i := 0; i < 2; i++ {
		if got := detectNodeHeapLimitMB(); got != 2048 {
			t.Fatalf("第 %d 次 detectNodeHeapLimitMB() = %d, want 2048", i+1, got)
		}
	}
}

// 没有托管 Node.js 时绝不能回退系统 PATH 里的 node：即便 PATH 里有 node，也返回 0。
func TestDetectNodeHeapLimitMBDoesNotFallbackToSystemPath(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg); resetNodeHeapCache() })
	initConfig(&AppConfig{})
	t.Setenv("HARNESS_DATA_DIR", t.TempDir())
	// 在 PATH 里放一个「看起来能用」的 node。
	binDir := t.TempDir()
	fakeNode := "#!/bin/sh\necho 4294967296\n"
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(fakeNode), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	resetNodeHeapCache()
	if got := detectNodeHeapLimitMB(); got != 0 {
		t.Fatalf("未安装托管 Node.js 时 detectNodeHeapLimitMB() = %d, want 0（不得回退系统 PATH）", got)
	}
	if got := defaultDshMemLimit(0); got != 0 {
		t.Fatalf("未安装托管 Node.js 时 defaultDshMemLimit(0) = %d, want 0", got)
	}
}

// defaultDshMemLimit：已设置时原样保留；未设置（0）时用托管 node 的探测值兜底。
func TestDefaultDshMemLimit(t *testing.T) {
	prevCfg := GetConfig()
	t.Cleanup(func() { initConfig(&prevCfg); resetNodeHeapCache() })
	initConfig(&AppConfig{})
	if got := defaultDshMemLimit(4096); got != 4096 {
		t.Fatalf("已设置的内存限制被改写: %d", got)
	}
	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	installFakeManagedNode(t, dataDir)
	if got := defaultDshMemLimit(0); got != 2048 {
		t.Fatalf("defaultDshMemLimit(0) = %d, want 2048", got)
	}
}

// 设置接口必须下发 runtime.nodeHeapLimitMB（前端在「自动设置」打开时展示它）。
func TestGetSettingsExposesNodeHeapLimitMB(t *testing.T) {
	prev := GetConfig()
	t.Cleanup(func() { initConfig(&prev); resetNodeHeapCache() })
	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	installFakeManagedNode(t, dataDir)
	// 走真实的默认值路径：配置里没有 dshMemLimit，由 LoadConfig 按托管 node 堆上限补齐。
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"dshPort":13080}`), 0o644); err != nil {
		t.Fatalf("写测试配置失败: %v", err)
	}
	cfg := LoadConfig(&RuntimeEnv{ConfigFile: cfgPath})
	initConfig(&cfg)

	m := &AdminMux{
		renv: &RuntimeEnv{},
		dsh:  newTestDshManager(t.TempDir(), ""),
	}
	rec := httptest.NewRecorder()
	m.handleGetSettings(rec, httptest.NewRequest(http.MethodGet, "/app/Harness/api/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("handleGetSettings 状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Config  AppConfig              `json:"config"`
		Runtime map[string]interface{} `json:"runtime"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析设置响应失败: %v", err)
	}
	raw, ok := resp.Runtime["nodeHeapLimitMB"]
	if !ok {
		t.Fatalf("响应缺少 runtime.nodeHeapLimitMB: %s", rec.Body.String())
	}
	got, _ := raw.(float64)
	if int(got) != 2048 {
		t.Fatalf("runtime.nodeHeapLimitMB = %v, want 2048", raw)
	}
	if resp.Config.DshMemLimit != 2048 {
		t.Fatalf("config.dshMemLimit = %d, want 2048", resp.Config.DshMemLimit)
	}
}

// 旧配置缺 dshMemLimit 字段时，默认值取托管 node 的堆上限，而不是写死的 2048。
func TestLoadConfigFillsMemLimitFromNode(t *testing.T) {
	prev := GetConfig()
	t.Cleanup(func() { initConfig(&prev); resetNodeHeapCache() })
	dataDir := t.TempDir()
	t.Setenv("HARNESS_DATA_DIR", dataDir)
	installFakeManagedNode(t, dataDir)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"dshPort":13080}`), 0o644); err != nil {
		t.Fatalf("写测试配置失败: %v", err)
	}
	cfg := LoadConfig(&RuntimeEnv{ConfigFile: path})
	if cfg.DshMemLimit != 2048 {
		t.Fatalf("缺 dshMemLimit 时 LoadConfig 得到 %d, want 2048", cfg.DshMemLimit)
	}
	// 已显式配置的值必须原样保留。
	path2 := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path2, []byte(`{"dshMemLimit":1234}`), 0o644); err != nil {
		t.Fatalf("写测试配置失败: %v", err)
	}
	if cfg := LoadConfig(&RuntimeEnv{ConfigFile: path2}); cfg.DshMemLimit != 1234 {
		t.Fatalf("已配置的 dshMemLimit 被改写: %d", cfg.DshMemLimit)
	}
}

// 手动设置（DshMemAuto=false）的 node 堆内存上限低于下限时必须整次拒绝保存，
// 值恰好等于下限则允许；「自动设置」打开时不校验这个持久化值（可能是历史遗留的小值）。
func TestSaveSettingsRejectsTooLowMemLimit(t *testing.T) {
	prev := GetConfig()
	t.Cleanup(func() { initConfig(&prev) })

	cfg := defaultConfig()
	cfg.DshPort = closedPort(t)
	cfg.ProxyPort = closedPort(t)
	cfg.DshMemAuto = false
	cfg.DshMemLimit = 4096
	initConfig(&cfg)

	m := &AdminMux{
		renv: &RuntimeEnv{ConfigFile: filepath.Join(t.TempDir(), "config.json")},
		dsh:  newTestDshManager(t.TempDir(), ""),
		auth: NewAuth(),
		boot: newBootState(),
	}

	// 低于下限：拒绝保存，内存值保持不变。
	code, resp := saveProxySettings(t, m, func(c *AppConfig) { c.DshMemLimit = minDshMemLimitMB - 1 })
	if code != http.StatusBadRequest {
		t.Fatalf("过低堆内存上限的保存状态 = %d, want 400 (%v)", code, resp)
	}
	if got := GetConfig().DshMemLimit; got != 4096 {
		t.Fatalf("被拒后内存上限 = %d, want 4096", got)
	}

	// 恰好等于下限：允许（只由前端给黄字提醒，不阻止保存）。
	code, resp = saveProxySettings(t, m, func(c *AppConfig) { c.DshMemLimit = minDshMemLimitMB })
	if code != http.StatusOK {
		t.Fatalf("等于下限的保存状态 = %d, want 200 (%v)", code, resp)
	}
	if got := GetConfig().DshMemLimit; got != minDshMemLimitMB {
		t.Fatalf("保存后内存上限 = %d, want %d", got, minDshMemLimitMB)
	}

	// 自动设置打开：持久化的小值不再阻止保存（自动模式不使用它）。
	code, resp = saveProxySettings(t, m, func(c *AppConfig) {
		c.DshMemAuto = true
		c.DshMemLimit = minDshMemLimitMB - 1
	})
	if code != http.StatusOK {
		t.Fatalf("自动设置下的小值保存状态 = %d, want 200 (%v)", code, resp)
	}
}

// 未安装托管 Node.js 且自动设置时，内存限制允许保持 0（不再以「必须大于 0」拒绝保存）。
func TestSaveSettingsAllowsZeroMemLimitWhenNodeMissing(t *testing.T) {
	prev := GetConfig()
	t.Cleanup(func() { initConfig(&prev); resetNodeHeapCache() })
	t.Setenv("HARNESS_DATA_DIR", t.TempDir())
	cfg := defaultConfig()
	cfg.DshPort = closedPort(t)
	cfg.ProxyPort = closedPort(t)
	cfg.DshMemAuto = true
	cfg.DshMemLimit = 0
	initConfig(&cfg)
	m := &AdminMux{
		renv: &RuntimeEnv{ConfigFile: filepath.Join(t.TempDir(), "config.json")},
		dsh:  newTestDshManager(t.TempDir(), ""),
		auth: NewAuth(),
		boot: newBootState(),
	}
	code, resp := saveProxySettings(t, m, func(c *AppConfig) { c.DshMemAuto = true; c.DshMemLimit = 0 })
	if code != http.StatusOK {
		t.Fatalf("未安装 Node.js 时自动模式允许保存，实得 %d (%v)", code, resp)
	}
}
