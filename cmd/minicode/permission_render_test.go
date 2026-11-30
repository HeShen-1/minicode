package main

import (
	"strings"
	"testing"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

func modalText(th theme.Theme, width int, info permModalInfo, sel, maxRows int) string {
	return tui.Strip(strings.Join(renderPermission(th, width, info, sel, maxRows), "\n"))
}

// 权限模态:标题/命令/原因/diff/三选项/键位提示都在,行数不超过保留区,
// 所有行等宽。
func TestRenderPermissionModal(t *testing.T) {
	th := theme.Spectrum()
	rows := renderPermission(th, 80, permModalInfo{
		req:    permission.Request{Tool: "run_command", Command: "rm -rf build", Diff: "-old\n+new"},
		reason: "危险命令需确认", scope: permission.GrantOnce,
	}, 0, 0)
	if len(rows) > permModalRows {
		t.Fatalf("模态不得超过 %d 行, got %d", permModalRows, len(rows))
	}
	joined := tui.Strip(strings.Join(rows, "\n"))
	for _, want := range []string{"需要确认", "run_command", "rm -rf build", "危险命令需确认", "-old", "+new", "允许一次", "总是允许", "拒绝", "Esc 拒绝", "y/a/N 直按"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("模态缺少 %q: %q", want, joined)
		}
	}
	w := uniseg.StringWidth(tui.Strip(rows[0]))
	for i, r := range rows {
		if got := uniseg.StringWidth(tui.Strip(r)); got != w {
			t.Fatalf("第 %d 行宽 %d ≠ %d: %q", i, got, w, tui.Strip(r))
		}
	}
}

// 文件请求没有命令时显示路径;大文件摘要只占一行。
func TestRenderPermissionFileSummary(t *testing.T) {
	th := theme.Phosphor()
	joined := modalText(th, 70, permModalInfo{
		req: permission.Request{Tool: "write_file", RelPath: "docs/a.md", Diff: "(已修改：1200 行 → 1300 行)"},
	}, 2, 0)
	if !strings.Contains(joined, "docs/a.md") || !strings.Contains(joined, "1200 行") {
		t.Fatalf("路径与摘要应显示, got %q", joined)
	}
	if strings.Contains(joined, "+") && strings.Contains(joined, "-1") {
		t.Fatalf("摘要模式不该倾倒全文: %q", joined)
	}
}

// 「总是允许」的生效范围标在选项上(#65):default 档只在本会话、work 档写进
// 配置、危险黑名单只放行这一次。default 档的键位提示仍完整可见,并指路切档。
func TestRenderPermissionAlwaysScope(t *testing.T) {
	th := theme.Spectrum()
	cmd := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "python3 greet.py"}
	for scope, want := range map[permission.GrantScope]string{
		permission.GrantSession: "总是允许 · 仅本会话",
		permission.GrantConfig:  "总是允许 · 写入配置",
		permission.GrantOnce:    "总是允许 · 仅此一次",
	} {
		joined := modalText(th, 80, permModalInfo{req: cmd, reason: "需确认", scope: scope}, 1, 0)
		if !strings.Contains(joined, want) {
			t.Fatalf("scope=%s 选项缺少 %q: %q", scope, want, joined)
		}
	}
	def := modalText(th, 80, permModalInfo{req: cmd, reason: "需确认", scope: permission.GrantSession, inDefault: true}, 1, 0)
	if !strings.Contains(def, "Shift+Tab 切档可写入配置") {
		t.Fatalf("default 档提示应指路切档写入配置: %q", def)
	}
	work := modalText(th, 80, permModalInfo{req: cmd, reason: "需确认", scope: permission.GrantConfig}, 1, 0)
	if strings.Contains(work, "切档可写入配置") {
		t.Fatalf("非 default 档提示不该再劝切档: %q", work)
	}
}

// default 档撞上危险黑名单:范围是「仅此一次」(恒问,任何档位都不落授权),
// 也就不再劝人切档——切了也没用。
func TestRenderPermissionBlacklistScopeBeatsDefaultMode(t *testing.T) {
	th := theme.Spectrum()
	blacklist := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "rm -rf build"}
	joined := modalText(th, 80, permModalInfo{
		req:       blacklist,
		reason:    "危险命令黑名单: rm 带递归/强制旗标,必须人工确认(任何档位与规则都豁免不了)",
		scope:     permission.GrantScopeOf(permission.ModeDefault, blacklist),
		inDefault: false, // 恒问的命令:提示不劝切档(lineSource.permScopeInDefault 负责这个判断)
	}, 0, 0)
	if !strings.Contains(joined, "总是允许 · 仅此一次") {
		t.Fatalf("default 档的黑名单命令应标「仅此一次」: %q", joined)
	}
}

// 80 列可读(#65):模态每一行都不因超宽被掐开头——以前 default 档的提示行
// 76 列放不下,开头「default 档」被掐成「…ult 档」,键位提示整行丢失。
func TestRenderPermissionReadableAt80Columns(t *testing.T) {
	for name, th := range map[string]theme.Theme{"spectrum": theme.Spectrum(), "phosphor": theme.Phosphor(), "paperwhite": theme.Paperwhite(), "plain": theme.Plain()} {
		long := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: strings.Repeat("echo a-very-long-command-", 4)}
		for _, req := range []permission.Request{
			{Tool: "run_command", Action: permission.ActionExecute, Command: "python3 greet.py"},
			{Tool: "run_command", Action: permission.ActionExecute, Command: "rm -rf build"},
			long,
		} {
			for _, mode := range []permission.Mode{permission.ModeDefault, permission.ModeWork, permission.ModeYolo} {
				rows := renderPermission(th, 80, permModalInfo{
					req: req, reason: "危险命令黑名单: rm 带递归/强制旗标,必须人工确认(任何档位与规则都豁免不了)",
					scope: permission.GrantScopeOf(mode, req), inDefault: mode == permission.ModeDefault,
				}, 0, 0)
				joined := tui.Strip(strings.Join(rows, "\n"))
				for i, r := range rows {
					if w := uniseg.StringWidth(tui.Strip(r)); w > 80 {
						t.Fatalf("%s/%s 第 %d 行宽 %d 超出 80 列: %q", name, mode, i, w, tui.Strip(r))
					}
				}
				for _, want := range []string{"需要确认", "允许一次", "拒绝", "y/a/N 直按", "Esc 拒绝"} {
					if !strings.Contains(joined, want) {
						t.Fatalf("%s/%s 缺少 %q: %q", name, mode, want, joined)
					}
				}
				if req == long {
					continue // 超长命令本来就掐尾保头,只要求不出屏
				}
				for i, r := range rows {
					if plain := strings.TrimSpace(tui.Strip(r)); i > 0 && i < len(rows)-1 && strings.HasPrefix(plain, "…") {
						t.Fatalf("%s/%s 第 %d 行开头被掐(信息丢失): %q", name, mode, i, plain)
					}
				}
			}
		}
	}
}

// 行预算(#65):底栏不足 9 行时按重要性让位——diff 先缩,再键位提示,最后
// 原因;标题、目标、选项、底边永远在。
func TestRenderPermissionRowBudget(t *testing.T) {
	th := theme.Spectrum()
	info := permModalInfo{
		req: permission.Request{Tool: "edit_file", RelPath: "a.go", Diff: "-a\n-b\n+c\n+d\n+e"}, reason: "原因", scope: permission.GrantSession,
	}
	diffRows := func(rows []string) int {
		n := 0
		for _, r := range rows {
			plain := strings.TrimSpace(strings.TrimPrefix(tui.Strip(r), "│")) // 去掉左边框
			if strings.HasPrefix(plain, "-") || strings.HasPrefix(plain, "+") {
				n++
			}
		}
		return n
	}
	for maxRows, wantDiff := range map[int]int{9: 3, 8: 2, 7: 1, 6: 0, 5: 0, 4: 0} {
		rows := renderPermission(th, 80, info, 0, maxRows)
		if len(rows) != maxRows {
			t.Fatalf("预算 %d 行应正好用满, got %d: %q", maxRows, len(rows), tui.Strip(strings.Join(rows, "\n")))
		}
		if got := diffRows(rows); got != wantDiff {
			t.Fatalf("预算 %d 行应容纳 %d 行 diff, got %d: %q", maxRows, wantDiff, got, tui.Strip(strings.Join(rows, "\n")))
		}
		joined := tui.Strip(strings.Join(rows, "\n"))
		for _, must := range []string{"需要确认", "a.go", "允许一次", "拒绝"} {
			if !strings.Contains(joined, must) {
				t.Fatalf("预算 %d 行丢了必看项 %q: %q", maxRows, must, joined)
			}
		}
		if has := strings.Contains(joined, "y/a/N 直按"); has != (maxRows >= 6) {
			t.Fatalf("预算 %d 行键位提示在场=%v(≥6 行才保留): %q", maxRows, has, joined)
		}
		if has := strings.Contains(joined, "原因"); has != (maxRows >= 5) {
			t.Fatalf("预算 %d 行原因在场=%v(≥5 行才保留): %q", maxRows, has, joined)
		}
	}
}
