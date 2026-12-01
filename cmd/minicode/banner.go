// banner.go — 启动横幅的宿主分派(#93 / 规格 #92)。主题层(internal/theme)
// 已被组件层反向依赖(internal/tui/statusbar import theme),不能 import 欢迎卡
// 组件,所以「card 还是字标」的判断与欢迎卡事实的获取都留在宿主:组件只收事实
// (ADR-0001),这里每次渲染现取、不缓存——启动、/new、切主题重印各取一次,
// /new 之后「上次」就是刚结束的那次。
package main

import (
	"fmt"
	"io"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/welcome"
)

// bannerFallbackWidth 终端宽度未知(≤ 0)时欢迎卡按 80 列画(= 卡片封顶)。
const bannerFallbackWidth = 80

// newBannerFn 返回横幅行函数:card 主题且 TTY → 欢迎卡(事实现取);
// 其余(plain / phosphor / wordmark / 非 TTY 一行)交主题层,字节不变。
// rec 是当前会话记录器(其文件不算「上次」);mcpMgr 可为 nil。
func newBannerFn(base string, rec *sessions.Recorder, mcpMgr *mcp.Manager, uiCfg config.UISpec, src *lineSource) func(theme.BannerInfo) []string {
	return func(info theme.BannerInfo) []string {
		if !info.IsTTY || statusTheme.Banner != "card" {
			return statusTheme.BannerLines(info)
		}
		w := src.Width()
		if w <= 0 {
			w = bannerFallbackWidth
		}
		added, changed := sessions.GitDirty(base)
		_, source, truncated, _ := config.LoadInstructions(base) // 读不到 = 没载入,格子留空
		exclude := ""
		if rec != nil {
			exclude = rec.Path()
		}
		var last *welcome.Session
		if s, ok := sessions.LatestSession(sessions.Dir(), base, exclude); ok {
			last = &welcome.Session{Name: s.Name, Summary: s.Summary, StartedAt: s.StartedAt}
		}
		servers := 0
		if mcpMgr != nil {
			servers = len(mcpMgr.Status())
		}
		return welcome.Render(w, welcome.Config{
			Theme:        statusTheme,
			ShowKeyHints: uiCfg.ShowKeyHints,
			HelpKey:      keyLabelFor("help"),
		}, welcome.Facts{
			Git:          welcome.Git{Branch: gitBranch(base), Added: added, Changed: changed},
			Instructions: welcome.Instructions{Source: source, Truncated: truncated},
			MCPServers:   servers,
			Version:      info.Version,
			Last:         last,
			Now:          time.Now(),
		})
	}
}

// writeBannerLines 把已算好的横幅行写到 w(逐行;经 Screen 管线做非 TTY 降级)。
// 不在这里重取事实:三处写入点都先拿行再写,一次渲染只取一次。
func writeBannerLines(w io.Writer, lines []string) {
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
}
