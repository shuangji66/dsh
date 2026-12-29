// 内置浏览器的工具契约：schema、参数翻译、命令名、ref 的展示格式。
//
// 为什么单独一个文件：这四项都是**写给模型看的形状**，改它们等于改我们对外的
// 契约（工具描述直接决定模型什么时候会用它），而与驱动进程怎么实现无关。
// 两套字段名（MCP 的 snake_case / 驱动的 camelCase）刻意不共用结构体，
// 见 browserArgs 的注释。
package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// browserToolDefs 返回 tools/list 的内容。
//
// 描述是模型判断「什么时候该用、下一步用哪个」的唯一依据，必须写触发条件而不是
// 功能介绍：这条服务注册成 alwaysLoad，描述会原样进每一次请求。
func browserToolDefs() []map[string]any {
	return []map[string]any{
		{
			"name": toolBrowserOpen,
			"description": "用真实浏览器打开网页，返回标题、可交互元素清单（带 ref）。" +
				"**只有需要浏览器时才用它**：页面靠 JS 渲染、要登录态或 cookie、要点击/翻页/填表、" +
				"要确认实际渲染效果或截图、要用页面里的接口取结构化数据。" +
				"只要静态正文（文档、文章、API 说明）时用 web_fetch 更省。" +
				"url 可写 https 地址、裸域名或本地文件路径。打开后先 browser_text 看正文，" +
				"需要操作时用 browser_snapshot 取 ref。**给出最终答复前必须 browser_close**。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":        map[string]any{"type": "string", "description": "页面地址（http(s)、裸域名或本地文件）"},
					"wait_until": map[string]any{"type": "string", "enum": []string{"load", "domcontentloaded", "networkidle"}, "description": "等页面到什么状态再返回；默认 load"},
					"timeout_ms": map[string]any{"type": "integer", "description": "本次操作超时（毫秒），默认 90000"},
				},
				"required":             []string{"url"},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserSnapshot,
			"description": "重新采集当前页面的可交互元素与 ref（链接/按钮/输入框/选项卡）。" +
				"页面跳转或局部刷新之后旧 ref 会失效，**点击前不确定就重新 snapshot**。" +
				"返回的 ref 只能用于本页，换页后要重新取。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"max_refs": map[string]any{"type": "integer", "minimum": 1, "maximum": 400, "description": "最多列多少个元素，默认 200"},
				},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserText,
			"description": "取当前页面（或指定区域）的可见正文。比读整页 HTML 省 token，" +
				"判断「页面上说了什么」用它；需要确认结构或可点击项时再用 browser_snapshot。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"selector":  map[string]any{"type": "string", "description": "CSS 选择器，限定取哪一块；默认整页 body"},
					"max_chars": map[string]any{"type": "integer", "description": "正文上限，默认 12000 字符"},
				},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserClick,
			"description": "点击元素。定位优先级：ref（来自 browser_snapshot）> CSS selector > 可见文字。" +
				"文字有歧义时用 ref，别猜。点击后返回地址与是否发生跳转；" +
				"**不可逆动作（提交/下单/删除/发送）之后必须再读一次页面确认结果**。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":        map[string]any{"type": "string", "description": "browser_snapshot 给出的 ref（如 e3）"},
					"selector":   map[string]any{"type": "string", "description": "CSS 选择器"},
					"text":       map[string]any{"type": "string", "description": "可见文字（唯一匹配时用它最省事）"},
					"timeout_ms": map[string]any{"type": "integer", "description": "超时（毫秒），默认 90000"},
				},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserType,
			"description": "向输入框填写文本（先清空再填），可选回车提交。登录与搜索框用这个，" +
				"不要用 browser_eval 拼 DOM 事件——那样不会触发前端框架的受控输入。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":      map[string]any{"type": "string", "description": "输入框的 ref"},
					"selector": map[string]any{"type": "string", "description": "CSS 选择器"},
					"text":     map[string]any{"type": "string", "description": "要填的内容"},
					"clear":    map[string]any{"type": "boolean", "description": "先清空（默认直接 fill，等价于替换）"},
					"submit":   map[string]any{"type": "boolean", "description": "填完按回车提交"},
				},
				"required":             []string{"text"},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserPress,
			"description": "在当前焦点按一个键（Enter / Escape / Tab / ArrowDown / Control+a）。" +
				"下拉菜单、模态框、提交后返回上一页这类键盘操作靠它。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key": map[string]any{"type": "string", "description": "键名，例如 Enter"},
				},
				"required":             []string{"key"},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserScreenshot,
			"description": "把当前页面截成图片存到工作区里的文件，返回路径（默认 .harness-browser/shot-*.png）。" +
				"要看布局、颜色、图表、验证码时用它，再用 Read 工具打开那张图；不要用截图代替文字阅读。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":      map[string]any{"type": "string", "description": "保存路径（相对工作区，绝对路径也必须在工作区里）"},
					"full_page": map[string]any{"type": "boolean", "description": "整页长截图（默认只截视口）"},
				},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserEval,
			"description": "在当前页面执行一段 JS **表达式**并返回 JSON。" +
				"适合取结构化数据、滚动到底部、读取 DOM 属性：`document.title`、" +
				"`[...document.querySelectorAll('a')].map(a=>a.href)`。" +
				"注意它是表达式不是函数体（要返回值的最后一句），也不要拿它模拟点击/输入。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"script":    map[string]any{"type": "string", "description": "JS 表达式"},
					"max_chars": map[string]any{"type": "integer", "description": "返回结果上限，默认 20000 字符"},
				},
				"required":             []string{"script"},
				"additionalProperties": false,
			},
		},
		{
			"name":        toolBrowserStatus,
			"description": "查看浏览器是否已启动、用的哪个内核、当前地址。会话里拿不准状态时先看它，不要盲目重新打开。",
			"inputSchema": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			"name": toolBrowserClose,
			"description": "关闭浏览器并释放内存。**任务结束、给出最终答复之前必须调用**——" +
				"无头浏览器一个进程常占几百 MB，这台机器是常驻 NAS。关掉之后下次 browser_open 会重新启动，" +
				"登录态不保留。",
			"inputSchema": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
	}
}

// browserArgs 把 MCP 工具参数（snake_case）翻成驱动进程的参数（camelCase）。
//
// 两边不共用一个结构体是刻意的：MCP 的字段名是给模型看的（与其它 MCP 服务保持
// snake_case 一致），驱动进程的字段名只在本仓库内使用；改一边不该牵动另一边。
func browserArgs(tool string, raw json.RawMessage) (map[string]any, error) {
	var in struct {
		URL       string `json:"url"`
		WaitUntil string `json:"wait_until"`
		TimeoutMS int    `json:"timeout_ms"`
		MaxRefs   int    `json:"max_refs"`
		Selector  string `json:"selector"`
		MaxChars  int    `json:"max_chars"`
		Ref       string `json:"ref"`
		Text      string `json:"text"`
		Clear     bool   `json:"clear"`
		Submit    bool   `json:"submit"`
		Key       string `json:"key"`
		Path      string `json:"path"`
		FullPage  bool   `json:"full_page"`
		Script    string `json:"script"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, fmt.Errorf("参数解析失败: %w", err)
		}
	}
	args := map[string]any{}
	switch tool {
	case toolBrowserOpen:
		if strings.TrimSpace(in.URL) == "" {
			return nil, fmt.Errorf("url 不能为空")
		}
		args["url"] = in.URL
		if in.WaitUntil != "" {
			args["waitUntil"] = in.WaitUntil
		}
		if in.TimeoutMS > 0 {
			args["timeoutMs"] = in.TimeoutMS
		}
		if in.MaxRefs > 0 {
			args["maxRefs"] = in.MaxRefs
		}
	case toolBrowserSnapshot:
		if in.MaxRefs > 0 {
			args["maxRefs"] = in.MaxRefs
		}
	case toolBrowserText:
		if in.Selector != "" {
			args["selector"] = in.Selector
		}
		if in.MaxChars > 0 {
			args["maxChars"] = in.MaxChars
		}
	case toolBrowserClick:
		if in.Ref == "" && in.Selector == "" && in.Text == "" {
			return nil, fmt.Errorf("需要 ref / selector / text 三者之一（ref 来自 browser_snapshot）")
		}
		if in.Ref != "" {
			args["ref"] = in.Ref
		}
		if in.Selector != "" {
			args["selector"] = in.Selector
		}
		if in.Text != "" {
			args["text"] = in.Text
		}
		if in.TimeoutMS > 0 {
			args["timeoutMs"] = in.TimeoutMS
		}
	case toolBrowserType:
		if in.Ref == "" && in.Selector == "" {
			return nil, fmt.Errorf("需要 ref 或 selector 定位输入框")
		}
		if in.Ref != "" {
			args["ref"] = in.Ref
		}
		if in.Selector != "" {
			args["selector"] = in.Selector
		}
		args["text"] = in.Text
		args["clear"] = in.Clear
		args["submit"] = in.Submit
	case toolBrowserPress:
		if strings.TrimSpace(in.Key) == "" {
			return nil, fmt.Errorf("key 不能为空")
		}
		args["key"] = in.Key
	case toolBrowserScreenshot:
		if in.Path != "" {
			args["path"] = in.Path
		}
		args["fullPage"] = in.FullPage
	case toolBrowserEval:
		if strings.TrimSpace(in.Script) == "" {
			return nil, fmt.Errorf("script 不能为空")
		}
		args["script"] = in.Script
		if in.MaxChars > 0 {
			args["maxChars"] = in.MaxChars
		}
	}
	return args, nil
}

// runnerCmd 把工具名映射成驱动进程的命令名。
func runnerCmd(tool string) string {
	switch tool {
	case toolBrowserOpen:
		return "open"
	case toolBrowserSnapshot:
		return "snapshot"
	case toolBrowserText:
		return "text"
	case toolBrowserClick:
		return "click"
	case toolBrowserType:
		return "type"
	case toolBrowserPress:
		return "press"
	case toolBrowserScreenshot:
		return "screenshot"
	case toolBrowserEval:
		return "eval"
	case toolBrowserStatus:
		return "status"
	case toolBrowserClose:
		return "close"
	}
	return ""
}

// runnerRef 是页面上一项可交互元素。
type runnerRef struct {
	Ref      string `json:"ref"`
	Role     string `json:"role"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Disabled bool   `json:"disabled"`
}

// formatRefs 把元素清单排成模型好读的紧凑列表。
//
// ref 必须放在行首：模型下一次 click 要照着它抄，埋在句子里就会被抄错。
func formatRefs(refs []runnerRef) string {
	if len(refs) == 0 {
		return "（页面上没有可交互元素：可能要等 JS 渲染，或这页只用来看正文——用 browser_text）"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "可交互元素 %d 个（ref 只能用于当前页面）：\n", len(refs))
	for _, r := range refs {
		line := fmt.Sprintf("  %s  %s", r.Ref, r.Role)
		if r.Type != "" {
			line += "/" + r.Type
		}
		if r.Name != "" {
			line += "  " + r.Name
		}
		if r.Disabled {
			line += "  （禁用）"
		}
		b.WriteString(line + "\n")
	}
	return browserTruncate(b.String(), 6000, "\n…（元素过多，已截断；可以传 max_refs 缩小范围）")
}
