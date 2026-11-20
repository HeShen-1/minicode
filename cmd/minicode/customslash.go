// customslash.go — 项目自定义斜杠命令(#55)的加载与运行时表。
// 每问前 lazy 重读 .minicode/commands/:增删命令下一问生效,不用手动刷新。
package main

import (
	"fmt"
	"strings"
	"sync"

	"github.com/HeShen-1/minicode/internal/config"
)

var (
	customSlashMu   sync.RWMutex
	customSlashCmds []slashCmd
	customCmdDefs   []config.CustomCommand
)

// builtinCommandNames 内置命令名集合(不含斜杠),给 config 做冲突校验。
func builtinCommandNames() map[string]bool {
	out := map[string]bool{}
	for _, c := range builtinSlashCommandList() {
		out[strings.TrimPrefix(c.Name, "/")] = true
	}
	return out
}

// reloadCustomCommands 重读项目命令目录并原子替换运行时表。
// 校验失败不改动旧表(启动期直接报错;运行期保留上一版好表并提示一次)。
func reloadCustomCommands(base string) error {
	defs, err := config.LoadCustomCommands(base, builtinCommandNames())
	if err != nil {
		return err
	}
	cmds := make([]slashCmd, 0, len(defs))
	for _, d := range defs {
		cmds = append(cmds, slashCmd{
			Name:  "/" + d.Name,
			Desc:  "[项目] " + d.Desc,
			Short: d.Desc,
		})
	}
	customSlashMu.Lock()
	customSlashCmds, customCmdDefs = cmds, defs
	customSlashMu.Unlock()
	return nil
}

// clearCustomCommands 测试隔离用:清空运行时项目命令表。
func clearCustomCommands() {
	customSlashMu.Lock()
	customSlashCmds, customCmdDefs = nil, nil
	customSlashMu.Unlock()
}

// findCustomCommand 按命令名(不含斜杠)查模板定义。
func findCustomCommand(name string) (config.CustomCommand, bool) {
	customSlashMu.RLock()
	defer customSlashMu.RUnlock()
	for _, d := range customCmdDefs {
		if d.Name == name {
			return d, true
		}
	}
	return config.CustomCommand{}, false
}

// customCommandPrompt 展开 /<name> <参数> 的提示词;不是项目命令返回 ok=false。
func customCommandPrompt(q string) (string, bool) {
	name, arg, _ := strings.Cut(strings.TrimPrefix(q, "/"), " ")
	d, ok := findCustomCommand(strings.TrimSpace(name))
	if !ok {
		return "", false
	}
	prompt := config.ExpandCommand(d.Template, strings.TrimSpace(arg))
	if prompt == "" {
		return "", false
	}
	return fmt.Sprintf("[项目命令 /%s]\n%s", d.Name, prompt), true
}
