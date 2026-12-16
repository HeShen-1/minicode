// stats 子命令(#27):当前项目最近 N 天的使用量聚合,只读、零新增存储。
// 数据层在 internal/sessions(逐文件重放事件流),这里只做窗口校验、
// 警告转发与纯文本渲染:总览/按天/Top 三段,摘要截断走 displaySummary。
package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/sessions"
)

// runStats stats 子命令入口:真目录/真时间在这里注入,statsReport 可整体测试。
func runStats(out io.Writer, days int) error {
	return statsReport(out, os.Stderr, sessions.Dir(), config.BaseDir(), time.Now(), days)
}

// statsReport stats 报表缝:root/cwd/now 可注入,cmd 测试可以钉死行为。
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
	var body []string
	body = append(body, fmt.Sprintf("minicode 用量 · 近 %d 天", days))
	body = append(body,
		fmt.Sprintf("会话 %s 场", comma(st.Sessions)),
		fmt.Sprintf("输入 %s tokens", comma(st.Input)),
		fmt.Sprintf("输出 %s tokens", comma(st.Output)),
	)
	if st.CacheRead > 0 || st.CacheCreation > 0 {
		rate := 0
		if st.Input > 0 {
			rate = st.CacheRead * 100 / st.Input
		}
		body = append(body, fmt.Sprintf("缓存 read %s · write %s · 命中 %d%%",
			comma(st.CacheRead), comma(st.CacheCreation), rate))
	}
	body = append(body, fmt.Sprintf("范围 %s → %s",
		st.Earliest.Format("2006-01-02 15:04"), st.Latest.Format("01-02 15:04")))
	body = append(body, "", "按天(新 → 旧)")
	maxIn := 0
	for _, d := range st.Days {
		if d.Input > maxIn {
			maxIn = d.Input
		}
	}
	for _, d := range st.Days {
		bar := ""
		if maxIn > 0 {
			w := d.Input * 16 / maxIn
			if w == 0 {
				w = 1
			}
			bar = strings.Repeat("█", w) + " "
		}
		body = append(body, fmt.Sprintf("  %s %s%s in · %s out · %d 场",
			d.Date.Format("01-02"), bar, comma(d.Input), comma(d.Output), d.Sessions))
	}
	body = append(body, "", "Top 5(按 in+out)")
	for _, s := range st.Top {
		body = append(body, fmt.Sprintf("  %s  %s  %s",
			s.StartedAt.Format("01-02 15:04"), displaySummary(s.Summary), comma(s.Input+s.Output)))
	}
	fmt.Fprintln(out, strings.Join(body, "\n"))
	return nil
}

// comma 千位分隔(报表数字可扫读,#33)。
func comma(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	pre := len(s) % 3
	if pre > 0 {
		b.WriteString(s[:pre])
	}
	for i := pre; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
