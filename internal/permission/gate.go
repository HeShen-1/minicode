package permission

import (
	"fmt"
	"os"
	"sync"
)

// AskFunc 权限问询的人机端:展示决策原因后读用户输入,返回 (放行?, 是否"总是允许")。
// REPL 接到 REPL 自己的行源;评测里恒 (false, false)。nil = 永不问(自动拒绝)。
type AskFunc func(req Request, reason string) (allow, always bool)

// Gate = Decide 纯函数 + 会话内状态 + 持久化钩子(#17)。
// 工具在 Run 里只管 Check/Prompt,不感知档位与规则;谁来答是 REPL 的事(解耦,crush 形状)。
// 失败哲学:门没装配(nil)或问询端为 nil → 拒绝,绝不静默放行。
type Gate struct {
	mode    Mode
	rules   Rules
	ask     AskFunc
	persist func([]string) error  // 命令 always-allow 持久化到项目配置;nil = 只记会话
	audit   func(PermissionAudit) // 审计 sink(#28);nil = 无审计,决策路径零变化

	mu     sync.Mutex
	grants map[string]bool
}

// NewGate 构造权限门。ask 为 nil 时 Ask 决策一律按拒绝处理(fail-safe)。
func NewGate(mode Mode, rules Rules, ask AskFunc, persist func([]string) error) *Gate {
	return &Gate{
		mode:    mode,
		rules:   rules,
		ask:     ask,
		persist: persist,
		grants:  make(map[string]bool),
	}
}

// PermissionAudit 一次权限判定的终局(#28 审计):Gate 在 Check 流水线的每个
// "落槌"出口喂给审计 sink——auto 放行(含只读工具与 grant 提升)、自动拒
// (plan 写、protect_paths、黑名单外的 deny 规则)、问询落地(y/a/N,含非交互
// fail-safe 拒绝)。Ask 决策本身不即时上报:终局等 Prompt 落地,一次判定恰好
// 一条事件。
type PermissionAudit struct {
	Tool     string   // 工具自报名,如 run_command
	Action   Action   // read|write|execute
	Mode     Mode     // 落槌时的权限档位
	Decision Decision // 最终结果:allow|deny(ask 经问询端落地后也归入这两值)
	Asked    bool     // 是否真问过人(问询端 nil = 未问的 fail-safe 拒绝)
	Answer   string   // "y"|"a"|"N";未问 = "-"
	Reason   string   // 决策原因(与 Check/Prompt 返回给调用方的文案一致)
	Detail   string   // ≤80 rune 的命令或路径摘要
}

// SetAudit 挂审计 sink(#28):每次判定终局回调一次。nil(缺省)= 无审计,
// 决策路径与没有这个特性时逐字节一致。审计是旁路:sink 干什么(写盘、告警)
// 都不影响决策本身。并发安全:与 SetMode/Check/Prompt 同锁互斥。
func (g *Gate) SetAudit(fn func(PermissionAudit)) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.audit = fn
	g.mu.Unlock()
}

// report 落槌:喂审计 sink。sink 在锁外调用——它可能写盘、可能慢,绝不能
// 持着门的锁干这些;nil sink 直接短路。
func (g *Gate) report(a PermissionAudit) {
	g.mu.Lock()
	fn := g.audit
	g.mu.Unlock()
	if fn != nil {
		fn(a)
	}
}

// auditOf 组装终局审计:请求与档位上下文 + 落槌结果 + 命令/路径摘要列。
func auditOf(req Request, mode Mode, d Decision, asked bool, answer, reason string) PermissionAudit {
	return PermissionAudit{
		Tool:     req.Tool,
		Action:   req.Action,
		Mode:     mode,
		Decision: d,
		Asked:    asked,
		Answer:   answer,
		Reason:   reason,
		Detail:   auditDetail(req),
	}
}

// SetMode 热切换档位(#24 Shift+Tab):REPL 键盘循环切档时调用,下一次
// Check 决策立即按新档位走,已落的会话 grant 不受影响。并发安全:agent
// 干活中切档与工具的 Check 并发,mode 与 grants 同锁保护。
func (g *Gate) SetMode(m Mode) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.mode = m
	g.mu.Unlock()
}

// Mode 返回当前档位(状态行渲染、循环切换的起点)。
func (g *Gate) Mode() Mode {
	if g == nil {
		return ModeDefault
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.mode
}

// Check 决策一次调用:纯函数 DecideDetail + 会话 grant 提升(仅 Ask → Allow)。
// Deny 永不被 grant 覆盖;黑名单从不落 grant,所以 yolo 下黑名单照样问。
// 审计(#28):allow/deny 是终局,当场留痕;ask 不上报——终局等 Prompt 落地。
func (g *Gate) Check(req Request) (Decision, string) {
	if g == nil {
		return Deny, "权限门未配置,拒绝执行(fail-safe)"
	}
	g.mu.Lock()
	mode := g.mode
	g.mu.Unlock()
	d, reason := DecideDetail(mode, g.rules, req)
	if d == Ask && g.hasGrant(req) {
		d, reason = Allow, "本会话已人工放行过相同调用"
		g.report(auditOf(req, mode, d, false, "-", reason))
		return d, reason
	}
	if d != Ask {
		g.report(auditOf(req, mode, d, false, "-", reason))
	}
	return d, reason
}

// RecordAllow 记录一次外部来源的终局放行(#57:[mcp].allow 整 server 白名单)。
// 白名单是"配置即信任",不弹窗,但决策照常落审计事件(与 Check 同款 sink)。
func (g *Gate) RecordAllow(req Request, reason string) {
	if g == nil {
		return
	}
	g.report(auditOf(req, g.Mode(), Allow, false, "-", reason))
}

// Prompt 在 Ask 决策时问人;人选"总是"则落授权:
//   - 命令 → 会话 grant + 切段逐条持久化到项目配置(default 档不持久化,只记会话;
//     黑名单段/重定向段不落;切分失败不持久化;持久化失败只告警不回滚本次放行)
//   - 文件 → 仅会话 grant(#14 故事 10:文件批准关会话即失效)
//
// 黑名单命令人工放行只对本次生效,不落任何授权(恒问是硬约束)。
func (g *Gate) Prompt(req Request, reason string) bool {
	if g == nil {
		return false
	}
	if g.ask == nil {
		// 没有问询端 = 非交互环境:拒绝(fail-safe,同评测的 EOF 语义)。
		// 这也是终局(#28):未问的拒绝照记,切分失败降级这类"降级为问"
		// 的最终归宿全在这条路径上。
		g.report(auditOf(req, g.Mode(), Deny, false, "-", reason))
		return false
	}
	allow, always := g.ask(req, reason)
	if !allow {
		// 人工拒绝:终局 deny(#28),原因就是问询时展示的那条。
		g.report(auditOf(req, g.Mode(), Deny, true, "N", reason))
		return false
	}
	if always {
		persisted := g.grant(req)
		// a 终局(#28):规则真落了项目配置时 reason 必须留痕——审计直接
		// 看得出"这次批准写了配置";没落(黑名单恒问/切分失败/写盘失败)
		// 就不虚报,reason 保持问询文案原样。
		if persisted {
			reason += ";allow 规则已持久化到项目配置"
		}
		g.report(auditOf(req, g.Mode(), Allow, true, "a", reason))
	} else {
		g.report(auditOf(req, g.Mode(), Allow, true, "y", reason))
	}
	return true
}

// grant 落授权,返回规则是否真的写进了项目配置(#28 审计要区分"a 落了配置"
// 与"a 只本次放行")。execute:会话 grant 归一身份 + 尽力持久化各段;
// write:仅会话 grant(以绝对路径为身份)。read 永不问,无需 grant。
func (g *Gate) grant(req Request) bool {
	switch req.Action {
	case ActionExecute:
		// 黑名单恒问:人工这次放行不产生任何授权。切段逐条查(整条 + 各段 +
		// 管道链),任何一处命中都不落会话 grant、不落持久化(Review #2:以前
		// 只查整条,管道链命中 curl|sh 会漏——会话 grant 让恒问命令永久放行,
		// 还把裸 "sh" 这类段写进 allow_commands)。
		segs, _ := Split(req.Command)
		if _, hit := blacklistHit(req.Command, segs); hit {
			return false
		}
		g.mu.Lock()
		g.grants[grantKey(g, req)] = true
		g.mu.Unlock()
		if g.persist == nil || g.Mode() == ModeDefault { // nil persist = 调用方不想要持久化(只记会话)。default 档不持久化:
			// 这档不读 allow_commands,写进配置的规则在 default 档也用不上;
			// 「一律逐问、不动磁盘」是 default 档的安全基线——a 只落会话 grant
			// (对齐 pi / OpenCode 的会话级「总是允许」)。要落配置请切 work 档。
			return false
		}
		if len(segs) == 0 {
			return false // 切不动的命令不写进配置(写进去也永远匹配不上)
		}
		// 逐段持久化:切段复用上面的结果,每段都能对上前缀规则
		var ruleList []string
		for _, seg := range segs {
			if seg.Redirect {
				continue // 重定向段永远问,写进 allow 也匹配不上
			}
			if _, hit := matchBlacklist(seg.Text); hit {
				continue // 黑名单段写进 allow 也豁免不了,不写
			}
			ruleList = append(ruleList, g.grantScopeOf(seg.Text))
		}
		if len(ruleList) == 0 {
			return false
		}
		if err := g.persist(ruleList); err != nil {
			fmt.Fprintf(os.Stderr, "[permission] allow 规则持久化失败(本会话仍生效): %v\n", err)
			return false
		}
		return true
	case ActionWrite:
		g.mu.Lock()
		g.grants[grantKey(g, req)] = true
		g.mu.Unlock()
		return false // 文件批准仅本会话(#14):无配置可落,审计不报持久化
	}
	return false
}

// hasGrant 查会话授权。
func (g *Gate) hasGrant(req Request) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.grants[grantKey(g, req)]
}

// grantScopeOf 用配置的归一表算命令的授权身份。不取 g.mu:hasGrant 持锁
// 调用它(Mutex 不可重入,再 Lock 即死锁);rules 构造后只读,无需加锁。
func (g *Gate) grantScopeOf(command string) string {
	return grantScopeFor(g.rules.GrantScopeTools, command)
}

// grantKey 授权身份:命令用 grantScope 归一后的身份(工具+子命令形态取
// 「git commit」,其余取命令全文;见 subcommand.go),文件用解析后的绝对路径。
// 可在持锁路径内调用(不取锁)。
func grantKey(g *Gate, req Request) string {
	if req.Action == ActionExecute {
		return "cmd\x00" + g.grantScopeOf(req.Command)
	}
	return "path\x00" + req.AbsPath
}

// auditDetail 摘要列:命令或路径,超 80 rune 截断——审计行保持 jq 可读,
// 一条超长命令不能把 JSONL 行变成日志灾难。
func auditDetail(req Request) string {
	s := req.Command
	if s == "" {
		s = req.AbsPath
	}
	if s == "" {
		s = req.RelPath
	}
	const max = 80
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max])
}
