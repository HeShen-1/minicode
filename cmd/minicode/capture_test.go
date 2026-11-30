// capture_test.go — 一次性 TTY 外观快照 harness(阶段 0 基线 / 收口对照)。
// 默认跳过;设 MINICODE_CAPTURE=before|after 才写 test/results/capture-<phase>-<theme>.ansi。
// 绕开 lipgloss.Writer(它会按环境剥色),直接把 Render* 的完整 SGR 写入文件,
// 于是不依赖真终端也能抓到与 TTY 一致的字节。属于 throwaway 工具,非行为代码。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/mdrender"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

func TestCaptureSnapshots(t *testing.T) {
	phase := os.Getenv("MINICODE_CAPTURE")
	if phase != "before" && phase != "after" {
		t.Skip("set MINICODE_CAPTURE=before|after to emit ANSI snapshots")
	}
	dir := filepath.Join("..", "..", "test", "results")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plain", "phosphor", "paperwhite", "spectrum"} {
		th, ok := theme.Builtin(name)
		if !ok {
			t.Fatalf("no theme %q", name)
		}
		f, err := os.Create(filepath.Join(dir, "capture-"+phase+"-"+name+".ansi"))
		if err != nil {
			t.Fatal(err)
		}
		captureOne(f, th)
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func captureOne(w *os.File, th theme.Theme) {
	write := func(s string) { fmt.Fprint(w, s) }
	line := func(s string) { fmt.Fprintln(w, s) }

	statusTTY = true
	SetStatusTheme(th)

	// 启动横幅(真 TTY 形态)
	for _, row := range th.BannerLines(theme.BannerInfo{
		Version: config.Version, Provider: "glm", Model: "glm-5.3-flash",
		Profile: "default", Mode: "work", Dir: "~/w/P/minicode",
		DirShort: "~/w/P/minicode", IsTTY: true, Clock: "14:32:05",
	}) {
		line(row)
	}
	line("")
	// 用户提问(提交反色条在真实 REPL 由 Collapse 处理,这里取提示词形态)
	write(th.RenderPrompt())
	line("这个仓库的结构是怎样的?")
	line(th.RenderThinking())
	// 工具行:一成一败
	line(th.RenderToolLine("grep", map[string]any{"pattern": "func "}, `12 files · 0.2s`, false, 200*time.Millisecond))
	line(th.RenderToolLine("read_file", map[string]any{"path": "no-such.txt"}, `错误: 文件不存在`, true, 12*time.Millisecond))
	line("")
	// 流式回答(段落经 mdrender)
	line(mdrender.Render("单模块 Go 项目。入口在 `cmd/minicode`,`internal/` 下 10 个包。\n\n核心链路 config → agent → tools → llm,评测 10/10 通过。", th))
	line("")
	// 回合收据(v3.1:整问结束一条)
	line(th.RenderTurnLine(1, 20, 1244, 356))
	line("")
	// 输入框(边框 + 一行缓冲 + 菜单)
	for _, row := range renderBoxRows(th, 96, "/model", menuState{sel: 0}, 8, pickerState{}, gaugeState{}) {
		line(row)
	}
	// 状态行
	line(renderStatusLineW(statusbar.State{
		Model: "glm-5.3-flash", Profile: "default", Mode: "work",
		TokensIn: 1244, TokensOut: 356, Turn: 1, MaxTurns: 20,
		CtxWindow: 1_000_000, Effort: "medium",
		User: "river", Host: "host", Cwd: "~/w/P/minicode", GitBranch: "main",
	}, 96))
	line("")
}
