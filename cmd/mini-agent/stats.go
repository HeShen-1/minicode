// stats 子命令(#27):当前项目最近 N 天的使用量聚合,只读、零新增存储。
// 数据层在 internal/sessions(逐文件重放事件流),这里只做窗口校验、
// 警告转发与渲染:总览/按天/Top 三段,摘要截断走 displaySummary(#26 同款)。
package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/HeShen-1/mini-agent/internal/config"
	"github.com/HeShen-1/mini-agent/internal/sessions"
)

// runStats stats 子命令入口:真目录/真时间在这里注入,statsReport 可整体测试。
func runStats(out io.Writer, days int) error {
	return statsReport(out, os.Stderr, sessions.Dir(), config.BaseDir(), time.Now(), days)
}

// statsReport stats 报表缝:root/cwd/now 可注入,cmd 测试可以钉死行为。
// 聚合纯函数在 sessions.Aggregate,这层只做三件事:--days 校验、坏文件警告
// 转 stderr、把 Stats 渲染成三段文本。
func statsReport(out, errOut io.Writer, root, cwd string, now time.Time, days int) error {
	if days < 1 {
		return fmt.Errorf("--days 必须是正整数, 得到 %d", days)
	}
	recs, warns, err := sessions.CollectUsage(root, cwd)
	if err != nil {
		return err
	}
	for _, w := range warns {
		fmt.Fprintln(errOut, w)
	}
	if len(recs) == 0 {
		fmt.Fprintln(out, "本项目还没有历史会话(正常聊一场就有了)。")
		return nil
	}
	st := sessions.Aggregate(recs, now, days)
	if st.Sessions == 0 {
		fmt.Fprintf(out, "最近 %d 天没有会话(历史共 %d 场,可用 --days 放宽窗口)。\n", days, len(recs))
		return nil
	}
	fmt.Fprintf(out, "会话 %d 场,in %d / out %d tokens\n", st.Sessions, st.Input, st.Output)
	fmt.Fprintf(out, "时间范围:%s → %s\n",
		st.Earliest.Format("2006-01-02 15:04:05"), st.Latest.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(out, "\n按天(最近 %d 天,新 → 旧):\n", days)
	for _, d := range st.Days {
		fmt.Fprintf(out, "  %s  %d 场  in %d  out %d\n", d.Date.Format("2006-01-02"), d.Sessions, d.Input, d.Output)
	}
	fmt.Fprintf(out, "\nTop 5 会话(按 in+out 降序):\n")
	for _, s := range st.Top {
		fmt.Fprintf(out, "  %s  %s  in %d  out %d\n",
			s.StartedAt.Format("2006-01-02 15:04:05"), displaySummary(s.Summary), s.Input, s.Output)
	}
	return nil
}
