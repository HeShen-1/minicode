// initcmd.go — /init:项目根没有指令文件时,一次 agent 调用扫描项目生成 AGENTS.md 模板(#54)。
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/minicode/internal/llm"
)

// initTemplateSystem 只让模型产出文件内容,不产出解释/寒暄/围栏(围栏再兜底剥一次)。
const initTemplateSystem = "你是 minicode,为项目生成 AGENTS.md 模板。" +
	"输出必须是纯粹的文件正文:用中文,给出「项目概览 / 如何构建与测试 / 代码约定 / 安全边界」四节," +
	"只写扫描结果里看得到的事实,不确定的写成待补充占位,不要编造。" +
	"不要输出任何解释、前后缀或 markdown 代码围栏。"

// runInit 扫描项目 → 一次模型调用 → 写 AGENTS.md。
// 一次调用即完成(不进 agent loop):上下文就是扫描摘要,没有工具往返,
// 不产生权限问询,也不污染当前会话事件流。
func runInit(model llm.LanguageModel, base string) string {
	// 已有任意指令文件 → 拒绝覆盖(#54 验收)。
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "MINICODE.md"} {
		if _, err := os.Stat(filepath.Join(base, name)); err == nil {
			return fmt.Sprintf("项目根已存在 %s,拒绝覆盖;请手工编辑或先移走它。", name)
		}
	}
	scan := scanForInit(base)
	prompt := "下面是项目扫描摘要(只读):\n\n" + scan +
		"\n\n请据此生成 AGENTS.md 正文,只输出文件内容。"
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: prompt}}}}
	res, err := model.Generate(context.Background(), initTemplateSystem, nil, msgs, nil)
	if err != nil {
		return "生成模板失败: " + err.Error()
	}
	text := stripCodeFence(strings.TrimSpace(res.Text))
	if text == "" {
		return "模型没有返回模板内容,未写入文件。"
	}
	path := filepath.Join(base, "AGENTS.md")
	if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
		return "写入 AGENTS.md 失败: " + err.Error()
	}
	return fmt.Sprintf("已生成 %s(%d 字符);下一问起自动注入 system prompt。", path, len([]rune(text)))
}

// scanForInit 有界地扫项目顶层:目录清单 + 关键文件片段。
// 跳过 .git / secret.env / 二进制 / 构建产物——扫描摘要绝不带入密钥(#54 文档警示)。
func scanForInit(base string) string {
	var b strings.Builder
	ents, err := os.ReadDir(base)
	if err == nil {
		b.WriteString("顶层条目:\n")
		n := 0
		for _, e := range ents {
			name := e.Name()
			if name == ".git" || name == "secret.env" || strings.HasPrefix(name, ".") && name != ".minicode.toml" {
				continue
			}
			if e.IsDir() {
				fmt.Fprintf(&b, "  %s/\n", name)
			} else {
				fmt.Fprintf(&b, "  %s\n", name)
			}
			n++
			if n >= 80 {
				b.WriteString("  …(已截断)\n")
				break
			}
		}
	}
	for _, name := range []string{"go.mod", "README.md", ".minicode.toml", ".mini-agent.toml"} {
		data, err := os.ReadFile(filepath.Join(base, name))
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		if len(lines) > 40 {
			lines = lines[:40]
		}
		fmt.Fprintf(&b, "\n--- %s ---\n%s\n", name, strings.Join(lines, "\n"))
	}
	return b.String()
}

// stripCodeFence 剥掉模型偶尔套上的 ```markdown … ``` 围栏,只留正文。
func stripCodeFence(text string) string {
	if !strings.HasPrefix(text, "```") {
		return text
	}
	text = strings.TrimPrefix(text, "```")
	if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		text = text[nl+1:]
	}
	if i := strings.LastIndex(text, "```"); i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}
