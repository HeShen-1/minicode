// Package config 集中所有可调参数:常量、模型解析、secret.env 兜底、system prompt。
// 改参数只进这个文件(解耦原则,同 Python 版)。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	MaxTurns              = 20    // agent loop 硬上限,防失控烧 token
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
	if i := strings.Index(m, "["); i >= 0 {
		m = m[:i]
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

// SystemPrompt 五段骨架:身份 / 环境事实 / 工具策略 / 输出风格 / 约束。
// 想改 agent 行为,第一杠杆是这里,不是改代码。
func SystemPrompt(profile string) string {
	identity := "你是 mini-agent,运行在用户终端里的编程助手。"
	environment := fmt.Sprintf(
		"工作目录: %s(读写只限此目录)\n操作系统: Linux;Python 命令是 python3(本机没有 python)\n今天: %s",
		BaseDir(), time.Now().Format("2006-01-02"))
	toolPolicy := "工具使用策略:\n" +
		"- 先读再改:修改任何文件前,先 read_file 确认现状;write_file 是整文件覆盖,写入前想清楚完整内容\n" +
		"- run_command 每条都需要用户按 y 确认,可能被拒\n" +
		"- 被拒或报错:换思路或问用户,不要原样重试"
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
