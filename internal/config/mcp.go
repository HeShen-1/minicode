// mcp.go — [mcp] 段配置(#57):一个 [mcp.<name>] 一个 stdio server,
// [mcp].allow 是整 server 免问的白名单(配置即信任)。无配置零开销。
package config

import (
	"fmt"
	"sort"
	"strings"
)

// MCPServer 一个 stdio MCP server 的启动与调用参数。
type MCPServer struct {
	Name      string
	Command   string
	Args      []string
	Env       map[string]string // 字面值(非密钥用途);密钥走 EnvVars 间接
	EnvVars   map[string]string // KEY → 环境变量名,spawn 期解析(#59)
	TimeoutMS int
}

// MCPConfig 全部 MCP 配置(allow + 各 server)。
type MCPConfig struct {
	Allow   []string
	Servers map[string]MCPServer
}

// DefaultMCPTimeoutMS server 无响应时的默认超时(#57)。
const DefaultMCPTimeoutMS = 30000

// LoadMCP 严格解析 [mcp]:未知字段 / 非法类型 / 缺 command 点名报错。
func LoadMCP() (MCPConfig, error) {
	fc, err := loadFile()
	if err != nil {
		return MCPConfig{}, err
	}
	return parseMCP(fc.MCP)
}

func parseMCP(rawConfig map[string]any) (MCPConfig, error) {
	out := MCPConfig{Servers: map[string]MCPServer{}}
	if len(rawConfig) == 0 {
		return out, nil
	}
	if raw, ok := rawConfig["allow"]; ok {
		list, ok := raw.([]any)
		if !ok {
			return MCPConfig{}, fmt.Errorf("[mcp].allow 必须是字符串数组")
		}
		for i, v := range list {
			s, ok := v.(string)
			if !ok {
				// 仅输出索引与类型，避免把含凭据的非法表/值原样回显到错误日志。
				return MCPConfig{}, fmt.Errorf("[mcp].allow[%d] 必须是字符串 (got %T)", i, v)
			}
			if strings.TrimSpace(s) == "" {
				return MCPConfig{}, fmt.Errorf("[mcp].allow[%d] 不能为空字符串", i)
			}
			out.Allow = append(out.Allow, strings.TrimSpace(s))
		}
	}
	names := make([]string, 0, len(rawConfig))
	for name := range rawConfig {
		if name != "allow" {
			names = append(names, name)
		}
	}
	sort.Strings(names) // 稳定报错
	for _, name := range names {
		raw, ok := rawConfig[name].(map[string]any)
		if !ok {
			return MCPConfig{}, fmt.Errorf("[mcp.%s] 必须是表(command/args/env/timeout_ms)", name)
		}
		srv := MCPServer{Name: name, Env: map[string]string{}, TimeoutMS: DefaultMCPTimeoutMS}
		for key, val := range raw {
			switch key {
			case "command":
				s, ok := val.(string)
				if !ok || strings.TrimSpace(s) == "" {
					return MCPConfig{}, fmt.Errorf("[mcp.%s].command 必须是非空字符串", name)
				}
				srv.Command = strings.TrimSpace(s)
			case "args":
				list, ok := val.([]any)
				if !ok {
					return MCPConfig{}, fmt.Errorf("[mcp.%s].args 必须是字符串数组", name)
				}
				for i, v := range list {
					s, ok := v.(string)
					if !ok {
						// 仅输出索引与类型，避免非法元素携带的敏感值泄漏到 stderr。
						return MCPConfig{}, fmt.Errorf("[mcp.%s].args[%d] 必须是字符串 (got %T)", name, i, v)
					}
					srv.Args = append(srv.Args, s)
				}
			case "env":
				m, ok := val.(map[string]any)
				if !ok {
					return MCPConfig{}, fmt.Errorf("[mcp.%s].env 必须是表", name)
				}
				for k, v := range m {
					s, ok := v.(string)
					if !ok {
						return MCPConfig{}, fmt.Errorf("[mcp.%s].env.%s 必须是字符串", name, k)
					}
					srv.Env[k] = s
				}
			case "env_vars":
				// #59:间接引用——KEY → 环境变量名,值 spawn 期从环境读,密钥
				// 永不落配置文件(与 provider 的 api_key_env 同一模式)。
				m, ok := val.(map[string]any)
				if !ok {
					return MCPConfig{}, fmt.Errorf("[mcp.%s].env_vars 必须是表(KEY → 环境变量名)", name)
				}
				srv.EnvVars = map[string]string{}
				for k, v := range m {
					s, ok := v.(string)
					if !ok || strings.TrimSpace(s) == "" {
						return MCPConfig{}, fmt.Errorf("[mcp.%s].env_vars.%s 必须是非空字符串(环境变量名)", name, k)
					}
					srv.EnvVars[k] = strings.TrimSpace(s)
				}
			case "timeout_ms":
				n, ok := toInt(val)
				if !ok || n < 1000 {
					return MCPConfig{}, fmt.Errorf("[mcp.%s].timeout_ms 必须是 ≥1000 的整数", name)
				}
				srv.TimeoutMS = n
			default:
				return MCPConfig{}, fmt.Errorf("[mcp.%s]: 未知字段 %q(合法: command|args|env|env_vars|timeout_ms)", name, key)
			}
		}
		// 两张表都解析完成后再比较,避免依赖配置 map 的遍历顺序。
		for k := range srv.EnvVars {
			if _, clash := srv.Env[k]; clash {
				return MCPConfig{}, fmt.Errorf("[mcp.%s]: KEY %q 在 env 与 env_vars 里重复(以哪边为准无法判定)", name, k)
			}
		}
		if srv.Command == "" {
			return MCPConfig{}, fmt.Errorf("[mcp.%s] 缺 command 字段", name)
		}
		out.Servers[name] = srv
	}
	return out, nil
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int64:
		return int(n), true
	case int:
		return n, true
	case float64:
		if n != float64(int64(n)) {
			return 0, false // 非整浮点:走失败路径点名报错,不静默截断(评审 nit)
		}
		return int(n), true
	default:
		return 0, false
	}
}
