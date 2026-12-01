// Package toolcard 是工具卡组件(#88,规格 #87;组件约定见 ADR-0001)。
//
// 工具卡是一次工具调用在对话流里的展示单元:一行标题,加可展开的明细。
// 组件只负责「算行」——给定环境输入(Config)与一次工具调用的展示事实
// (State),产出标题行(等待确认 / 未执行 / 运行中 / 完成行,有明细时带展开
// 箭头)与明细;不持状态、不读全局、不做 IO、不加锁,也不知道谁把自己画上屏。
// 块 ID 寻址、transcript 推送、文件快照,以及「是否拒绝」「命令是否失败」的
// 判定(它们决定的是状态而非渲染)都留在宿主(cmd/minicode 的 toolView)。
//
// 纯搬自宿主的 renderLocked / hasDetailsLocked / detailsLocked,行为逐字节
// 不变;之后的卡片化功能(命令尾盒 / 行内 diff / 探索归组)直接长在这里,
// 不再往宿主的超长文件里叠。
package toolcard

import (
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
)

// Config 环境输入:当前主题与 OSC 8 链接开关 / 基路径。宿主每次调用时把
// 遗留的包级全局快照成它(ADR-0001 的迁移期做法),组件自己不碰全局。
type Config struct {
	Theme    theme.Theme
	Links    bool
	LinkBase string
}

// State 一次工具调用的展示事实,由宿主持有和改写,组件只读——全仓只有这
// 一份定义。Input 是原始入参 map(绝不预先链接化:宿主的文件快照与 diff
// 复读都依赖原始 path,转义序列进了数据链 diff 全错),链接化只在渲染边界
// 做。Duration == 0 表示运行中(耗时已扣掉等人授权的那段)。
type State struct {
	Name     string
	Input    map[string]any
	Preview  string // 工具输出的短预览(run_command 形如 "[exit N]\n…")
	Output   string // 完整输出,展开明细用
	Awaiting bool   // 停在权限问询上(等人授权,尚未执行)
	Denied   bool   // 未执行(人工拒绝 / 权限规则拒绝)
	IsErr    bool   // 失败态(含未执行):字形与配色按它走
	Duration time.Duration
	Expanded bool // Ctrl-O 展开 / 收起:决定箭头 ▸ / ▾
	Diff     Diff
}

// Diff write/edit 的两侧快照。OldKnown / NewKnown 为 false = 快照超限或读
// 失败,此时绝不能把 "" 当成空文件——否则一次改一行会被渲染成整文件新增
// (#65 复核)。Lines 是宿主在完成时用现有 diff 渲染器预渲染一次的 diff 行
// (过渡安排:渲染器属查看器面,本刀不碰),组件只负责轨道前缀、截断与降级
// 说明;Path 是 diff 的文件路径(按扩展名着色用)。
type Diff struct {
	OldKnown bool
	NewKnown bool
	Old      string // 执行前快照,diff 的左侧
	New      string // 执行后内容,diff 的右侧
	Path     string
	Lines    []string
}
