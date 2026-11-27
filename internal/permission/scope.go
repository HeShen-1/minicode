package permission

// GrantScope 是「总是允许」(a) 在一条请求上的生效范围。
//
// 权限模态在用户落槌之前就把范围说清(#65):同一次 a,在 default 档只在本
// 会话免问、在 work 档会写进项目配置、撞上危险黑名单则只放行这一次——用户
// 得知道自己在批什么。本文件只是把 Gate.grant 的既有规则读出来给人看,不参与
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

// GrantScopeOf 推导「总是允许」在这条请求、这个档位下的生效范围,口径与
// Gate.grant 逐条对应:
//
//   - 命令撞危险黑名单:任何档位都恒问,人工放行不产生任何授权;
//   - default 档(任何动作)不持久化:只落会话授权;
//   - 其余命令在 default 以外的档位:只要有一段能写成规则(非重定向、不在
//     黑名单)就会持久化,否则只落会话授权;
//   - 文件批准永远只在本会话。
func GrantScopeOf(mode Mode, req Request) GrantScope {
	if req.Action != ActionExecute {
		return GrantSession // 文件批准、未知动作:只在本会话
	}
	segs, _ := Split(req.Command)
	if _, hit := blacklistHit(req.Command, segs); hit {
		return GrantOnce // 恒问先于档位:default 档下也不会落会话授权
	}
	if mode == ModeDefault {
		return GrantSession
	}
	for _, seg := range segs {
		if seg.Redirect {
			continue
		}
		if _, hit := matchBlacklist(seg.Text); hit {
			continue
		}
		return GrantConfig
	}
	return GrantSession
}
