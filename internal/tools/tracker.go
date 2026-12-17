package tools

import (
	"os"
	"sync"
)

// ReadTracker 会话内 read-before-edit 登记簿(#20):read_file 读成功即登记
// 解析后的绝对路径,edit_file 动手前查簿——没读过的文件拒绝盲改。
// 活会话由 NewReadFileTracked 喂;--resume 场景由 main.go 从会话事件流重放
// (sessions.ReadPaths 出原始路径,tools.ResolveIn 归一成同一身份)。
// nil 簿 = 什么都没读过(fail-safe:edit_file 一律拒,错误文案指路 read_file)。
type ReadTracker struct {
	mu    sync.Mutex
	paths map[string]os.FileInfo
}

// NewReadTracker 空登记簿。
func NewReadTracker() *ReadTracker {
	return &ReadTracker{paths: make(map[string]os.FileInfo)}
}

// Mark 登记一次成功读取,身份是 resolve 后的绝对路径(与 edit_file 的查簿键一致)。
func (t *ReadTracker) Mark(abs string) {
	// 恢复会话时只有历史路径，没有可靠的原始指纹。按旧契约从恢复时开始检测变化。
	info, _ := os.Stat(abs)
	t.record(abs, info)
}

func (t *ReadTracker) record(abs string, info os.FileInfo) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paths[abs] = info
}

// Reset 清空登记簿(#51:undo 重建 read-before-edit 状态)。
func (t *ReadTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	clear(t.paths)
	t.mu.Unlock()
}

// Forget 移除指定绝对路径的已读登记，用于 /undo 恢复或删除文件后强制重新 read_file 再编辑。
func (t *ReadTracker) Forget(abs string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	delete(t.paths, abs)
	t.mu.Unlock()
}

// Snapshot 导出已读路径副本(#51:undo 快照)。
func (t *ReadTracker) Snapshot() map[string]bool {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]bool, len(t.paths))
	for p := range t.paths {
		out[p] = true
	}
	return out
}

// Seen 查询该绝对路径本会话是否读过;nil 簿恒 false。
func (t *ReadTracker) Seen(abs string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.paths[abs]
	return ok
}

func (t *ReadTracker) matches(abs string, info os.FileInfo) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return info != nil && unchanged(t.paths[abs], info)
}
