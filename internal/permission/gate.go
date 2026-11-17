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
	persist func([]string) error // 命令 always-allow 持久化到项目配置;nil = 只记会话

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
func (g *Gate) Check(req Request) (Decision, string) {
	if g == nil {
		return Deny, "权限门未配置,拒绝执行(fail-safe)"
	}
	g.mu.Lock()
	mode := g.mode
	g.mu.Unlock()
	d, reason := DecideDetail(mode, g.rules, req)
	if d == Ask && g.hasGrant(req) {
		return Allow, "本会话已人工放行过相同调用"
	}
	return d, reason
}

// Prompt 在 Ask 决策时问人;人选"总是"则落授权:
//   - 命令 → 会话 grant + 切段逐条持久化到项目配置(黑名单段/重定向段不落;
//     切分失败不持久化;持久化失败只告警不回滚本次放行)
//   - 文件 → 仅会话 grant(#14 故事 10:文件批准关会话即失效)
//
// 黑名单命令人工放行只对本次生效,不落任何授权(恒问是硬约束)。
func (g *Gate) Prompt(req Request, reason string) bool {
	if g == nil {
		return false
	}
	if g.ask == nil {
		return false // 没有问询端 = 非交互环境:拒绝(fail-safe,同评测的 EOF 语义)
	}
	allow, always := g.ask(req, reason)
	if !allow {
		return false
	}
	if always {
		g.grant(req)
	}
	return true
}

// grant 落授权。execute:会话 grant 原始命令 + 尽力持久化各段;
// write:仅会话 grant(以绝对路径为身份)。read 永不问,无需 grant。
func (g *Gate) grant(req Request) {
	switch req.Action {
	case ActionExecute:
		// 黑名单恒问:人工这次放行不产生任何授权。切段逐条查(整条 + 各段 +
		// 管道链),任何一处命中都不落会话 grant、不落持久化(Review #2:以前
		// 只查整条,管道链命中 curl|sh 会漏——会话 grant 让恒问命令永久放行,
		// 还把裸 "sh" 这类段写进 allow_commands)。
		segs, _ := Split(req.Command)
		if _, hit := blacklistHit(req.Command, segs); hit {
			return
		}
		g.mu.Lock()
		g.grants[grantKey(req)] = true
		g.mu.Unlock()
		if g.persist == nil {
			return
		}
		if len(segs) == 0 {
			return // 切不动的命令不写进配置(写进去也永远匹配不上)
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
			ruleList = append(ruleList, seg.Text)
		}
		if len(ruleList) == 0 {
			return
		}
		if err := g.persist(ruleList); err != nil {
			fmt.Fprintf(os.Stderr, "[permission] allow 规则持久化失败(本会话仍生效): %v\n", err)
		}
	case ActionWrite:
		g.mu.Lock()
		g.grants[grantKey(req)] = true
		g.mu.Unlock()
	}
}

// hasGrant 查会话授权。
func (g *Gate) hasGrant(req Request) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.grants[grantKey(req)]
}

// grantKey 授权身份:命令用原始命令全文(crush 的 GrantKey=完整命令语义),
// 文件用解析后的绝对路径。
func grantKey(req Request) string {
	if req.Action == ActionExecute {
		return "cmd\x00" + req.Command
	}
	return "path\x00" + req.AbsPath
}
