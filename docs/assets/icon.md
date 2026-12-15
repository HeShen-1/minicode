# minicode 品牌图标：弦月抱日（金日银月）

minicode 的视觉标识采用「终端像素 + 高清艺术矢量」双形态设计，共同表达 **弦月抱日（金日银月）** 主题：

- **高清艺术矢量（对外展示）**：[icon.svg](icon.svg)（`128×128` 独立方徽）与 [minicode.svg](minicode.svg)（`800×164` README 横幅），以倾斜有机银月轻抱 12 道雕刻日晖的暖金圆日。
- **终端像素字形（CLI 渲染）**：4 行 × 8 列纯 Unicode 四分块字符（`U+2580–U+259F`），零 Nerd Font / Emoji 依赖，高度天然对齐 4 行欢迎卡。

## 终端像素字形（4 行 × 8 列）

```text
 ▄█▛▀▘  
▐█  ▟█▙ 
▐█  ▜█▛ 
 ▀█▙▄▖  
```

## 逻辑像素矩阵（16×8）

每 `2×2` 逻辑像素对应 1 个 Unicode 四分块字符（`M` = 银月，`S` = 金日）：

```text
row 0  ....MMMMMMM.....
row 1  ..MMMMM.........
row 2  .MMM.....SSSS...
row 3  .MMM....SSSSSS..
row 4  .MMM....SSSSSS..
row 5  .MMM.....SSSS...
row 6  ..MMMMM.........
row 7  ....MMMMMMM.....
```

## 四套内置主题配色映射

| 主题 | 银月（左弧） | 金日（右圆） | 说明 |
| --- | --- | --- | --- |
| `plain` | 无 SGR | 无 SGR | 纯文本零色，守住非 TTY / 管道逐字节契约 |
| `phosphor` | `#33FF66` | `#FFB000` | 复用 Phosphor 磷光绿（Accent）与琥珀金（Warn） |
| `paperwhite` | `#191917` | `#191917` | 墨色实心单色（需要轻点缀时金日可取 `#B3423A`） |
| `spectrum` | `#E6EEF8` | `#FFD166` | 冷银白月光 + 暖金日核，高反差耐看 |

## Go 常量模板（供后续 TUI 组件按需接入）

```go
// SunMoonIcon 是 4 行 × 8 列终端像素版「弦月抱日」。
// 角色串中 'M' = 银月，'S' = 金日，' ' = 留白。
var SunMoonIcon = []string{
	" ▄█▛▀▘  ",
	"▐█  ▟█▙ ",
	"▐█  ▜█▛ ",
	" ▀█▙▄▖  ",
}

var SunMoonRoles = []string{
	" MMMMM  ",
	"MM  SSS ",
	"MM  SSS ",
	" MMMMM  ",
}
```

## 终端快速预览（24-bit TrueColor）

```sh
printf '\033[38;2;230;238;248m ▄█▛▀▘  \033[0m  minicode\n'
printf '\033[38;2;230;238;248m▐█\033[0m  \033[38;2;255;209;102m▟█▙ \033[0m  glm-5.3 · work\n'
printf '\033[38;2;230;238;248m▐█\033[0m  \033[38;2;255;209;102m▜█▛ \033[0m  ⎇ main · AGENTS.md\n'
printf '\033[38;2;230;238;248m ▀█▙▄▖  \033[0m  ? 键位面板\n'
```
