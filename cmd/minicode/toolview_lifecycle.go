// toolview_lifecycle.go — 工具行的生命周期(#65):同一行准确表达
// 「等你确认 → 获批后执行 → 完成 / 失败 / 未执行」。
//
// agent 在工具真正执行前就落下运行行;而 run_command 的执行里包含权限问询,
// 模态弹出来的那几秒,工具行却写着「运行中…」(issue #65 的第二个问题)。
// 这里让权限问询把当前工具行切到「等待确认」,落槌后切回「执行中」;拒绝的
// 那一次收口成「未执行」(不是执行失败,也没有耗时)。耗时只算真正执行的
// 时间,等人做决定的那段不计入。
//
// 权限边界不动:问询、判定、会话授权、持久化全在 Gate 里,这里只读它的
// 结果来画。
package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

// permissionObserver 权限问询的生命周期观察口(#65),由 replChrome 实现:
// 问询端(askDecision)在挂起与落槌时各调一次,工具行据此换状态。
type permissionObserver interface {
	PermissionAsked(req permission.Request)
	PermissionResolved(allow bool)
}

// PermissionAsked 工具停在权限问询上:当前运行行改画成「等待确认」。
// 只认当前正在跑的那一次工具。子代理(task)里冒泡上来的问询也算:那一刻
// task 同样卡在等人确认,写「运行中」与模态自相矛盾。
func (tv *toolView) PermissionAsked(req permission.Request) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	cur := tv.cur
	if cur == nil || cur.Duration != 0 || cur.Awaiting || !cur.waitsOn(req) {
		return
	}
	cur.Awaiting, cur.waitStart, cur.awaitTool = true, time.Now(), req.Tool
	tv.redrawLocked(cur)
}

// waitsOn 这次问询是否卡住了当前工具:就是它自己的权限,或者它是 task、
// 问询来自它派生的子代理。调用方持 tv.mu。
func (t *liveTool) waitsOn(req permission.Request) bool {
	return t.Name == req.Tool || t.Name == "task"
}

// PermissionResolved 落槌(或被 Esc/Ctrl-C 打断按拒绝):批准 → 回到「执行中」,
// 这才真的开始跑;拒绝 → 记为未执行,随后 Finish 收口成未执行行。子代理里的
// 命令被拒不等于 task 被拒——task 照常跑完并回报,那一行不留未执行态。
func (tv *toolView) PermissionResolved(allow bool) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	cur := tv.cur
	if cur == nil || !cur.Awaiting {
		return
	}
	cur.Awaiting = false
	cur.waited += time.Since(cur.waitStart)
	if !allow && cur.awaitTool == cur.Name {
		cur.Denied = true
	}
	tv.redrawLocked(cur)
}

// redrawLocked 把工具行的当前状态画进它所在的 transcript。调用方持 tv.mu。
//
// 固定布局不在(改窗缩到 line-mode,transcript 已被摘掉)时只改状态、不画:
// 画不了,也不该解引用空指针;布局回来时由 SetTranscript 按最新状态补画。
// 在的时候经 transcript 的有锁入口进入——transcript 有自己的锁(写行、改窗
// 重排都在用),这里不能调要求持 transcript.mu 的 *Locked 版本。锁序恒为
// tv.mu → transcript.mu,与 Start / Finish / StreamAt 相同;transcript 从不
// 回调 toolView,没有反向路径。
func (tv *toolView) redrawLocked(cur *liveTool) {
	if !tv.enabledLocked() {
		return
	}
	tv.trans.updateBlock(cur.id, toolcard.Title(cardConfig(), cur.State), tv.termWidth())
}

// commandFailed #65:run_command 的非零退出码在工具层不是错误(结果照常回传
// 模型),但工具行必须显示失败态——「✔ … → exit 3」读起来像成功。
// preview 是工具输出(截到 60 字),形如 "[exit 3]\n…"。
func commandFailed(name, preview string) bool {
	if name != "run_command" {
		return false
	}
	code, ok := strings.CutPrefix(preview, "[exit ")
	if !ok {
		return false
	}
	code, _, _ = strings.Cut(code, "]")
	n, err := strconv.Atoi(strings.TrimSpace(code))
	return err == nil && n != 0
}

// isDenial #65:工具根本没跑——人工拒绝,或权限规则直接拒绝(工具层的固定文案)。
func isDenial(preview string) bool {
	for _, prefix := range []string{"用户拒绝", "错误: 权限拒绝", "错误: MCP 工具未获批准", "错误: MCP 工具被权限拒绝"} {
		if strings.HasPrefix(preview, prefix) {
			return true
		}
	}
	return false
}
