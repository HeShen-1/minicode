package runner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

var undoDiagEscapeSeq = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)

const (
	maxCheckpointTurns        = 20
	maxCheckpointFilesPerTurn = 256      // 限制单轮检查点条目数，防止大量零字节文件无限撑大内存。
	maxCheckpointFileBytes    = 2 << 20  // 单文件检查点上限 2 MiB，超限拒绝静默丢弃。
	maxCheckpointTotalBytes   = 32 << 20 // 单会话检查点总内存上限 32 MiB，超限时淘汰最旧轮次。
)

const (
	conflictReasonFileSizeLimit    = "file exceeded checkpoint size limit"
	conflictReasonMemoryBudget     = "turn exceeded checkpoint memory budget"
	conflictReasonFileCountLimit   = "turn exceeded checkpoint file count limit"
	conflictReasonWorkspaceChanged = "workspace root changed"
	conflictReasonSymlinkParent    = "intermediate path is a symlink"
	conflictReasonSymlinkFile      = "replaced by symlink"
	conflictReasonRemoved          = "file removed externally"
	conflictReasonNotRegular       = "not a regular file"
	conflictReasonPermChanged      = "permissions modified externally"
	conflictReasonModified         = "modified externally"
	conflictReasonInspectFailed    = "cannot inspect file"
	conflictReasonReadFailed       = "cannot read file"
	conflictReasonNotApplied       = "not applied after earlier failure"
)

var (
	// ErrNothingToUndo 表示当前会话没有可回滚的文件检查点。
	ErrNothingToUndo = errors.New("nothing to undo")
	// ErrUndoReadOnlyMode 表示当前处于只读 plan 档位，禁止执行工作区写回滚。
	ErrUndoReadOnlyMode = errors.New("undo is disabled in plan mode")
	// ErrUndoConflict 表示工作区文件与上轮写入终态不一致或超出安全回滚范围，已中止且未改动任何文件。
	ErrUndoConflict = errors.New("undo conflict: workspace files changed since turn")
	// ErrUndoPartialFailure 表示阶段二回滚中途失败，部分文件已完成修改，仅剩余未完成条目保留在检查点栈顶。
	ErrUndoPartialFailure = errors.New("undo partially failed: some files were already modified")
)

// UndoConflict 描述单个文件阻止或中断自动回滚的原因。
type UndoConflict struct {
	Path   string
	Reason string
}

func (c UndoConflict) String() string {
	return fmt.Sprintf("%s (%s)", c.Path, c.Reason)
}

// UndoResult 汇总单次 /undo 回滚的受影响路径、冲突/失败列表与剩余可回滚轮数。
type UndoResult struct {
	Turn        int
	Restored    []string
	Removed     []string
	Conflicts   []UndoConflict
	HadCommands bool
	Remaining   int
}

type fileSnapshot struct {
	rel                string
	existed            bool
	mode               os.FileMode
	before             []byte
	beforeHash         [32]byte
	afterExisted       bool
	afterHash          [32]byte
	afterMode          os.FileMode
	hasAfterMode       bool
	unrestorableReason string
}

type turnCheckpoint struct {
	turn                int
	rootPath            string
	rootInfo            os.FileInfo
	rootMismatch        bool
	files               map[string]*fileSnapshot
	order               []string
	hadCommands         bool
	bytes               int64
	limitExceededReason string
}

type preparedUndo struct {
	dir      *os.Root
	name     string
	expected os.FileInfo
}

func newTurnCheckpoint(userTurn int) *turnCheckpoint {
	return &turnCheckpoint{
		turn:  userTurn,
		files: make(map[string]*fileSnapshot),
	}
}

// recordWriteSnapshot 直接接收 write_file/edit_file 原子替换成功瞬间的精确前后快照，
// 避免在工具返回后再重读磁盘引入 TOCTOU 污染，并校验根目录身份与同轮写连续性。
func (t *turn) recordWriteSnapshot(snap tools.WriteSnapshot) {
	if t == nil || t.checkpoint == nil {
		return
	}
	localRel := filepath.Clean(snap.RelPath)
	if localRel == "." || !filepath.IsLocal(localRel) {
		return
	}
	rel := filepath.ToSlash(localRel)

	beforeOversized := len(snap.Before) > maxCheckpointFileBytes
	afterOversized := len(snap.After) > maxCheckpointFileBytes
	var beforeHash, afterHash [32]byte
	if snap.Existed && !beforeOversized {
		beforeHash = sha256.Sum256(snap.Before)
	}
	if !afterOversized {
		afterHash = sha256.Sum256(snap.After)
	}

	rootPath := snap.Base
	if rootPath == "" {
		rootPath = t.engine.cfg.Base
	}

	cp := t.checkpoint
	t.mu.Lock()
	defer t.mu.Unlock()

	// 根目录身份必须来自工具自身持有的 os.Root.Stat(".")，缺失或同轮内漂移一律 fail-closed。
	if snap.RootInfo == nil {
		cp.rootMismatch = true
	} else if cp.rootInfo == nil {
		cp.rootPath = rootPath
		cp.rootInfo = snap.RootInfo
	} else if !os.SameFile(cp.rootInfo, snap.RootInfo) {
		cp.rootMismatch = true
	}

	isNoOpWrite := snap.Existed && !beforeOversized && !afterOversized &&
		beforeHash == afterHash && snap.Mode.Perm() == snap.AfterMode.Perm()

	if existing, ok := cp.files[rel]; ok {
		// 若前序已因超限或外部介入标记不可安全回滚，保持该状态不被后续写入覆盖。
		if existing.unrestorableReason != "" {
			return
		}
		// 写前连续性校验：必须与本轮上一次写入终态逐项衔接，防止外部中途改写（如 B→外部 C→工具写 C）
		// 把外部内容误刷新成合法 AfterHash。
		if beforeOversized || snap.Existed != existing.afterExisted ||
			beforeHash != existing.afterHash || (existing.hasAfterMode && snap.Mode.Perm() != existing.afterMode.Perm()) {
			existing.unrestorableReason = conflictReasonModified
			cp.bytes -= int64(len(existing.before))
			existing.before = nil
			return
		}
		// 连续性成立且本次为完全相同的空转写入（B→B），直接忽略。
		if isNoOpWrite {
			return
		}
		// 单轮内多次写入同一文件时，保留首次写入前的原始快照，仅刷新最新 AfterHash/AfterMode。
		existing.afterExisted = true
		existing.afterHash = afterHash
		existing.afterMode = snap.AfterMode
		existing.hasAfterMode = true
		if afterOversized {
			existing.unrestorableReason = conflictReasonFileSizeLimit
			cp.bytes -= int64(len(existing.before))
			existing.before = nil
			return
		}
		// 若单轮内 A→B→A 最终内容与权限完全回到写前原态，剔除无意义空转条目。
		if existing.existed && existing.beforeHash == afterHash && existing.mode.Perm() == snap.AfterMode.Perm() {
			cp.bytes -= int64(len(existing.before))
			delete(cp.files, rel)
			cp.order = slices.DeleteFunc(cp.order, func(p string) bool { return p == rel })
		}
		return
	}

	if isNoOpWrite {
		return
	}

	if cp.limitExceededReason != "" || len(cp.files) >= maxCheckpointFilesPerTurn {
		cp.limitExceededReason = conflictReasonFileCountLimit
		return
	}

	var reason string
	switch {
	case beforeOversized || afterOversized:
		reason = conflictReasonFileSizeLimit
	case snap.Existed && cp.bytes+int64(len(snap.Before)) > maxCheckpointTotalBytes:
		reason = conflictReasonMemoryBudget
	}

	var before []byte
	if reason == "" && snap.Existed {
		before = slices.Clone(snap.Before)
	}
	entry := &fileSnapshot{
		rel:                rel,
		existed:            snap.Existed,
		mode:               snap.Mode,
		before:             before,
		beforeHash:         beforeHash,
		afterExisted:       true,
		afterHash:          afterHash,
		afterMode:          snap.AfterMode,
		hasAfterMode:       true,
		unrestorableReason: reason,
	}
	cp.files[rel] = entry
	cp.order = append(cp.order, rel)
	cp.bytes += int64(len(before))
}

// markCheckpointCommandLocked 标记本轮执行过 shell 命令，调用方必须已持有 t.mu。
func (t *turn) markCheckpointCommandLocked() {
	if t == nil || t.checkpoint == nil {
		return
	}
	t.checkpoint.hadCommands = true
}

func readBoundedRegular(dir *os.Root, name string, lstatInfo os.FileInfo) ([]byte, bool, bool) {
	f, err := dir.Open(name)
	if err != nil {
		return nil, false, false
	}
	defer f.Close()
	fInfo, err := f.Stat()
	if err != nil || !fInfo.Mode().IsRegular() || !unchangedFileInfo(lstatInfo, fInfo) {
		return nil, false, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCheckpointFileBytes+1))
	if err != nil {
		return nil, false, false
	}
	if len(data) > maxCheckpointFileBytes {
		return nil, true, true
	}
	return data, false, true
}

func unchangedFileInfo(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}

func (e *Engine) pushCheckpoint(cp *turnCheckpoint) {
	if cp == nil || (len(cp.files) == 0 && cp.limitExceededReason == "") {
		return
	}
	e.checkpoints = append(e.checkpoints, cp)
	e.checkpointBytes += cp.bytes
	for len(e.checkpoints) > maxCheckpointTurns || (len(e.checkpoints) > 1 && e.checkpointBytes > maxCheckpointTotalBytes) {
		oldest := e.checkpoints[0]
		e.checkpoints[0] = nil
		e.checkpoints = e.checkpoints[1:]
		e.checkpointBytes -= oldest.bytes
	}
	e.setCheckpointCount(len(e.checkpoints))
}

func (e *Engine) clearCheckpoints() {
	clear(e.checkpoints)
	e.checkpoints = nil
	e.checkpointBytes = 0
	e.setCheckpointCount(0)
}

func (e *Engine) setCheckpointCount(n int) {
	e.stateMu.Lock()
	e.checkpointCount = n
	e.stateMu.Unlock()
}

// UndoCount 线程安全返回当前会话栈中可回滚的轮数。
func (e *Engine) UndoCount() int {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	return e.checkpointCount
}

// UndoLastTurn 执行两阶段工作区文件回滚：先校验根目录身份、逐段无符号链接路径、文件权限与内容哈希，
// 零冲突后再复用已校验的父目录句柄原子恢复或安全 unlink。
func (e *Engine) UndoLastTurn(ctx context.Context) (UndoResult, error) {
	if err := ctx.Err(); err != nil {
		return UndoResult{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return UndoResult{}, err
	}
	if e.cfg.Mode == permission.ModePlan {
		return UndoResult{}, ErrUndoReadOnlyMode
	}
	if len(e.checkpoints) == 0 {
		return UndoResult{}, ErrNothingToUndo
	}

	cp := e.checkpoints[len(e.checkpoints)-1]
	res := UndoResult{
		Turn:        cp.turn,
		HadCommands: cp.hadCommands,
		Remaining:   len(e.checkpoints),
	}

	if cp.limitExceededReason != "" {
		res.Conflicts = append(res.Conflicts, UndoConflict{Path: ".", Reason: cp.limitExceededReason})
		e.recordUndoAudit(cp, "conflict", res)
		return res, ErrUndoConflict
	}
	if cp.rootMismatch || cp.rootInfo == nil {
		res.Conflicts = append(res.Conflicts, UndoConflict{Path: ".", Reason: conflictReasonWorkspaceChanged})
		e.recordUndoAudit(cp, "conflict", res)
		return res, ErrUndoConflict
	}

	root, rootOK, err := openVerifiedWorkspaceRoot(e.cfg.Base, cp.rootInfo)
	if err != nil {
		e.recordUndoAudit(cp, "failed", res)
		return res, fmt.Errorf("open workspace root: %w", err)
	}
	if !rootOK {
		res.Conflicts = append(res.Conflicts, UndoConflict{Path: ".", Reason: conflictReasonWorkspaceChanged})
		e.recordUndoAudit(cp, "conflict", res)
		return res, ErrUndoConflict
	}
	defer root.Close()

	dirCache := make(map[string]*os.Root)
	defer func() {
		for _, d := range dirCache {
			d.Close()
		}
	}()

	// 阶段一：严格只读校验所有目标文件，复用经逐级 Lstat 校验的父目录句柄到阶段二。
	prepared := make(map[string]preparedUndo, len(cp.order))
	for _, rel := range cp.order {
		entry := cp.files[rel]
		if entry.unrestorableReason != "" {
			res.Conflicts = append(res.Conflicts, UndoConflict{Path: rel, Reason: entry.unrestorableReason})
			continue
		}
		dir, name, reason := openValidatedParentDir(root, dirCache, rel)
		if reason != "" {
			res.Conflicts = append(res.Conflicts, UndoConflict{Path: rel, Reason: reason})
			continue
		}
		info, reason := verifySnapshotCurrent(dir, name, entry)
		if reason != "" {
			res.Conflicts = append(res.Conflicts, UndoConflict{Path: rel, Reason: reason})
			continue
		}
		prepared[rel] = preparedUndo{dir: dir, name: name, expected: info}
	}
	if len(res.Conflicts) > 0 {
		e.recordUndoAudit(cp, "conflict", res)
		return res, ErrUndoConflict
	}

	if err := ctx.Err(); err != nil {
		return res, err
	}

	// 阶段二：复用已校验的父目录句柄原子恢复或删除；若中途失败则仅保留未完成条目供下次重试。
	applied := make(map[string]bool, len(cp.order))
	for _, rel := range cp.order {
		entry := cp.files[rel]
		prep := prepared[rel]
		if err := e.applyPreparedUndo(prep, entry); err != nil {
			if len(applied) == 0 {
				if errors.Is(err, ErrUndoConflict) {
					res.Conflicts = append(res.Conflicts, UndoConflict{Path: rel, Reason: conflictReasonModified})
					e.recordUndoAudit(cp, "conflict", res)
					return res, ErrUndoConflict
				}
				res.Conflicts = append(res.Conflicts, UndoConflict{Path: rel, Reason: "restore failed"})
				e.recordUndoAudit(cp, "failed", res)
				return res, fmt.Errorf("undo %s: %s", sanitizeDiagText(rel), sanitizeDiagText(err.Error()))
			}
			e.trimAppliedFromCheckpoint(cp, applied)
			failReason := "restore failed"
			if errors.Is(err, ErrUndoConflict) {
				failReason = conflictReasonModified
			}
			res.Conflicts = append(res.Conflicts, UndoConflict{Path: rel, Reason: failReason})
			for _, rem := range cp.order[1:] {
				res.Conflicts = append(res.Conflicts, UndoConflict{Path: rem, Reason: conflictReasonNotApplied})
			}
			res.Remaining = len(e.checkpoints)
			e.recordUndoAudit(cp, "failed", res)
			return res, fmt.Errorf("%w (%s): %s", ErrUndoPartialFailure, sanitizeDiagText(rel), sanitizeDiagText(err.Error()))
		}
		applied[rel] = true
		if entry.existed {
			res.Restored = append(res.Restored, rel)
		} else {
			res.Removed = append(res.Removed, rel)
		}
		if abs, err := tools.ResolveIn(e.cfg.Base, filepath.FromSlash(rel)); err == nil {
			e.reads.Forget(abs)
		}
	}

	e.checkpoints[len(e.checkpoints)-1] = nil
	e.checkpoints = e.checkpoints[:len(e.checkpoints)-1]
	e.checkpointBytes -= cp.bytes
	e.setCheckpointCount(len(e.checkpoints))
	res.Remaining = len(e.checkpoints)
	e.recordUndoAudit(cp, "ok", res)
	return res, nil
}

func (e *Engine) applyPreparedUndo(prep preparedUndo, entry *fileSnapshot) error {
	if e.undoApplyHook != nil {
		if err := e.undoApplyHook(entry.rel, entry); err != nil {
			return err
		}
	}
	return applySnapshotRestore(prep.dir, prep.name, entry, prep.expected, e.undoTmpHook)
}

func (e *Engine) trimAppliedFromCheckpoint(cp *turnCheckpoint, applied map[string]bool) {
	remaining := make([]string, 0, len(cp.order)-len(applied))
	for _, rel := range cp.order {
		if applied[rel] {
			if snap := cp.files[rel]; snap != nil {
				freed := int64(len(snap.before))
				cp.bytes -= freed
				e.checkpointBytes -= freed
			}
			delete(cp.files, rel)
			continue
		}
		remaining = append(remaining, rel)
	}
	cp.order = remaining
}

func openVerifiedWorkspaceRoot(base string, expected os.FileInfo) (*os.Root, bool, error) {
	// 严格 fail-closed：缺失写入时采集的根目录身份一律拒绝回滚。
	if expected == nil {
		return nil, false, nil
	}
	cur, err := os.Stat(base)
	if err != nil || !os.SameFile(expected, cur) {
		return nil, false, nil
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, false, err
	}
	rInfo, err := root.Stat(".")
	if err != nil || !os.SameFile(expected, rInfo) {
		root.Close()
		return nil, false, nil
	}
	return root, true, nil
}

// openValidatedParentDir 从工作区根逐段 Lstat 并打开每一级子目录，拒绝任意中间符号链接，
// 并将通过校验的父目录 *os.Root 缓存复用给阶段二，避免二次按路径重开。
func openValidatedParentDir(root *os.Root, cache map[string]*os.Root, rel string) (*os.Root, string, string) {
	parts := strings.Split(rel, "/")
	if len(parts) == 0 {
		return nil, "", conflictReasonInspectFailed
	}
	name := parts[len(parts)-1]
	dirParts := parts[:len(parts)-1]
	dirKey := strings.Join(dirParts, "/")
	if cached, ok := cache[dirKey]; ok {
		return cached, name, ""
	}

	if len(dirParts) == 0 {
		parent, err := root.OpenRoot(".")
		if err != nil {
			return nil, "", conflictReasonInspectFailed
		}
		rInfo, rErr := root.Stat(".")
		pInfo, pErr := parent.Stat(".")
		if rErr != nil || pErr != nil || !os.SameFile(rInfo, pInfo) {
			parent.Close()
			return nil, "", conflictReasonWorkspaceChanged
		}
		cache[dirKey] = parent
		return parent, name, ""
	}

	cur := root
	var prefix strings.Builder
	for i, comp := range dirParts {
		if i > 0 {
			prefix.WriteByte('/')
		}
		prefix.WriteString(comp)
		key := prefix.String()
		if cached, ok := cache[key]; ok {
			cur = cached
			continue
		}
		info, err := cur.Lstat(comp)
		if os.IsNotExist(err) {
			return nil, "", conflictReasonRemoved
		}
		if err != nil {
			return nil, "", conflictReasonInspectFailed
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, "", conflictReasonSymlinkParent
		}
		if !info.IsDir() {
			return nil, "", conflictReasonNotRegular
		}
		next, err := cur.OpenRoot(comp)
		if err != nil {
			return nil, "", conflictReasonInspectFailed
		}
		nextInfo, err := next.Stat(".")
		if err != nil || !os.SameFile(info, nextInfo) {
			next.Close()
			return nil, "", conflictReasonSymlinkParent
		}
		cache[key] = next
		cur = next
	}
	return cur, name, ""
}

func verifySnapshotCurrent(dir *os.Root, name string, entry *fileSnapshot) (os.FileInfo, string) {
	info, err := dir.Lstat(name)
	if os.IsNotExist(err) {
		return nil, conflictReasonRemoved
	}
	if err != nil {
		return nil, conflictReasonInspectFailed
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, conflictReasonSymlinkFile
	}
	if !info.Mode().IsRegular() {
		return nil, conflictReasonNotRegular
	}
	if entry.hasAfterMode && info.Mode().Perm() != entry.afterMode.Perm() {
		return nil, conflictReasonPermChanged
	}
	if info.Size() > maxCheckpointFileBytes {
		return nil, conflictReasonModified
	}
	data, oversized, ok := readBoundedRegular(dir, name, info)
	if !ok {
		return nil, conflictReasonReadFailed
	}
	if oversized || sha256.Sum256(data) != entry.afterHash {
		return nil, conflictReasonModified
	}
	return info, ""
}

func applySnapshotRestore(dir *os.Root, name string, entry *fileSnapshot, expected os.FileInfo, tmpHook func(*os.Root, string)) error {
	if !entry.existed {
		// 仅删除本轮新建的普通文件，且通过不带 AT_REMOVEDIR 的 unlinkat 杜绝竞态误删空目录。
		now, err := dir.Lstat(name)
		if err != nil || !now.Mode().IsRegular() || !unchangedFileInfo(expected, now) {
			return ErrUndoConflict
		}
		return unlinkRegularFile(dir, name)
	}

	tmp := ".minicode-undo-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	// 创建后立即采集临时文件身份；若初始 Stat 失败则绝不按文件名盲删。
	tmpIdentity, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	removeTmp := true
	defer func() {
		if !removeTmp || tmpIdentity == nil {
			return
		}
		// 清理临时文件前必须核验仍与初始打开的文件为同一对象，绝不删除已被外部调包的同名文件。
		cur, err := dir.Lstat(tmp)
		if err != nil || !cur.Mode().IsRegular() || !os.SameFile(tmpIdentity, cur) {
			return
		}
		_ = unlinkRegularFile(dir, tmp)
	}()
	if _, err := f.Write(entry.before); err != nil {
		f.Close()
		return err
	}
	// 无条件恢复原权限位（包括合法的 0000 文件）。
	if err := f.Chmod(entry.mode.Perm()); err != nil {
		f.Close()
		return err
	}
	tmpWritten, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if tmpHook != nil {
		tmpHook(dir, tmp)
	}
	// Rename 前核对临时文件自身身份与元数据（防 inode 复用与替换），若被调包则置 removeTmp=false 绝不误删外部文件。
	tmpNow, err := dir.Lstat(tmp)
	if err != nil || !tmpNow.Mode().IsRegular() || !unchangedFileInfo(tmpWritten, tmpNow) {
		removeTmp = false
		return ErrUndoConflict
	}
	now, err := dir.Lstat(name)
	if err != nil || !now.Mode().IsRegular() || !unchangedFileInfo(expected, now) {
		return ErrUndoConflict
	}
	if err := dir.Rename(tmp, name); err != nil {
		return err
	}
	removeTmp = false
	return nil
}

func sanitizeDiagText(s string) string {
	stripped := undoDiagEscapeSeq.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, stripped)
}

func (e *Engine) recordUndoAudit(cp *turnCheckpoint, outcome string, res UndoResult) {
	conflicts := make([]string, 0, len(res.Conflicts))
	for _, c := range res.Conflicts {
		conflicts = append(conflicts, c.String())
	}
	e.rec.UndoAudit(sessions.UndoAuditEvent{
		AuditPosition: sessions.AuditPosition{SessionID: e.SessionID(), UserTurn: e.userTurn},
		TargetTurn:    cp.turn,
		Outcome:       outcome,
		Restored:      slices.Clone(res.Restored),
		Removed:       slices.Clone(res.Removed),
		Conflicts:     conflicts,
		HadCommands:   cp.hadCommands,
		FinishedAt:    time.Now(),
	})
}
