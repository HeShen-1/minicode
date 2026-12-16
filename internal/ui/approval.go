package ui

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
)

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
	// 默认高亮 Once（索引 1），既避免回车误放行 Always，也方便单键或回车确认。
	ap.Selected = 1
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
	for i := 0; i < n; i++ {
		next := (a.Selected + delta + n) % n
		a.Selected = next
		if a.Choices[next].Enabled {
			return
		}
		if delta >= 0 {
			delta = 1
		} else {
			delta = -1
		}
	}
}

func (a *approvalState) decisionForKey(keyStr string) (permission.GrantDecision, bool) {
	switch keyStr {
	case "esc", "n", "N":
		return permission.OutcomeDeny, true
	case "y", "Y":
		return permission.OutcomeAllowOnce, true
	case "s", "S":
		if a.CanSession {
			return permission.OutcomeAllowSession, true
		}
		return "", false
	case "a", "A":
		if a.CanAlways {
			return permission.OutcomeAllowAlways, true
		}
		return "", false
	case "enter":
		if a.Selected >= 0 && a.Selected < len(a.Choices) && a.Choices[a.Selected].Enabled {
			return a.Choices[a.Selected].Decision, true
		}
		return permission.OutcomeDeny, true
	default:
		return "", false
	}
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
