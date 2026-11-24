// bgnotify.go — 后台任务完成即注入回合(#65)。
//
// 动机:此前命令超时转后台后,agent 答完本轮就交还输入,后台进程再退出也
// 没人知道——agent 只能在用户下次发消息时被动查 task_output(用户亲历:
// make eval 转后台跑完,agent 还在「等一会儿再报结果」)。
//
// 机制:commandHooks.Finished(TTY 路径才有)把完成的任务号投进通道;
// REPL 两个 select(空闲等输入 / 回合进行中)各加一个分支消费:
//   - 空闲:把注入消息作为下一问提交(与消息队列 pending 同一出口);
//   - 回合进行中:取消当前模型调用,回合收口后同样作为下一问提交——
//     模型拿到的是完整的新结果,而不是凭旧记忆猜。
//
// 非 TTY(评测/管道)hooks == nil,通道根本不建,输出逐字节不变。
// 配置口 [agent].background_notify(缺省 true;false = 只在界面标记完成)。
package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/tools"
)

// bgNotifyMsg 把后台任务结果包成一条 user 消息:标注系统注入,附完整输出,
// 让模型知道这不是用户说的话,而是世界的新状态。
func bgNotifyMsg(id int, out string) string {
	return fmt.Sprintf("[系统注入] 后台任务 #%d 已完成,输出如下:\n%s\n\n请根据以上结果继续(无需用户确认)。", id, out)
}

// bgNotifier 持后台任务表与注入通道。通道容量 1:同一时刻只排一个注入,
// 多个任务先后完成时取最新;更早的结果模型可用 list_background_tasks 查。
type bgNotifier struct {
	runner *tools.CommandRunner
	done   chan int
}

// newBgNotifier 造注入器;enabled=false(非 TTY 或配置关闭)返回 nil,
// 调用方据此把两个 select 分支置 nil(channel nil 永远阻塞)。
func newBgNotifier(r *tools.CommandRunner, enabled bool) *bgNotifier {
	if r == nil || !enabled {
		return nil
	}
	return &bgNotifier{runner: r, done: make(chan int, 1)}
}

// push 在后台任务完成时投一个任务号(非阻塞:已有待处理的就丢弃后到的)。
func (n *bgNotifier) push(id int) {
	if n == nil {
		return
	}
	select {
	case n.done <- id:
	default:
	}
}

// take 取一个待注入的任务号并组装注入消息;没有返回 ok=false。
func (n *bgNotifier) take() (string, bool) {
	if n == nil {
		return "", false
	}
	select {
	case id := <-n.done:
		out, ok := n.runner.Background().Output(id)
		if !ok {
			return "", false
		}
		return bgNotifyMsg(id, out), true
	default:
		return "", false
	}
}

// C 返回注入信号通道(供 REPL select;nil 接收器返回 nil 通道)。
func (n *bgNotifier) C() <-chan int {
	if n == nil {
		return nil
	}
	return n.done
}
