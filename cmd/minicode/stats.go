// stats 子命令(#27):当前项目最近 N 天的使用量聚合,只读、零新增存储。
// 数据层在 internal/sessions(逐文件重放事件流),这里只做窗口校验、
// 警告转发与渲染:总览/按天/Top 三段,摘要截断走 displaySummary(#26 同款)。
package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/sessions"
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
	// 面板化(#33 反馈,参考 CC /status 的版式):圆角边框面板,标题行 +
	// 标签行 + 按天比例条 + Top 5;plain 主题色为空 = 无 SGR,层级靠版式。
	base := lipgloss.NewStyle()
	accent, dim, faint := base.Foreground(lipgloss.Color(statusTheme.Colors.Accent)),
		base.Foreground(lipgloss.Color(statusTheme.Colors.Dim)), base.Foreground(lipgloss.Color(statusTheme.Colors.Faint))
	label := func(k, v string) string { return dim.Render(k+" ") + v }
	var body []string
	body = append(body, accent.Render(fmt.Sprintf("minicode 用量 · 近 %d 天", days)))
	body = append(body, label("会话", comma(st.Sessions)+" 场"),
		label("输入", comma(st.Input)+" tokens"),
		label("输出", comma(st.Output)+" tokens"))
	// 缓存行(#39):与 /usage 查看器同口径(read/write/命中率),两者都无则
	// 整行省略——纯文本报表不出现空标签。命中率分母是 Input,为 0 记 0%。
	if st.CacheRead > 0 || st.CacheCreation > 0 {
		rate := 0
		if st.Input > 0 {
			rate = st.CacheRead * 100 / st.Input
		}
		body = append(body, label("缓存", fmt.Sprintf("read %s · write %s · 命中 %d%%",
			comma(st.CacheRead), comma(st.CacheCreation), rate)))
	}
	body = append(body, label("范围", st.Earliest.Format("2006-01-02 15:04")+" → "+st.Latest.Format("01-02 15:04")))
	body = append(body, "", faint.Render("按天(新 → 旧)"))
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
			bar = accent.Render(strings.Repeat("█", w)) + " "
		}
		body = append(body, fmt.Sprintf("  %s %s%s in · %s out · %d 场",
			dim.Render(d.Date.Format("01-02")), bar, comma(d.Input), comma(d.Output), d.Sessions))
	}
	body = append(body, "", faint.Render("Top 5(按 in+out)"))
	for _, s := range st.Top {
		body = append(body, fmt.Sprintf("  %s  %s  %s",
			dim.Render(s.StartedAt.Format("01-02 15:04")), displaySummary(s.Summary),
			dim.Render(comma(s.Input+s.Output))))
	}
	panel := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(statusTheme.Colors.Faint)).
		Padding(0, 1).
		Render(strings.Join(body, "\n"))
	fmt.Fprintln(out, panel)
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
