package ui

import (
	"fmt"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
)

// approvalGuardWindow 抑制无键盘增强协议终端的 OS 连发键（IsRepeat=false）误批，
// 与滑动防连发窗口共用 150ms 人类反应下限。
const approvalGuardWindow = 150 * time.Millisecond

// approvalRepeatGuard 在审批弹窗切换或用户持续按住确认键时抑制普通终端连发事件：
// Esc/d/n 显式拒绝零延迟放行；y/s/a/Enter 命中新弹窗保护窗或同键滑动间隔 <150ms
// 时一律忽略并刷新时间戳，直到用户真实松键 >=150ms。
type approvalRepeatGuard struct {
	shownAt   time.Time
	lastKey   string
	lastKeyAt time.Time
}

func (g *approvalRepeatGuard) markShown(now time.Time) { g.shownAt = now }
func (g *approvalRepeatGuard) clearShown()             { g.shownAt = time.Time{} }

func (g *approvalRepeatGuard) allow(keyID string, bypass bool, now time.Time) bool {
	if bypass {
		return true
	}
	inWindow := !g.shownAt.IsZero() && now.Sub(g.shownAt) < approvalGuardWindow
	sliding := keyID != "" && keyID == g.lastKey && !g.lastKeyAt.IsZero() && now.Sub(g.lastKeyAt) < approvalGuardWindow
	g.lastKey = keyID
	g.lastKeyAt = now
	return !(inWindow || sliding)
}

// ApprovalTarget 显式绑定一次权限问询的归属身份（蓝图 §5.1）。
// 任何迟到或来自旧回合/旧调用/旧权限门的按键都因目标不匹配而被安全丢弃。
type ApprovalTarget struct {
	TurnID    int64
	SessionID string
	CallID    string
	GateID    string
}

// approvalChoice 对应审批条上的单个选项。
type approvalChoice struct {
	Decision permission.GrantDecision
	Shortcut string
	Label    string
	Enabled  bool
}

// approvalState 保存当前挂起的 4 态权限审批及其冻结草稿。
type approvalState struct {
	Target      ApprovalTarget
	Req         permission.PromptRequest
	CanSession  bool
	CanAlways   bool
	Selected    int
	Choices     []approvalChoice
	FrozenDraft string
	Reply       chan<- permission.AskResponse
	Resolved    bool
}

// CanRememberRequest 判断某次权限请求是否允许记住授权（蓝图 §3.4 & §5.1）。
// 直接复用 internal/permission 的切分与高危黑名单判定，不重复造规则解析器：
//   - 复合命令、管道、重定向、切分失败、命中黑名单一律不可记忆（Session/Always 均禁用）。
//   - 文件写操作仅允许本会话记忆（Session 启用、Always 禁用）。
func CanRememberRequest(req permission.Request) (canSession, canAlways bool) {
	switch req.Action {
	case permission.ActionExecute:
		segs, err := permission.Split(req.Command)
		if err != nil || len(segs) != 1 || segs[0].Redirect {
			return false, false
		}
		// ModeYolo 下只有黑名单/异常命令会降级为 Ask，据此零重复复用权威黑名单。
		if permission.Decide(permission.ModeYolo, permission.Rules{}, req) != permission.Allow {
			return false, false
		}
		return true, true
	case permission.ActionWrite:
		return true, false
	default:
		return false, false
	}
}

func newApprovalState(target ApprovalTarget, req permission.PromptRequest, draft string, reply chan<- permission.AskResponse, msg i18n.Messages) *approvalState {
	canSession, canAlways := CanRememberRequest(req.Request)
	ap := &approvalState{
		Target:      target,
		Req:         req,
		CanSession:  canSession,
		CanAlways:   canAlways,
		FrozenDraft: draft,
		Reply:       reply,
	}
	ap.rebuildChoices(msg)
	// 默认高亮 Deny（索引 0，fail-safe），防止无意识回车或连续弹窗误放行。
	ap.Selected = 0
	return ap
}

func (a *approvalState) rebuildChoices(msg i18n.Messages) {
	a.Choices = []approvalChoice{
		{Decision: permission.OutcomeDeny, Shortcut: "n", Label: msg.PermDeny, Enabled: true},
		{Decision: permission.OutcomeAllowOnce, Shortcut: "y", Label: msg.PermOnce, Enabled: true},
		{Decision: permission.OutcomeAllowSession, Shortcut: "s", Label: msg.PermSession, Enabled: a.CanSession},
		{Decision: permission.OutcomeAllowAlways, Shortcut: "a", Label: msg.PermAlways, Enabled: a.CanAlways},
	}
	if a.Selected < 0 || a.Selected >= len(a.Choices) || !a.Choices[a.Selected].Enabled {
		a.Selected = 0
	}
}

func (a *approvalState) move(delta int) {
	n := len(a.Choices)
	if n == 0 {
		return
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	for i := 0; i < n; i++ {
		next := (a.Selected + step + n) % n
		a.Selected = next
		if a.Choices[next].Enabled {
			return
		}
	}
}

func (a *approvalState) keyHint(msg i18n.Messages) string {
	switch {
	case a.CanSession && a.CanAlways:
		return msg.KeyHintApproval
	case a.CanSession:
		return msg.KeyHintApprovalSession
	default:
		return msg.KeyHintApprovalNoRemember
	}
}

// decisionForKey 严格检查真实按键字段，返回决策、规范键名以及是否绕过防连发保护窗。
// 拒绝 KeyExtended 多字符文本（如 Text="enter"）与长按连发（IsRepeat=true）；
// 仅显式拒绝键（Esc/d/n）绕过防连发保护窗，Enter 与 y/s/a 一律受保护窗约束。
func (a *approvalState) decisionForKey(k tea.Key) (decision permission.GrantDecision, keyID string, bypassGuard bool, ok bool) {
	if k.IsRepeat {
		return "", "", false, false
	}
	if k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "" {
		return permission.OutcomeDeny, "esc", true, true
	}
	if k.Code == tea.KeyEnter && k.Mod == 0 && k.Text == "" {
		if a.Selected >= 0 && a.Selected < len(a.Choices) && a.Choices[a.Selected].Enabled {
			return a.Choices[a.Selected].Decision, "enter", false, true
		}
		return permission.OutcomeDeny, "enter", false, true
	}

	if k.Code == tea.KeyExtended || (k.Mod != 0 && k.Mod != tea.ModShift) {
		return "", "", false, false
	}
	r, valid := singleKeyRune(k)
	if !valid {
		return "", "", false, false
	}
	switch unicode.ToLower(r) {
	case 'n':
		return permission.OutcomeDeny, "n", true, true
	case 'd':
		return permission.OutcomeDeny, "d", true, true
	case 'y':
		return permission.OutcomeAllowOnce, "y", false, true
	case 's':
		if a.CanSession {
			return permission.OutcomeAllowSession, "s", false, true
		}
		return "", "", false, false
	case 'a':
		if a.CanAlways {
			return permission.OutcomeAllowAlways, "a", false, true
		}
		return "", "", false, false
	default:
		return "", "", false, false
	}
}

// singleKeyRune 提取严格单字符按键；若 Text 含多字符或与 Code 不符则拒绝。
func singleKeyRune(k tea.Key) (rune, bool) {
	if k.Text != "" {
		if utf8.RuneCountInString(k.Text) != 1 {
			return 0, false
		}
		r, _ := utf8.DecodeRuneInString(k.Text)
		if k.Code != 0 && unicode.ToLower(k.Code) != unicode.ToLower(r) {
			return 0, false
		}
		return r, true
	}
	if k.Code > 0 && k.Code < utf8.MaxRune {
		return k.Code, true
	}
	return 0, false
}

// resolve 仅在归属目标完全一致且尚未落槌时发送决策，防重复/串台发送。
func (a *approvalState) resolve(target ApprovalTarget, decision permission.GrantDecision) bool {
	if a == nil || a.Resolved || a.Target != target {
		return false
	}
	a.Resolved = true
	if a.Reply != nil {
		select {
		case a.Reply <- permission.AskResponse{Decision: decision}:
		default:
		}
	}
	return true
}

func gateIdentity(gateID string, gate *permission.Gate) string {
	if gateID != "" {
		return gateID
	}
	if gate != nil {
		return fmt.Sprintf("gate:%p", gate)
	}
	return "gate:none"
}

func (m *Model) handleApprovalKey(k tea.Key) tea.Cmd {
	ap := m.approval
	if ap == nil {
		m.focus = focusInput
		return nil
	}
	if k.IsRepeat {
		return nil
	}
	switch {
	case k.Code == tea.KeyLeft && k.Mod == 0 && k.Text == "",
		k.Code == tea.KeyTab && k.Mod == tea.ModShift && k.Text == "":
		ap.move(-1)
		return nil
	case k.Code == tea.KeyRight && k.Mod == 0 && k.Text == "",
		k.Code == tea.KeyTab && k.Mod == 0 && k.Text == "":
		ap.move(1)
		return nil
	}
	if decision, keyID, bypass, ok := ap.decisionForKey(k); ok {
		if !m.approvalGuard.allow(keyID, bypass, m.nowTime()) {
			return nil
		}
		m.resolveApproval(ap.Target, decision)
	}
	return nil
}

// resolveApproval 按归属目标校验后落槌；如还有排队的并发问询则顺序切至下一条，
// 全部审批结束后原样恢复最初冻结的草稿。
func (m *Model) resolveApproval(target ApprovalTarget, decision permission.GrantDecision) bool {
	if m.approval == nil || !m.approval.resolve(target, decision) {
		return false
	}
	draft := m.approval.FrozenDraft
	if len(m.pendingPrompts) > 0 {
		next := m.pendingPrompts[0]
		m.pendingPrompts = m.pendingPrompts[1:]
		next.FrozenDraft = draft
		next.rebuildChoices(m.msg)
		m.approval = next
		m.approvalGuard.markShown(m.nowTime())
		m.focus = focusApproval
		return true
	}
	m.approval = nil
	m.approvalGuard.clearShown()
	m.focus = focusInput
	m.input.SetValue(draft)
	m.input.MoveToEnd()
	m.input.Focus()
	return true
}

// denyAllApprovals 在取消、结束或退出时拒绝当前及全部排队审批，并恢复冻结草稿，
// 确保没有任何并发 PromptFunc 协程被永久挂起。
func (m *Model) denyAllApprovals() {
	if m.approval == nil && len(m.pendingPrompts) == 0 {
		return
	}
	draft := ""
	hasDraft := false
	if m.approval != nil {
		draft = m.approval.FrozenDraft
		hasDraft = true
		m.approval.resolve(m.approval.Target, permission.OutcomeDeny)
		m.approval = nil
	}
	for _, queued := range m.pendingPrompts {
		queued.resolve(queued.Target, permission.OutcomeDeny)
	}
	m.pendingPrompts = nil
	m.approvalGuard.clearShown()
	m.focus = focusInput
	if hasDraft {
		m.input.SetValue(draft)
		m.input.MoveToEnd()
		m.input.Focus()
	}
}
