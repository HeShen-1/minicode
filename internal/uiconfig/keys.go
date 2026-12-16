// keys.go — [keys] 段配置(#56):action = "ctrl+j"。未知 action / 非法键序列 /
// 同键绑两个 action 启动时点名报错,绝不静默吞。
package uiconfig

import (
	"fmt"
	"sort"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/keybind"
)

// LoadKeys 返回 action → 规范键序列(默认 + 覆盖后的完整表)。
// 无 toml / 无 [keys] → 全默认;非法配置 → 点名错误。
func LoadKeys() (map[string]string, error) {
	fc, err := config.LoadLegacyUIConfig()
	if err != nil {
		return nil, err
	}
	effective := keybind.Defaults()
	keys := make([]string, 0, len(fc.Keys))
	for k := range fc.Keys {
		keys = append(keys, k)
	}
	sort.Strings(keys) // 稳定报错顺序
	for _, action := range keys {
		raw := fc.Keys[action]
		if !keybind.HasAction(action) {
			return nil, fmt.Errorf("[keys].%s: 未知 action(合法: %s)", action,
				strings.Join(keybind.LegalActions(), "|"))
		}
		spec, perr := keybind.Parse(raw)
		if perr != nil {
			return nil, fmt.Errorf("[keys].%s: %w", action, perr)
		}
		for _, fixed := range keybind.FixedSpecs {
			if spec == fixed {
				return nil, fmt.Errorf("[keys].%s: 键位 %q 是模态/取消/退出的固定键,不参与配置",
					action, raw)
			}
		}
		effective[action] = spec
	}
	// 同键绑两个 action → 点名冲突(含"覆盖某 action 时撞了另一个默认值")。
	bySpec := map[string]string{}
	for _, action := range keybind.LegalActions() {
		spec := effective[action]
		if other, exists := bySpec[spec]; exists {
			return nil, fmt.Errorf("[keys]: 键位 %q 同时绑定到 %s 与 %s(每个键只能一个 action)",
				spec, other, action)
		}
		bySpec[spec] = action
	}
	return effective, nil
}
