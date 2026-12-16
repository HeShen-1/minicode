package sessions

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

// sessionIDFromPath 文件名 stem 即会话 id(--resume 用)。
func sessionIDFromPath(path string) string {
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}

// Fork 把当前事件流整份复制到一个新会话文件,并把记录器切到新文件(#52)。
// 当前会话至此为止;后续事件全部写进分叉,两份文件都可由 --resume 完整重放。
func (r *Recorder) Fork() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil || r.path == "" {
		return "", errors.New("会话尚未打开,没有可分叉的历史")
	}
	if err := r.f.Sync(); err != nil {
		return "", err
	}
	src, err := os.Open(r.path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	meta, ok := auditMeta(r.path)
	if !ok || !filepath.IsAbs(meta.Cwd) {
		return "", errors.New("cannot verify the project of the session to fork")
	}
	cwd, err := canonicalWorkspace(meta.Cwd)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(r.root, projectDir(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if filepath.Dir(r.path) != dir {
		if err := copyAttachmentRefs(src, dir); err != nil {
			return "", err
		}
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
	}
	now := time.Now()
	newBase := now.Format("20060102-150405") + "_session-fork-" + now.Format("150405") + ".jsonl"
	nf, newPath, err := r.openExclusive(dir, newBase)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(nf, src); err != nil {
		nf.Close()
		os.Remove(newPath)
		return "", err
	}
	if err := nf.Sync(); err != nil {
		nf.Close()
		os.Remove(newPath)
		return "", err
	}
	old := r.f
	r.f, r.path = nf, newPath
	if old != nil {
		old.Close()
	}
	return sessionIDFromPath(newPath), nil
}

// Latest 返回本项目最近开始的会话 id(#52 --continue);无会话返回空串。
func Latest(root, cwd string) string {
	paths, err := sessionPaths(root, cwd)
	if err != nil {
		return ""
	}
	if path := latestPath(paths, ""); path != "" {
		return sessionIDFromPath(path)
	}
	return ""
}

// Filter 按前缀 + 子序列(fuzzy)过滤会话列表(#52 /resume 子框内即时过滤)。
// 空 query 返回原列表;匹配 ID 或摘要(大小写不敏感)。
func Filter(rows []SessionInfo, query string) []SessionInfo {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return rows
	}
	var out []SessionInfo
	for _, r := range rows {
		id, summary, name := strings.ToLower(r.ID), strings.ToLower(r.Summary), strings.ToLower(r.Name)
		if strings.HasPrefix(id, q) || strings.HasPrefix(summary, q) || strings.HasPrefix(name, q) ||
			fuzzySubsequence(id, q) || fuzzySubsequence(summary, q) || fuzzySubsequence(name, q) {
			out = append(out, r)
		}
	}
	return out
}

func fuzzySubsequence(s, q string) bool {
	i := 0
	for _, r := range s {
		if i < len(q) && r == rune(q[i]) {
			i++
		}
		if i == len(q) {
			return true
		}
	}
	return i == len(q)
}

// Preview 返回 3 行摘要(#52 /resume 选中项底部预览):首问 / 最近一问一答 / 轮数与时间/模型。
// 评审修复:与 Replay 同款 rewind 回退——undo 之后预览不得显示已撤销的问题
// 与虚高的轮数(最后一条 rewind 标记决定有效前缀与累计口径)。
func Preview(root, cwd, id string) []string {
	path, err := ResolvePath(root, cwd, id)
	if err != nil {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), maxSessionLine)
	type pvMsg struct {
		role string
		text string
	}
	var msgs []pvMsg
	var model, rename string
	var started time.Time
	var turns int
	for sc.Scan() {
		var ev event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch {
		case ev.Type == "session_meta":
			model, started = ev.Model, zeroIfNil(ev.StartedAt)
		case ev.Type == "rename" && ev.RenameName != "": // #58:显示名优先,原首问降级次行
			rename = ev.RenameName
		case ev.Type == "message" && ev.Message != nil:
			msgs = append(msgs, pvMsg{ev.Message.Role, firstBlockText(*ev.Message)})
		case ev.Type == "turn_end":
			turns++
		case ev.Type == "rewind": // 每问结束/undo/redo 都写检查点:就地回退
			if ev.RewindKeep >= 0 && ev.RewindKeep <= len(msgs) {
				msgs = msgs[:ev.RewindKeep]
			}
			turns = ev.RewindTurns
		case ev.Type == "restore": // #53 B:undo/redo 恢复态整段直存,与 Replay 同语义
			msgs = msgs[:0]
			for _, m := range ev.Messages {
				msgs = append(msgs, pvMsg{m.Role, firstBlockText(m)})
			}
			turns = ev.RewindTurns
		}
	}
	var first, lastUser, lastAnswer string
	for _, m := range msgs {
		if m.text == "" {
			continue
		}
		switch m.role {
		case "user":
			if first == "" {
				first = m.text
			}
			lastUser = m.text
		case "assistant":
			lastAnswer = m.text
		}
	}
	clip := func(s string) string {
		r := []rune(s)
		if len(r) > 60 {
			return string(r[:60]) + "…"
		}
		return s
	}
	lines := []string{}
	if rename != "" {
		lines = append(lines, "名称: "+clip(rename))
	}
	return append(lines,
		"首问: "+clip(first),
		"近问: "+clip(lastUser)+" → "+clip(lastAnswer),
		fmt.Sprintf("轮数 %d · %s · %s", turns, started.Format("01-02 15:04"), model),
	)
}

func zeroIfNil(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func firstBlockText(m llm.Message) string {
	for _, b := range m.Blocks {
		if b.Type == llm.BlockText && strings.TrimSpace(b.Text) != "" {
			return strings.TrimSpace(b.Text)
		}
	}
	return ""
}
