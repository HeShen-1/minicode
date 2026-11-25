// Package config 集中所有可调参数:常量、模型解析、secret.env 兜底、system prompt。
// 改参数只进这个文件(解耦原则,同 Python 版)。
package config

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/HeShen-1/minicode/internal/permission"
)

const (
	MaxToolLines          = 50    // 单个工具输出截断:最多这么多行
	MaxToolChars          = 4000  // ...以及最多这么多字符
	CompactThresholdChars = 20000 // 整个历史超过这么多字符 → 触发摘要压缩(阈值不能大于压缩调用自身的容量)
)

// CompactPrompt 摘要压缩的指令(压缩是有损的:摘要丢掉的细节永远回不来,
// 所以必须保留目标/动作/发现/未决——同 Python 版)。
const CompactPrompt = "把下面的 agent 对话历史压缩成一份摘要,供你自己在后续对话中继续任务时使用。" +
	"必须保留:用户的目标、已执行的动作(读/写了哪些文件、跑了哪些命令及结果)、" +
	"重要发现、尚未解决的问题。控制在 500 字以内,直接输出摘要正文。"

// BaseDir 是安全边界的根:工具的读写圈死在这里。
// 与 Python 版(仓库目录)不同,Go 版默认是**当前工作目录**——
// 真实 code agent 的惯例(CC/codex 同款):你在哪个项目里启动它,它就在哪个项目里干活。
// 可用 MINI_AGENT_DIR 覆盖。
func BaseDir() string {
	if d := os.Getenv("MINI_AGENT_DIR"); d != "" {
		abs, err := filepath.Abs(d)
		if err == nil {
			return abs
		}
		return d
	}

	d, err := os.Getwd()
	if err != nil {
		return "."
	}
	return d
}

// LoadSecretEnv 在终端缺 ANTHROPIC_* 时,从工作目录的 secret.env 补上。
// 真实环境变量优先(仅当未设置才 Setenv);该文件已 gitignore,key 永不进代码。
func LoadSecretEnv() {
	data, err := os.ReadFile(filepath.Join(BaseDir(), "secret.env"))
	if err != nil {
		return // 没有该文件就交给 SDK 自己的 env 解析
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			v = strings.Trim(v, `"'`)
			if os.Getenv(k) == "" {
				_ = os.Setenv(strings.TrimSpace(k), v)
			}
		}
	}
}

// Model 返回模型 id。"[1M]" 这类后缀是客户端标记,直发 API 会报 err 1211(GLM 实测,#4)。
func Model() string {
	m := os.Getenv("MINI_AGENT_MODEL")
	if m == "" {
		m = os.Getenv("ANTHROPIC_MODEL")
	}
	if m == "" {
		m = "glm-5.3-flash"
	}
	return stripModelSuffix(m)
}

// stripModelSuffix 剥掉 "[1M]" 这类客户端后缀:直发 API 会报 err 1211(GLM 实测,#4)。
func stripModelSuffix(m string) string {
	if i := strings.Index(m, "["); i >= 0 {
		return m[:i]
	}
	return m
}

// Profile 返回当前行为档位(A/B 实验用,MINI_AGENT_PROFILE 切换,阶段 3 结论)。
func Profile() string {
	if p := os.Getenv("MINI_AGENT_PROFILE"); p != "" {
		return p
	}
	return "default"
}

// GenerateOpts 是发给 LanguageModel.Generate 的逃生舱参数(#18)。
// 默认 nil = 全默认(anthropic 适配器里 GLM thinking 显式关);
// MINI_AGENT_THINKING=1/on/true/yes 时显式开 thinking(吃 max_tokens 与延迟,想清楚再开)。
// ValidEfforts effort 档位(#33):off=关 thinking;强度五档
// low/medium/high/xhigh/max = 思考程度 1024/2048/3072/6144/12288(内部映射到
// 协议层的 thinking_budget——那只是表达"想多久"的形状,不是用户预算)。
// effort 不改 max_tokens、不改上下文窗口:上下文永远是模型支持的最大值。
var ValidEfforts = []string{"off", "low", "medium", "high", "xhigh", "max"}

// effortOpts effort → Generate 逃生舱参数(#33 /effort)。
func effortOpts(level string) map[string]any {
	// 只表达思考程度:不再写 max_tokens。生成上限与上下文窗口由模型/配置决定,
	// 与 effort 无关。thinking_budget 是协议用来表达程度的内部形状,不是预算口径。
	switch level {
	case "low":
		return map[string]any{"thinking": true, "thinking_budget": 1024}
	case "medium":
		return map[string]any{"thinking": true, "thinking_budget": 2048}
	case "high":
		return map[string]any{"thinking": true, "thinking_budget": 3072}
	case "xhigh":
		return map[string]any{"thinking": true, "thinking_budget": 6144}
	case "max":
		return map[string]any{"thinking": true, "thinking_budget": 12288}
	}
	return nil // off/未知:显式关(不写 = anthropic 默认关,#4 纪律)
}

// LoadEffort 读 [无段] effort 键(#33);非法值点名报错。
func LoadEffort() (string, error) {
	fc, err := loadFile()
	if err != nil {
		return "off", err
	}
	if fc.Effort == "" {
		return "off", nil
	}
	for _, v := range ValidEfforts {
		if strings.EqualFold(v, fc.Effort) {
			return v, nil
		}
	}
	return "", fmt.Errorf("effort %q 非法(合法: %s)", fc.Effort, strings.Join(ValidEfforts, "|"))
}

// EffortOptsFor 档位 → opts(REPL /effort 热切用,#33)。
func EffortOptsFor(level string) map[string]any { return effortOpts(level) }

func GenerateOpts() map[string]any {
	if lvl, err := LoadEffort(); err == nil && lvl != "off" {
		return effortOpts(lvl)
	}
	switch strings.ToLower(os.Getenv("MINI_AGENT_THINKING")) {
	case "1", "true", "on", "yes":
		return map[string]any{"thinking": true}
	default:
		return nil
	}
}

// SystemPrompt 五段骨架:身份 / 环境事实 / 工具策略 / 输出风格 / 约束。
// 想改 agent 行为,第一杠杆是这里,不是改代码。
func SystemPrompt(profile string) string {
	return SystemPromptAt(profile, BaseDir())
}

// SystemPromptAt 为隔离工作目录生成与正常路径同口径的提示词。
func SystemPromptAt(profile, dir string) string {
	identity := "你是 minicode,运行在用户终端里的编程助手。"
	environment := fmt.Sprintf(
		"工作目录: %s(读写只限此目录)\n操作系统: Linux;Python 命令是 python3(本机没有 python)\n今天: %s",
		dir, time.Now().Format("2006-01-02"))
	toolPolicy := "工具使用策略:\n" +
		"- 先读再改:修改任何文件前,先 read_file 确认现状;write_file 是整文件覆盖,写入前想清楚完整内容\n" +
		"- run_command 每条都需要用户按 y 确认,可能被拒\n" +
		"- 被拒或报错:换思路或问用户,不要原样重试\n" +
		"- 回答项目进度类问题前,先读 AGENTS.md,并用 gh issue view <n> --comments 查相关 issue 的评论再下结论;issue 状态 OPEN 不等于未实施"
	outputStyle := "回答用中文,先结论后细节,简洁。"
	constraints := "不碰工作目录外的任何东西;不确定就问,不猜。"
	base := identity + "\n\n" + environment + "\n\n" + toolPolicy + "\n\n" + outputStyle + "\n\n" + constraints
	switch profile {
	case "careful":
		return base + "\n\n行为倾向:宁可多问,不可错改。把握不足时,先向用户陈述计划再动手。"
	case "bold":
		return base + "\n\n行为倾向:自主推进。能自己决定就直接做,不要请示;只在真正两难时才问用户。"
	default:
		return base
	}
}

// SystemPromptFor 按权限档位生成 system prompt:default 档文案与历史版本
// 逐字节一致(评测分数口径不动);非 default 档追加一行档位边界说明,
// 让模型知道自己当前能做什么、什么会被拒(错误文本即指令的延伸)。
func SystemPromptFor(profile string, mode permission.Mode) string {
	prompt := SystemPrompt(profile)
	switch mode {
	case permission.ModeWork:
		prompt += "\n\n权限档位 work:allow_commands 白名单内的命令自动执行,其余命令需要用户确认。"
	case permission.ModePlan:
		prompt += "\n\n权限档位 plan:只读探索——写文件与非只读命令会被直接拒绝;" +
			"请只做探查并输出计划,不要尝试写入,被拒不重试。"
	case permission.ModeYolo:
		prompt += "\n\n权限档位 yolo:命令自动执行,仅危险命令(如 rm -rf / sudo / 强制推送)会拦下请用户确认。"
	}
	// #54:项目指令在尾部注入;每问重建时重读(文件改了下一问生效)。
	// 评测路径显式豁免:eval 直接调 SystemPrompt,见 internal/eval/eval.go 的说明。
	return AppendProjectInstructions(prompt, BaseDir())
}

// ===== provider 路由(#15/#18)=====

// configFileName 是项目配置文件名,放工作目录(与 secret.env 同层)。
const configFileName = ".minicode.toml"

// legacyConfigFileName 改名前的配置名(2026-11-17 mini-agent → minicode):
// 新名不存在而旧名存在时沿用旧文件,迁移成本为零。
const legacyConfigFileName = ".mini-agent.toml"

// defaultProviderName 是内置默认 provider 的名字,保留今日 GLM/anthropic 行为;
// toml 里显式写 [provider.default] 可以覆盖它。
const defaultProviderName = "default"

// Selection 是解析完成的 provider 选择:入口(repl/eval)拿它构造 LanguageModel。
// 密钥永不进这里——配置里只出现环境变量名,值启动时才从环境解析(密钥不落盘)。
type Selection struct {
	Name       string // provider 名(toml 段名 key;内置为 "default")
	Protocol   string // 协议名,决定用哪个适配器(anthropic / openai-compat)
	BaseURLEnv string // toml 原样引用的环境变量名;空 = 用 SDK 默认
	BaseURL    string // 启动时从 BaseURLEnv 解析出的值;BaseURLEnv 为空时它也为空
	APIKeyEnv  string // 密钥的环境变量名(openai-compat 用;空 = 匿名后端如 ollama)
	Model      string // 已解析的模型 id("[1M]" 类客户端后缀已剥)
}

// fileConfig 是 .minicode.toml 的解码目标。schema 收敛在 provider 路由 +
// permissions 规则(#17)+ 主题(theme.go);未知字段经 md.Undecoded() 直接
// 报错列出,绝不静默吞。
type fileConfig struct {
	DefaultProvider string                  `toml:"default_provider"`
	Providers       map[string]providerSpec `toml:"provider"`
	Permissions     permissionsSpec         `toml:"permissions"`
	Theme           string                  `toml:"theme"`
	Effort          string                  `toml:"effort"`
	Agent           agentSpec               `toml:"agent"`
	Themes          map[string]themeSpec    `toml:"themes"`
	UI              uiSpec                  `toml:"ui"`
	Keys            map[string]string       `toml:"keys"`        // #56:action = "ctrl+j"
	MCP             map[string]any          `toml:"mcp"`         // #57:[mcp] allow + [mcp.<name>] 段;严格校验在 LoadMCP
	Attachments     attachmentsSpec         `toml:"attachments"` // #64:图片附件(开关/缩放/格式/SVG)
}

// permissionsSpec 是 [permissions] 段:命令前缀规则与禁写 glob(#17)。
// 密钥无关;读默认全开,规则只收紧命令与写。
type permissionsSpec struct {
	AllowCommands []string `toml:"allow_commands"`
	DenyCommands  []string `toml:"deny_commands"`
	ProtectPaths  []string `toml:"protect_paths"`
	// GrantScopeTools 覆盖「工具+子命令」授权身份归一表(nil/空 = 内置默认表;
	// 完整替换,不与默认表合并)。见 internal/permission/subcommand.go。
	GrantScopeTools []string `toml:"grant_scope_tools"`
}

// toRules 换成 permission 包的规则类型(值拷贝,config 不持有引用)。
func (p permissionsSpec) toRules() permission.Rules {
	return permission.Rules{
		AllowCommands:   p.AllowCommands,
		DenyCommands:    p.DenyCommands,
		ProtectPaths:    p.ProtectPaths,
		GrantScopeTools: p.GrantScopeTools,
	}
}

// validated 校验规则:空规则、非法 glob 显式报错——半残规则绝不静默失效。
func (p permissionsSpec) validated() (permission.Rules, error) {
	for name, list := range map[string][]string{
		"allow_commands":    p.AllowCommands,
		"deny_commands":     p.DenyCommands,
		"grant_scope_tools": p.GrantScopeTools,
	} {
		for _, r := range list {
			if strings.TrimSpace(r) == "" {
				return permission.Rules{}, fmt.Errorf("permissions.%s 含空规则", name)
			}
		}
	}
	for _, g := range p.ProtectPaths {
		if err := permission.ValidateGlob(g); err != nil {
			return permission.Rules{}, fmt.Errorf("permissions.protect_paths: %w", err)
		}
	}
	return p.toRules(), nil
}

// providerSpec 是一段 provider 配置。密钥只以环境变量名出现(base_url_env /
// api_key_env),值永远从环境/secret.env 读,不落盘。
type providerSpec struct {
	Protocol   string `toml:"protocol"`
	BaseURLEnv string `toml:"base_url_env"`
	APIKeyEnv  string `toml:"api_key_env"`
	Model      string `toml:"model"`
}

// ConfigPath 返回配置文件路径(工作目录下,与 secret.env 同层):
// 新名 .minicode.toml 优先;仅存在旧名 .mini-agent.toml 时沿用旧文件并提示改名。
func ConfigPath() string {
	newer := filepath.Join(BaseDir(), configFileName)
	if _, err := os.Stat(newer); err == nil {
		return newer
	}
	legacy := filepath.Join(BaseDir(), legacyConfigFileName)
	if _, err := os.Stat(legacy); err == nil {
		fmt.Fprintf(os.Stderr, "提示: 检测到旧配置 .mini-agent.toml,minicode 将沿用;建议改名为 .minicode.toml\n")
		return legacy
	}
	return newer
}

// Load 加载并解析 provider 路由配置:
//   - 无 .minicode.toml → 内置 default provider(与今日 GLM/anthropic 行为逐字节一致,#15 验收)
//   - 有 toml → default_provider 选出后端;未知字段/缺段显式报错或安全默认,绝不静默吞
//
// env 与 secret.env 仍是兜底:toml 未写 model 时回落 MINI_AGENT_MODEL / ANTHROPIC_MODEL 链;
// base_url_env / api_key_env 只存环境变量名,值启动时才解析(密钥不落盘)。
func Load() (Selection, error) {
	fc, err := loadFile()
	if err != nil {
		return Selection{}, err
	}
	return fc.resolve()
}

// LoadPermissions 解析 [permissions] 段为权限规则(#17):
//   - 无 toml / 无该段 → 零规则(读默认全开,命令走档位默认)
//   - 空规则、非法 glob 显式报错,绝不静默失效
func LoadPermissions() (permission.Rules, error) {
	fc, err := loadFile()
	if err != nil {
		return permission.Rules{}, err
	}
	return fc.Permissions.validated()
}

// LoadProvider 按名字解析单个 provider(#22):task 子代理的 model 参数路由。
// "default" 无显式段 → 内置主模型(恒可解析,与 Load 同源);
// 未知名字 → 显式报错并列出全部可用名(错误即下一步指引)。
// 校验与 Load 同一套:protocol 必填、env 空值报错、model 剥客户端后缀。
func LoadProvider(name string) (Selection, error) {
	fc, err := loadFile()
	if err != nil {
		return Selection{}, err
	}
	return fc.resolveNamed(name)
}

// loadFile 是 Load 与 LoadPermissions 共用的读取+严格解码:
// 无文件返回零值结构;未知字段列出报错(合法字段清单含 permissions 三项)。
func loadFile() (fileConfig, error) {
	data, err := os.ReadFile(ConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return fileConfig{}, nil
	}
	if err != nil {
		return fileConfig{}, fmt.Errorf("read %s: %w", ConfigPath(), err)
	}
	var fc fileConfig
	md, err := toml.Decode(string(data), &fc)
	if err != nil {
		return fileConfig{}, fmt.Errorf("parse %s: %w", ConfigPath(), err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			ks := k.String()
			// #57:[mcp.<name>] 的任意键由 LoadMCP 严格校验(map[string]any 捕获),
			// 不在这里当成"未知字段"重复报错。
			if ks == "mcp" || strings.HasPrefix(ks, "mcp.") {
				continue
			}
			keys = append(keys, ks)
		}
		if len(keys) > 0 {
			return fileConfig{}, fmt.Errorf(
				"%s: 未知配置字段: %s(合法字段: default_provider / provider.<name>.protocol|base_url_env|api_key_env|model / permissions.allow_commands|deny_commands|protect_paths|grant_scope_tools / agent.command_timeout_ms|todo_tool|instructions_budget|project_instructions|custom_commands|interactive_extra_commands|max_turns|api_retries|tool_output_max_lines|tool_output_max_chars|background_notify|loop_detection|turn_compaction / theme / themes.<name> 的 base|light|colors.*|banner|banner_gradient|prompt|answer|exit_line|input_frame|placeholder|input_label|tool_line|turn_line|status_segments|status_sep|status_label_color|status_value_color|diff_add|diff_del|diff_context|diff_hunk|diff_lineno|diff_linenoe|syntax_keyword|syntax_string|syntax_comment|selection|cursor / keys.<action> / ui.context_window|resize_debounce_ms|exit_guard_ms|paste_fold_min_lines|show_key_hints|at_attach_max_bytes|bang_shell|set_title|bell|hyperlinks|task_progress|esc_esc_undo|theme_auto / attachments.enabled|max_bytes|max_edge|jpeg_quality|auto_resize|svg_to_png|formats)",
				ConfigPath(), strings.Join(keys, ", "))
		}
	}
	return fc, nil
}

// AppendAllowCommands 把前缀规则并入项目配置的 [permissions].allow_commands
// (命令 always-allow 的持久化,#17)。幂等(已有规则不重复);
// 只重写 [permissions] 段本身,其余内容(未知段/注释/未知键)逐字节保留;
// 嵌套表与损坏 toml 拒绝改写——自动写配置绝不弄脏用户手写的部分。
func AppendAllowCommands(rules []string) error {
	path := ConfigPath()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	original := string(data)

	// 解析现有内容:不合法直接报错,绝不带病重写
	m := map[string]any{}
	if original != "" {
		if _, err := toml.Decode(original, &m); err != nil {
			return fmt.Errorf("parse %s: %w(拒绝对损坏配置追加)", path, err)
		}
	}
	perms, _ := m["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	for k, v := range perms {
		switch v.(type) {
		case map[string]any, []map[string]any:
			return fmt.Errorf("[permissions].%s 是嵌套表,拒绝自动改写(请手工编辑)", k)
		}
	}

	// 合并:已有顺序保留,新规则去重追加;非字符串项拒绝(混合数组无法编码)
	existing, _ := perms["allow_commands"].([]any)
	allow := make([]any, 0, len(existing)+len(rules))
	seen := map[string]bool{}
	for _, v := range existing {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("permissions.allow_commands 含非字符串项 %v,拒绝自动改写", v)
		}
		seen[s] = true
		allow = append(allow, s)
	}
	for _, r := range rules {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		allow = append(allow, r)
	}
	perms["allow_commands"] = allow

	var body bytes.Buffer
	if err := toml.NewEncoder(&body).Encode(perms); err != nil {
		return fmt.Errorf("encode permissions: %w", err)
	}
	block := "[permissions]\n" + body.String()

	updated := splicePermissionsSection(original, block)
	// 原子写:临时文件 + rename,崩溃不留半截配置
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(updated), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// splicePermissionsSection 把 original 里的 permissions 区域整体替换为 block;
// 没有该区域则追加到文件尾。区域不只是 [permissions] 段头:根节里的顶层
// 点分键(permissions.allow_commands = ...)同样在根表就地定义 permissions
// 表——无视它们盲目追加 [permissions] 段会"表已定义"解析错误,下次启动直接
// 起不来(Review #10)。点分区域的块不落原位:根级键值必须排在一切表头之前,
// 插早了会把区域后面的顶层键吞进 [permissions] 表;块插到根节末尾
// (下一个真实段头处),点分行就地删除。多行字符串内的段头不算(三引号配对跳过)。
func splicePermissionsSection(original, block string) string {
	if strings.TrimSpace(original) == "" {
		return block
	}
	lines := strings.Split(original, "\n")
	mlFence := func(line string) bool {
		return strings.Count(line, `"""`)%2 == 1 || strings.Count(line, "'''")%2 == 1
	}
	start, end := -1, -1
	inMultiline := false
	headerRegion := false // 区域起点是 [permissions] 段头:裸键属于段内,不作边界
	sawHeader := false    // 已见过任何段头:此后的点分键属于某张表,不是根节 permissions
	for i, line := range lines {
		if mlFence(line) {
			inMultiline = !inMultiline
			continue
		}
		if inMultiline {
			continue
		}
		t := strings.TrimSpace(line)
		if isSectionHeader(t) {
			sawHeader = true
		}
		if start >= 0 {
			stop := isSectionHeader(t)
			if !headerRegion && !stop { // 点分键区域:另一张表的顶层键也收尾,别人的键不吞
				if k := topLevelKeyName(t); k != "" && !isPermissionsTopLevelKey(k) {
					stop = true
				}
			}
			if stop {
				end = i
				break
			}
			continue
		}
		switch {
		case isPermissionsHeader(t):
			start, headerRegion = i, true
		case isPermissionsDescendantHeader(t):
			start, headerRegion = i, false
		case !sawHeader && isPermissionsTopLevelKey(t):
			start, headerRegion = i, false
		}
	}

	blockLines := strings.Split(block, "\n")
	var out []string
	switch {
	case start < 0: // 追加:与前文留一个空行
		out = lines
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, blockLines...)
	case headerRegion: // [permissions] 段:段头处换新,段尾照旧保留
		out = append([]string{}, lines[:start]...)
		out = append(out, blockLines...)
		if end >= 0 {
			out = append(out, lines[end:]...)
		}
	default: // 点分区域:点分行就地删除,块插到根节末尾(下一个段头前)
		out = append([]string{}, lines[:start]...)
		if end >= 0 {
			ins := firstHeaderFrom(lines, end)
			out = append(out, lines[end:ins]...)
			out = append(out, blockLines...)
			out = append(out, lines[ins:]...)
		} else {
			out = append(out, blockLines...)
		}
	}
	return strings.Join(out, "\n")
}

// firstHeaderFrom 从 from 行起找第一个真实段头行(三引号多行字符串感知),
// 找不到返回 len(lines)。
func firstHeaderFrom(lines []string, from int) int {
	inML := false
	for i := from; i < len(lines); i++ {
		l := lines[i]
		if strings.Count(l, `"""`)%2 == 1 || strings.Count(l, "'''")%2 == 1 {
			inML = !inML
			continue
		}
		if inML {
			continue
		}
		if isSectionHeader(strings.TrimSpace(l)) {
			return i
		}
	}
	return len(lines)
}

// isSectionHeader 报告一行(去空白后)是否 TOML 表头([x] 或 [[x]])。
func isSectionHeader(line string) bool {
	return strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]")
}

// isPermissionsHeader 报告一行是否 [permissions] 段头(容忍 [ permissions ] 写法)。
func isPermissionsHeader(line string) bool {
	t := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "["), "]")
	return strings.TrimSpace(t) == "permissions"
}

// isPermissionsDescendantHeader 报告一行是否 permissions 后代段头
// ([permissions.x] / [[permissions.x]]):它同样声明了 permissions 表的存在,
// 追加 [permissions] 前必须把它当区域边界。
func isPermissionsDescendantHeader(line string) bool {
	t := strings.TrimSpace(line)
	if !isSectionHeader(t) {
		return false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(t, "["), "]")
	if strings.HasPrefix(inner, "[") && strings.HasSuffix(inner, "]") {
		inner = inner[1 : len(inner)-1] // [[permissions.x]] 数组表
	}
	parts := strings.Split(inner, ".")
	return len(parts) >= 2 && strings.TrimSpace(parts[0]) == "permissions"
}

// isPermissionsTopLevelKey 报告键名是否 permissions 本尊或其点分后代
// (permissions / permissions.x / permissions.x.y):
//   - 一行是键赋值时(经 topLevelKeyName),它代表根表就地定义的 permissions
//     表——区域起点;
//   - 点分区域内扫描时,它代表还是 permissions 自己的键,不作边界。
func isPermissionsTopLevelKey(key string) bool {
	return key == "permissions" || strings.HasPrefix(key, "permissions.")
}

// topLevelKeyName 报告一行是否顶层裸键赋值,是则返回键名(形如 name 或
// name.sub);段头、注释、多行数组/字符串续行都返回空串。
func topLevelKeyName(line string) string {
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[") {
		return ""
	}
	eq := strings.Index(t, "=")
	if eq <= 0 {
		return ""
	}
	key := strings.TrimSpace(t[:eq])
	if strings.ContainsAny(key, " \t\"'") {
		return "" // 键段含空白/引号:是续行或带引号的怪写法,不当顶层键处理
	}
	return key
}

// builtinSelection 是无 toml 时的 provider 选择:逐字节复刻今日 GLM/anthropic 行为。
func builtinSelection() Selection {
	return Selection{
		Name:     defaultProviderName,
		Protocol: "anthropic",
		Model:    Model(),
	}
}

// resolve 把解码后的 toml 结构路由成 Selection:
//   - default_provider 缺省:零个 provider → 内置 default(安全默认);
//     恰好一个 → 用它(安全默认);多个 → 显式报错(歧义错误不静默吞)
//   - 其余路由与校验全部走 resolveNamed(与 LoadProvider 共用)
func (fc fileConfig) resolve() (Selection, error) {
	name := fc.DefaultProvider
	if name == "" {
		switch len(fc.Providers) {
		case 0:
			return builtinSelection(), nil
		case 1:
			for k := range fc.Providers {
				name = k
			}
		default:
			return Selection{}, fmt.Errorf("default_provider 未指定且定义了多个 provider(%s): 必须显式指定 default_provider",
				strings.Join(slices.Sorted(maps.Keys(fc.Providers)), ", "))
		}
	}
	return fc.resolveNamed(name)
}

// resolveNamed 按名字解析 provider:Load 的路由尾段 + LoadProvider(#22)的入口。
//   - "default" 无显式段 → 内置 GLM/anthropic(恒可解析)
//   - 未知名字 → 显式报错并点名 + 列出可用名
//   - 其余校验与 Load 同一套(见 resolveNamedChecks)
func (fc fileConfig) resolveNamed(name string) (Selection, error) {
	spec, ok := fc.Providers[name]
	if !ok {
		if name == defaultProviderName {
			return builtinSelection(), nil // 内置 default 恒可解析(无显式节时)
		}
		return Selection{}, fmt.Errorf("provider %q 不存在(可用: %s)",
			name, strings.Join(slices.Sorted(maps.Keys(fc.Providers)), ", "))
	}
	return resolveNamedChecks(name, spec)
}

// resolveNamedChecks 单个 provider 的必填校验与 Selection 组装(Load/LoadProvider 共用尾段)。
//   - [provider.<name>] 缺 protocol → 显式必填校验
//   - model 缺省回落 env 链;toml 显式 model 优先于 env(显式配置 > env 兜底)
//   - base_url_env / api_key_env 指向的环境变量为空 → 显式报错;
//     SDK 默认(anthropic)与匿名端点(openai-compat 的 ollama)仅限未声明时使用
func resolveNamedChecks(name string, spec providerSpec) (Selection, error) {
	if spec.Protocol == "" {
		return Selection{}, fmt.Errorf("[provider.%s] 缺少 protocol 字段(支持 \"anthropic\" / \"openai-compat\")", name)
	}
	sel := Selection{Name: name, Protocol: spec.Protocol, BaseURLEnv: spec.BaseURLEnv,
		APIKeyEnv: spec.APIKeyEnv, Model: stripModelSuffix(spec.Model)}
	if sel.Model == "" {
		sel.Model = Model() // env 兜底链,与今日一致
	}
	if spec.BaseURLEnv != "" {
		v := os.Getenv(spec.BaseURLEnv)
		if v == "" {
			return Selection{}, fmt.Errorf("[provider.%s] base_url_env=%q 指向的环境变量为空(检查终端 env 或 secret.env)",
				name, spec.BaseURLEnv)
		}
		sel.BaseURL = v
	}
	if spec.APIKeyEnv != "" {
		if os.Getenv(spec.APIKeyEnv) == "" {
			return Selection{}, fmt.Errorf("[provider.%s] api_key_env=%q 指向的环境变量为空(检查终端 env 或 secret.env)",
				name, spec.APIKeyEnv)
		}
	}
	return sel, nil
}

// ContextWindowFor 按模型 id 返回已知的最大上下文 tokens;0 = 未知(底栏 ctx 段
// 退回 in/out 文本)。只登记实机口径清楚的 GLM 中转:1M;不猜别的模型。
// [ui].context_window 显式配置优先,本函数只在没配时兜底。
func ContextWindowFor(model string) int {
	if strings.Contains(strings.ToLower(model), "glm") {
		return 1_000_000
	}
	return 0
}

// ProviderEntry /model 选择器的候选(#33):name 是 [provider.<名>] 段名。
type ProviderEntry struct {
	Name, Protocol, Model, BaseURL, APIKeyEnv string
}

// ListProviders 列出配置里的全部 provider(含 default 兜底,#33 /model)。
func ListProviders() []ProviderEntry {
	fc, err := loadFile()
	if err != nil {
		fc = fileConfig{}
	}
	out := []ProviderEntry{}
	for name, sp := range fc.Providers {
		out = append(out, ProviderEntry{Name: name, Protocol: sp.Protocol,
			Model: sp.Model, BaseURL: sp.BaseURLEnv, APIKeyEnv: sp.APIKeyEnv})
	}
	if len(out) == 0 || fc.DefaultProvider == "" || fc.DefaultProvider == "default" {
		out = append([]ProviderEntry{{Name: "default"}}, out...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
