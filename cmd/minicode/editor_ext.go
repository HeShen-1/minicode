// editor_ext.go — Ctrl-G 外部编辑器改写缓冲(#45)。缓冲写入临时文件,
// spawn $EDITOR;成功退出后整块替换为文件内容(含多行),失败/缺 $EDITOR 原样保留。
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// openInputEditor 用 $EDITOR 编辑 original;返回 (新内容, 是否成功)。
// 非零退出视为放弃,原缓冲保留(返回 ok=false)。缺 $EDITOR 只打印路径。
func openInputEditor(original string, w io.Writer) (string, bool) {
	f, err := os.CreateTemp(os.TempDir(), "minicode-input-*.md")
	if err != nil {
		fmt.Fprintf(w, "临时文件创建失败: %v\n", err)
		return "", false
	}
	name := f.Name()
	_, _ = f.WriteString(original)
	_ = f.Close()

	ed := strings.TrimSpace(os.Getenv("EDITOR"))
	if ed == "" {
		fmt.Fprintf(w, "未设 $EDITOR,当前缓冲已写入: %s\n", name)
		return "", false
	}
	cmd := exec.Command(ed, name)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(w, "编辑器 %s 退出异常: %v(原缓冲保留,临时文件 %s)\n", ed, err, name)
		return "", false
	}
	data, err := os.ReadFile(name)
	if err != nil {
		fmt.Fprintf(w, "读回编辑结果失败: %v(原缓冲保留)\n", err)
		return "", false
	}
	return string(data), true
}
