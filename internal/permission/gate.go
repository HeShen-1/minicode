package permission

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"sync"
)

// AskFunc 权限问询的人机端:展示决策原因后读用户输入,返回 (放行?, 是否"总是允许")。
// REPL 接到 REPL 自己的行源;评测里恒 (false, false)。nil = 永不问(自动拒绝)。
type AskFunc func(req Request, reason string) (allow, always bool)

// Gate = Decide 纯函数 + 会话内状态 + 持久化钩子(#17)。
// 工具在 Run 里只管 Check/Prompt,不感知档位与规则;谁来答是 REPL 的事(解耦,crush 形状)。
// 失败哲学:门没装配(nil)或问询端为 nil → 拒绝,绝不静默放行。
type Gate struct {
	mode       Mode
	parent     *Gate
	parentID   string
	generation uint64
	prompt     PromptDecisionFunc
	id         string
	list       allowlist
	sessionID  string
	rules      Rules
	ask        AskFunc
	persist    func([]string) error  // 命令 always-allow 持久化到项目配置;nil = 只记会话
	audit      func(PermissionAudit) // 审计 sink(#28);nil = 无审计,决策路径零变化

	mu     sync.Mutex
	grants map[string]bool
}

// NewGate 构造权限门。ask 为 nil 时 Ask 决策一律按拒绝处理(fail-safe)。
func NewGate(mode Mode, rules Rules, ask AskFunc, persist func([]string) error) *Gate {
	rules.AllowHosts = slices.Clone(rules.AllowHosts)
	rules.DenyHosts = slices.Clone(rules.DenyHosts)
	return &Gate{
		mode:    mode,
		id:      rand.Text(),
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
	CallID   string
	Response AskResponse
	Tool     string   // 工具自报名,如 run_command
	Action   Action   // read|write|execute|network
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

func (g *Gate) SetMode(m Mode) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.mode != m && (g.prompt != nil || m == ModePlan) {
		g.id = rand.Text()
	}
	g.mode = m
}

func (g *Gate) Mode() Mode {
	if g == nil {
		return ModeDefault
	}
	if g.parent != nil {
		return g.parent.Mode()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.mode
}

type callIDKey struct{}

func WithCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callIDKey{}, id)
}

// CallID 读取附着在工具执行上下文上的调用 ID，未附着时返回空串。
func CallID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(callIDKey{}).(string)
	return id
}

// FollowParent 仅在创建子门时绑定；子代理不能自行切到更宽松档位。
func (g *Gate) FollowParent(parent *Gate) {
	if parent == nil {
		return
	}
	g.parent = parent
	g.rules = parent.rules
}

// 调用者持子门锁，只从子到父取锁。子门授权独立，父门重置或换工作区时
// 使其失效，即使新旧 sessionID 相同。换档只作废未决批准。
func (g *Gate) syncParentLocked() {
	p := g.parent
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if g.generation != p.generation {
		clear(g.grants)
		g.generation = p.generation
	}
	if g.parentID != p.id {
		g.parentID = p.id
		g.id = rand.Text()
	}
	g.mode, g.prompt, g.sessionID, g.list = p.mode, p.prompt, p.sessionID, p.list
}

func (g *Gate) SetPromptV2(fn PromptDecisionFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prompt = fn
	g.id = rand.Text()
}

// SetWorkspace 绑定规范工作区；空 dir 使用用户目录。切换工作区使未决批准和会话授权失效。
func (g *Gate) SetWorkspace(workspace, dir string) error {
	l, err := workspaceList(workspace, dir)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.list = l
	g.generation++
	g.id = rand.Text()
	clear(g.grants)
	return err
}

func (g *Gate) ResetSessionGrants(sessionID ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.grants)
	g.generation++
	g.id = rand.Text()
	g.sessionID = ""
	if len(sessionID) > 0 {
		g.sessionID = sessionID[0]
	}
}

func (g *Gate) decide(req Request, mode Mode) (Decision, string, AskResponse) {
	d, reason := DecideDetail(mode, g.rules, req)
	if mode == ModePlan && d == Ask && req.Action != ActionNetwork {
		return Deny, "plan 档禁止未确认只读的操作", AskResponse{}
	}
	if g.parent != nil && mode == ModePlan && req.Action == ActionExecute && !defaultReadOnly(req.Command) {
		return Deny, "子代理受主门 plan 档限制", AskResponse{}
	}
	if d != Ask || !canRemember(req) {
		return d, reason, AskResponse{}
	}
	rule := g.grantScopeOf(req.Command)
	g.mu.Lock()
	g.syncParentLocked()
	granted, l := g.grants[rule], g.list
	g.mu.Unlock()
	if granted {
		return Allow, "本会话已人工放行过相同调用", AskResponse{Decision: OutcomeAllowSession, RuleSummary: rule}
	}
	if l.path != "" {
		if rules, err := l.read(); err == nil && slices.Contains(rules, rule) {
			return Allow, "命中工作区用户白名单", AskResponse{Decision: OutcomeAllowAlways, RuleSummary: rule, Persisted: true}
		}
	}
	return d, reason, AskResponse{}
}

func (g *Gate) Check(req Request) (Decision, string) {
	if g == nil {
		return Deny, "权限门未配置,拒绝执行(fail-safe)"
	}
	mode := g.Mode()
	d, reason, response := g.decide(req, mode)
	if d != Ask {
		a := auditOf(req, mode, d, false, "-", reason)
		a.Response = response
		g.report(a)
	}
	return d, reason
}

func (g *Gate) Prompt(req Request, reason string) bool {
	if g == nil {
		return false
	}
	d, _, _ := g.promptRequest(context.Background(), req, reason, g.Mode())
	return d == Allow
}

// CheckV2 完成一次判定与必要的问询。自动放行时人工选择为空。
func (g *Gate) CheckV2(ctx context.Context, req Request) (Decision, string, AskResponse) {
	if g == nil {
		return Deny, "权限门未配置,拒绝执行(fail-safe)", AskResponse{}
	}
	mode := g.Mode()
	d, reason, response := g.decide(req, mode)
	if ctx.Err() != nil {
		d, reason, response = Deny, ctx.Err().Error(), AskResponse{}
	}
	if d == Ask {
		return g.promptRequest(ctx, req, reason, mode)
	}
	a := auditOf(req, mode, d, false, "-", reason)
	a.CallID = CallID(ctx)
	a.Response = response
	g.report(a)
	return d, reason, response
}

func (g *Gate) promptRequest(ctx context.Context, req Request, reason string, mode Mode) (Decision, string, AskResponse) {
	g.mu.Lock()
	g.syncParentLocked()
	fn := g.prompt
	p := PromptRequest{GateID: g.id, SessionID: g.sessionID, Request: req, Reason: reason}
	g.mu.Unlock()
	p.CallID = CallID(ctx)
	p.CanRemember = canRemember(req)
	if ctx.Err() != nil {
		return Deny, ctx.Err().Error(), AskResponse{Decision: OutcomeDeny}
	}
	asked := fn != nil || g.ask != nil
	answer := "-"
	r := AskResponse{}
	if asked {
		answer = "N"
		r.Decision = OutcomeDeny
	}
	if fn != nil {
		choice, err := fn(ctx, p)
		if err == nil {
			switch choice.Decision {
			case OutcomeAllowOnce, OutcomeAllowSession, OutcomeAllowAlways:
				r.Decision = choice.Decision
			}
		}
	} else if g.ask != nil {
		if allow, always := g.ask(req, reason); allow {
			r.Decision = OutcomeAllowOnce
			if always {
				answer = "a"
				r.Decision = OutcomeAllowSession
			}
		}
	}
	d := Deny
	g.mu.Lock()
	g.syncParentLocked()
	current := g.mode
	if fn == nil {
		mode = current
	}
	if ctx.Err() != nil || p.GateID != g.id || current != mode || (mode == ModePlan && req.Action != ActionNetwork) || Decide(mode, g.rules, req) == Deny {
		r.Decision = OutcomeDeny
		reason = "权限请求已取消或失效"
		answer = "N"
	}
	if r.Decision != "" && r.Decision != OutcomeDeny {
		d = Allow
		if !p.CanRemember {
			r.Decision = OutcomeAllowOnce
		} else {
			r.RuleSummary = g.grantScopeOf(req.Command)
		}
		switch r.Decision {
		case OutcomeAllowOnce:
			answer = "y"
		case OutcomeAllowSession:
			g.grants[r.RuleSummary] = true
			if fn != nil {
				answer = "session"
			}
		case OutcomeAllowAlways:
			answer = "always"
		}
	}
	// 在锁内确定批准归属。磁盘读改写由 allowlist 自行串行，不能阻塞换档或会话重置。
	list := g.list
	g.mu.Unlock()
	if r.Decision == OutcomeAllowAlways {
		if list.path == "" || list.update(r.RuleSummary, false) != nil {
			r.PersistErr = "用户白名单保存失败，仅本次放行"
		} else {
			r.Persisted = true
		}
		// 等待磁盘时可能已切到 plan 或换了会话。保留实际落盘结果，拒绝继续派发。
		g.mu.Lock()
		g.syncParentLocked()
		if p.GateID != g.id || ctx.Err() != nil {
			d, reason = Deny, "权限请求已取消或失效"
		}
		g.mu.Unlock()
	}
	if fn == nil && r.Decision == OutcomeAllowSession && g.persist != nil && mode != ModeDefault {
		if err := g.persist([]string{r.RuleSummary}); err == nil {
			r.Persisted = true
			reason += ";allow 规则已持久化到项目配置"
		} else {
			r.PersistErr = "项目配置保存失败，本会话仍生效"
			fmt.Fprintln(os.Stderr, r.PersistErr)
		}
	}
	a := auditOf(req, mode, d, asked, answer, reason)
	a.CallID, a.Response = p.CallID, r
	g.report(a)
	return d, reason, r
}

func (g *Gate) grantScopeOf(command string) string {
	return grantScopeFor(g.rules.GrantScopeTools, command)
}

// auditDetail 摘要列:命令或路径,超 80 rune 截断——审计行保持 jq 可读,
// 一条超长命令不能把 JSONL 行变成日志灾难。
func auditDetail(req Request) string {
	s := req.Command
	if req.Action == ActionNetwork {
		s = req.Host
	}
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
