// tasks_view.go — #48 后台任务面板与退出确认。
// 复用 viewer.go 的全屏进出与 overlay 路由;任务数据来自 tools.BackgroundJobs。
package main

import (
	"fmt"
	"io"
	"time"

	"github.com/HeShen-1/minicode/internal/tools"
)

// taskLines 渲染 /tasks 面板行:命令、运行时长、状态、输出尾部 5 行(#48)。
func taskLines(jobs *tools.BackgroundJobs, sel int, msg string) []string {
	infos := jobs.List()
	lines := []string{
		fmt.Sprintf("  后台任务 %d 个   ↑↓ 选择 · k 杀选中 · r 刷新 · q 退出", len(infos)),
		"",
	}
	if msg != "" {
		lines = append(lines, "  ! "+msg, "")
	}
	if len(infos) == 0 {
		return append(lines, "  （无后台任务）")
	}
	for i, j := range infos {
		mark := "  "
		if i == sel {
			mark = "▸ "
		}
		state := "运行中"
		if j.Done {
			state = fmt.Sprintf("完成 exit %d", j.ExitCode)
		}
		lines = append(lines, fmt.Sprintf("%s#%d  %-14s  %-10s  %s",
			mark, j.ID, state, j.Elapsed.Truncate(100*time.Millisecond).String(), j.Command))
		for _, tail := range j.Tail {
			lines = append(lines, "      │ "+tail)
		}
		lines = append(lines, "")
	}
	return lines
}

// runTasksViewer 全屏后台任务面板(#48):↑↓ 选,k 杀选中,r 刷新,q/Esc/⏎ 退出。
func runTasksViewer(s *screen, src *lineSource, jobs *tools.BackgroundJobs) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	sel, msg := 0, ""
	draw := func() {
		s.BeginFrame()
		defer s.EndFrame()
		w, h := src.Width(), src.Height()
		tabs := []viewTab{{Name: "后台任务", Lines: taskLines(jobs, sel, msg)}}
		fmt.Fprint(out, viewerFrame(renderViewer(tabs, 0, 0, w, h)))
	}
	draw()
	for ev := range events {
		switch ev.Kind {
		case evUp:
			if sel > 0 {
				sel--
				draw()
			}
		case evDown:
			if sel < len(jobs.List())-1 {
				sel++
				draw()
			}
		case evEcho:
			switch ev.Text {
			case "k", "K":
				infos := jobs.List()
				if sel >= 0 && sel < len(infos) {
					if err := jobs.Kill(infos[sel].ID); err != nil {
						msg = err.Error()
					} else {
						msg = fmt.Sprintf("已向 #%d 发信号", infos[sel].ID)
					}
				}
				draw()
			case "r", "R":
				msg = ""
				draw()
			case "q", "Q":
				return
			}
		case evEsc, evEOF, evCtrlC, evLine:
			return
		}
	}
}

// listTasks 非 TTY 的文本退化路径(#48):纯输出,零 TTY 假设。
func listTasks(out io.Writer, jobs *tools.BackgroundJobs) {
	infos := jobs.List()
	if len(infos) == 0 {
		fmt.Fprintln(out, "无后台任务。")
		return
	}
	for _, j := range infos {
		state := "运行中"
		if j.Done {
			state = fmt.Sprintf("完成 exit %d", j.ExitCode)
		}
		fmt.Fprintf(out, "#%d  %s  %s  %s\n", j.ID, state, j.Elapsed.Truncate(time.Second), j.Command)
		for _, tail := range j.Tail {
			fmt.Fprintf(out, "    │ %s\n", tail)
		}
	}
}

// confirmExitTasks 退出时活后台任务确认(#48):y = 杀掉退出,n/Esc = 孤儿化。
// 非 TTY / 无屏时保守返回 false(不杀,交给孤儿化路径),保证零 TTY 假设。
func confirmExitTasks(s *screen, src *lineSource, jobs *tools.BackgroundJobs) bool {
	live := jobs.LiveTasks()
	if len(live) == 0 {
		return true
	}
	if s == nil || src == nil || !src.IsTTY() {
		return false
	}
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	ids := make([]int, 0, len(live))
	for _, t := range live {
		ids = append(ids, t.ID)
	}
	lines := []string{
		"",
		fmt.Sprintf("  还有 %d 个后台任务在运行（%v）。", len(live), ids),
		"",
		"  y = 杀掉全部并退出    n / Esc = 孤儿化后退出（进程继续跑）",
		"",
	}
	draw := func() {
		s.BeginFrame()
		defer s.EndFrame()
		w, h := src.Width(), src.Height()
		fmt.Fprint(out, viewerFrame(renderViewer([]viewTab{{Name: "退出确认", Lines: lines}}, 0, 0, w, h)))
	}
	draw()
	for ev := range events {
		switch ev.Kind {
		case evEcho:
			switch ev.Text {
			case "y", "Y":
				return true
			case "n", "N":
				return false
			}
		case evEsc, evEOF, evCtrlC, evLine:
			return false // 保守:Esc/⏎ 都当孤儿化,绝不误杀
		}
	}
	return false
}
