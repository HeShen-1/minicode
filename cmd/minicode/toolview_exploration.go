package main

import "github.com/HeShen-1/minicode/internal/tui/toolcard"

// explorationRun 持有当前连续段的展示事实；每次调用的原始块 ID 仍在账本里。
type explorationRun struct {
	first    *liveTool
	total    int
	failures []string
}

// endExploration 同时给 TurnStats 返回原有的富主题输出判定。
func (tv *toolView) endExploration() bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	tv.exploration = nil
	return tv.enabledLocked()
}

func (tv *toolView) startExplorationLocked(cur *liveTool, raw string) bool {
	cfg := cardConfig()
	frame := cfg.Theme.InputFrame
	if !tv.groupExploration || (frame != "round" && frame != "double") || !explorationTool(cur.Name) {
		tv.exploration = nil
		return false
	}
	cur.exploratory = true
	g := tv.exploration
	if g == nil {
		tv.exploration = &explorationRun{first: cur, total: 1}
		return false // 首次调用一直用既有单卡，只有第二次开始才会替换展示。
	}
	var firstTitle string
	if g.total == 1 {
		firstTitle = explorationHistoryTitle(cfg, g.first)
	}
	g.total++
	cur.grouped = true
	rows := toolcard.ExplorationRows(cfg, g.total, g.failures, toolcard.ExplorationRunning(cfg, cur.State))
	cur.id = cur.trans.appendExplorationCall(g.first.id, raw, firstTitle, rows, tv.termWidth())
	return true
}

func explorationTool(name string) bool {
	switch name {
	case "glob", "grep", "read_file":
		return true
	}
	return false
}

func explorationHistoryTitle(cfg toolcard.Config, cur *liveTool) string {
	st := cur.State
	st.IsErr = cur.explorationErr
	return toolcard.ExplorationTitle(cfg, st)
}

func (tv *toolView) finishExplorationLocked(cur *liveTool, base string) bool {
	if !cur.exploratory {
		return false
	}
	cfg := cardConfig()
	g := tv.exploration
	if g != nil && cur.explorationErr {
		g.failures = append(g.failures, toolcard.ExplorationFailure(cfg, cur.State))
	}
	_, offset := cur.Input["offset"]
	_, limit := cur.Input["limit"]
	if cur.grouped || cur.Name == "read_file" && (offset || limit) {
		cur.explorationTitle = explorationHistoryTitle(cfg, cur)
	}
	if !cur.grouped {
		if cur.explorationTitle != "" {
			cur.trans.setExplorationTitle(cur.id, cur.explorationTitle)
		}
		return false
	}
	rows := toolcard.ExplorationRows(cfg, g.total, g.failures, "")
	cur.trans.finishExplorationCall(g.first.id, cur.id, base, cur.explorationTitle, rows, tv.termWidth())
	return true
}

// detachExplorationLocked 封存已完成的段。进行中的调用回到原来的独立块，
// 完成时由既有改窗路径更新原块，或迁移到行模式实际写出的完成块。
func (tv *toolView) detachExplorationLocked() {
	g := tv.exploration
	tv.exploration = nil
	cur := tv.active
	if g == nil || cur == nil || !cur.grouped {
		return
	}
	cur.grouped = false
	var rows []toolcard.ExplorationRow
	if g.total > 2 {
		rows = toolcard.ExplorationRows(cardConfig(), g.total-1, g.failures, "")
	}
	cur.trans.detachExplorationCall(g.first.id, cur.id, g.first.explorationTitle, rows)
}
