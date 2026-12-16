package permission

// GrantScope 是「总是允许」(a) 在一条请求上的生效范围。
//
// 权限模态在用户落槌之前就把范围说清(#65):同一次 a,在 default 档只在本
// 会话免问、在 work 档会写进项目配置、撞上危险黑名单则只放行这一次——用户
// 得知道自己在批什么。本文件只是把 旧问询端的规则读出来给人看,不参与
// 任何判定,决策路径一个字节都不变。
type GrantScope string

const (
	// GrantOnce 只放行这一次,不落任何授权(危险黑名单恒问)。
	GrantOnce GrantScope = "once"
	// GrantSession 本会话内相同调用免问,不写配置。
	GrantSession GrantScope = "session"
	// GrantConfig 命令规则写进项目配置的 allow_commands,之后一直生效。
	GrantConfig GrantScope = "config"
)

// GrantScopeOf 是旧问询端 a 的真实范围。V2 由 PromptRequest.CanRemember 指示。
func GrantScopeOf(mode Mode, req Request) GrantScope {
	if req.Action == ActionNetwork {
		return GrantOnce
	}
	if req.Action != ActionExecute {
		return GrantSession
	}
	if !canRemember(req) {
		return GrantOnce
	}
	if mode == ModeDefault {
		return GrantSession
	}
	return GrantConfig
}
