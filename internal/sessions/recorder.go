// Package sessions 是会话事件流落盘(#16):一会话一 JSONL 文件,append-only,
// 逐行一个事件。事件五类:session_meta、turn_start、message、turn_end、compact。
// 本包只做写路径;列表与 resume 属于 #19。
// 事件设计的关键约束:重放 = 逐事件重建 []llm.Message,零 IR 转换成本——
// message 事件直接内嵌 IR 消息,compact 事件直接内嵌替换后的消息,
// unmarshal 即得 []llm.Message,不经任何手写转换层。
package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/todos"
)

// Meta 会话元信息:session_meta 事件的载荷。拍平进事件行,jq 直读。
type Meta struct {
	Cwd             string    `json:"cwd"`
	GitBranch       string    `json:"git_branch,omitempty"`
	StartedAt       time.Time `json:"started_at"`
	Profile         string    `json:"profile"`
	Model           string    `json:"model"`
	ParentSessionID string    `json:"parent_session_id,omitempty"` // #22:task 子代理会话的血缘
}

// event 一行一个事件。每类事件只填自己的那几列(其余 omitempty),jq 直读。
// session_meta 的五个字段拍平在顶层(见 Open),不走嵌套。
type event struct {
	Type string    `json:"type"`
	TS   time.Time `json:"ts"`
	// session_meta 拍平列(仅 meta 事件填写;其余事件这些列全为零值 → omitempty 略去)
	Cwd             string          `json:"cwd,omitempty"`
	GitBranch       string          `json:"git_branch,omitempty"`
	StartedAt       *time.Time      `json:"started_at,omitempty"`
	Profile         string          `json:"profile,omitempty"`
	Model           string          `json:"model,omitempty"`
	ParentSessionID string          `json:"parent_session_id,omitempty"`
	Turn            int             `json:"turn,omitempty"`
	Usage           *llm.Usage      `json:"usage,omitempty"`
	Attachments     []AttachmentRef `json:"attachments,omitempty"`
	Message         *llm.Message    `json:"message,omitempty"`
	Replaced        *span           `json:"replaced,omitempty"`
	Messages        []llm.Message   `json:"messages,omitzero"`
	TodoItems       []todos.Item    `json:"todo_items,omitempty"` // #47:todo 事件载荷(jq 可读)
	TaskID          int             `json:"task_id,omitempty"`    // #49:task_progress 摘要事件
	TaskTurn        int             `json:"task_turn,omitempty"`
	TaskSummary     string          `json:"task_summary,omitempty"`
	// #51:rewind 检查点——最后一条标记决定保留多少消息/累计计数(绝对值)。
	RewindKeep          int `json:"rewind_keep,omitempty"`
	RewindTurns         int `json:"rewind_turns,omitempty"`
	RewindIn            int `json:"rewind_in,omitempty"`
	RewindOut           int `json:"rewind_out,omitempty"`
	RewindCacheRead     int `json:"rewind_cache_read,omitempty"`
	RewindCacheCreation int `json:"rewind_cache_creation,omitempty"`
	// permission_decision 拍平列(仅该事件填写;Asked 用指针——false 也是数据)
	AuditSubagentCallID string `json:"subagent_call_id,omitempty"`
	AuditTool           string `json:"tool,omitempty"`
	AuditAction         string `json:"action,omitempty"`
	AuditMode           string `json:"mode,omitempty"`
	AuditDecision       string `json:"decision,omitempty"`
	AuditAsked          *bool  `json:"asked,omitempty"`
	AuditAnswer         string `json:"answer,omitempty"`
	AuditReason         string `json:"reason,omitempty"`
	AuditDetail         string `json:"detail,omitempty"`
	// read_invalidated 事件的工作区相对路径（子代理改写文件后用于 --resume 撤销主会话旧读授权）。
	InvalidatedPath string `json:"path,omitempty"`
	// #58:会话重命名——append-only 事件,不改文件名(id 与 --resume 前缀不受影响)
	RenameName string          `json:"rename_name,omitempty"`
	Audit      json.RawMessage `json:"audit,omitempty"`
	Version    int             `json:"version,omitempty"`
}

// PermissionDecision permission_decision 事件的载荷(#28 权限审计):一次权限
// 判定终局。字段与 permission.PermissionAudit 一一对应,但结构归本包所有——
// 会话文件格式是 sessions 的领地,不反向依赖决策包(两个类型各自演进)。
type PermissionDecision struct {
	SubagentCallID string // 非空时归属到触发该子代理的父 task CallID
	Tool           string // 工具自报名,如 run_command
	Action         string // read|write|execute
	Mode           string // 落槌时的权限档位
	Decision       string // 最终结果:allow|deny
	Asked          bool   // 是否真问过人(问询端 nil = 未问的 fail-safe 拒绝)
	Answer         string // "y"|"a"|"N";未问 = "-"
	Reason         string // 决策原因(确认行展示给用户的那条)
	Detail         string // ≤80 rune 的命令或路径摘要
}

// span compact 事件的被替换范围 [From, To),下标对应替换前的 messages。
type span struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// Recorder 会话记录器:全程打开同一个文件句柄,append-only(O_APPEND+每事件 fsync)。
// 所有方法幂等且失败即停用:落盘失败绝不拖垮会话本身。
type Recorder struct {
	root   string // sessions 根目录(如 ~/.minicode/sessions);空串 = 禁用
	mu     sync.Mutex
	f      *os.File
	path   string
	failed bool
}

// New(root) 建记录器;root 为空串 = 整个禁用(Dir() 失败时)。
func New(root string) *Recorder {
	return &Recorder{root: root}
}

// Dir 默认会话根目录:~/.minicode/sessions。
// 首次以 minicode 运行时,若 ~/.mini-agent 存在则整体并入 ~/.minicode
// (改名迁移,2026-11-17:历史会话不丢);新目录已存在时绝不动旧目录。
func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	newRoot := filepath.Join(home, ".minicode")
	legacyRoot := filepath.Join(home, ".mini-agent")
	if _, statErr := os.Stat(newRoot); os.IsNotExist(statErr) {
		if _, legacyErr := os.Stat(legacyRoot); legacyErr == nil {
			if renameErr := os.Rename(legacyRoot, newRoot); renameErr == nil {
				fmt.Fprintln(os.Stderr, "提示: 旧会话存储已迁移 ~/.mini-agent → ~/.minicode")
			} else {
				fmt.Fprintf(os.Stderr, "警告: 旧会话存储迁移失败(%v),本次从空记录开始\n", renameErr)
			}
		}
	}
	return filepath.Join(newRoot, "sessions")
}

// Path 已打开的会话文件路径;未打开(未提问/已失败)返回空串。
func (r *Recorder) Path() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.path
}

// Open 保留旧宿主的签名。首问只写入消息事件。
func (r *Recorder) Open(meta Meta, _ string) {
	r.open(meta, 0)
}

func (r *Recorder) OpenAudited(meta Meta) {
	r.open(meta, auditVersion)
}

func (r *Recorder) open(meta Meta, version int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil || r.failed || r.root == "" {
		return
	}
	canonical, err := canonicalWorkspace(meta.Cwd)
	if err != nil {
		r.failLocked(err)
		return
	}
	meta.Cwd = canonical
	dir := filepath.Join(r.root, projectDir(canonical))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.failLocked(err)
		return
	}
	f, path, err := r.openExclusive(dir, FileName(meta.StartedAt, ""))
	if err != nil {
		r.failLocked(err)
		return
	}
	r.f, r.path = f, path
	r.writeLocked(event{
		Type:            "session_meta",
		Version:         version,
		TS:              time.Now(),
		Cwd:             meta.Cwd,
		GitBranch:       meta.GitBranch,
		StartedAt:       &meta.StartedAt,
		Profile:         meta.Profile,
		Model:           meta.Model,
		ParentSessionID: meta.ParentSessionID,
	})
}

// openExclusive 以 O_EXCL 抢一个全新的会话文件:文件名 = 秒级时间戳 + 摘要,
// 同秒同摘要的碰撞(另一场会话,或崩溃残留)绝不能 O_APPEND 续写进别人的
// JSONL(列表并成一条,resume 重放交错乱流,Review #8)——改为加 -N 后缀
// 找空位,-2/-3… 时间戳前缀不变,sessions 列表与 resume 前缀匹配照常工作。
func (r *Recorder) openExclusive(dir, base string) (*os.File, string, error) {
	stem := strings.TrimSuffix(base, ".jsonl")
	for i := 1; ; i++ {
		path := filepath.Join(dir, base)
		if i > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s-%d.jsonl", stem, i))
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, path, err
		}
		if err := lockSession(f); err != nil {
			f.Close()
			os.Remove(path)
			return nil, path, err
		}
		return f, path, nil
	}
}

// writeLocked 序列化一行 JSON 事件、追加、fsync:进程崩溃不丢已写入历史。
func (r *Recorder) writeLocked(ev event) {
	if err := externalizeImages(filepath.Dir(r.path), &ev); err != nil {
		r.failLocked(err)
		return
	}
	data, err := json.Marshal(ev)
	if err != nil {
		r.failLocked(err)
		return
	}
	if _, err := r.f.Write(append(data, '\n')); err != nil {
		r.failLocked(err)
		return
	}
	if err := r.f.Sync(); err != nil {
		r.failLocked(err)
	}
}

// failLocked 首个写错误即停用:打印一行 stderr 警告,后续所有调用 no-op。
// 会话记录是旁路,失败绝不拖垮 agent 本身。
func (r *Recorder) failLocked(err error) {
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
	r.path = ""
	r.failed = true
	fmt.Fprintf(os.Stderr, "[sessions] 会话记录停用: %v\n", err)
}

// Close 结束会话:幂等。每个事件都已 fsync,平时不需要显式 Close 也能保证落盘。
func (r *Recorder) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
}

// Reset 结束当前会话并复位记录器(/new 内置命令,#25):下一个 Open 开出
// 全新的会话文件(带自己的 session_meta),旧文件原样保留、不再被追加。
// 未开会话时是安全 no-op;已停用(failed)的记录器也一并复位 —— 新会话
// 重新尝试落盘。会话记录是旁路,复位绝不拖垮 REPL。
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
	r.path = ""
	r.failed = false
}

// TurnStart turn 边界事件:agent 每次调 Generate 前发一条。
func (r *Recorder) TurnStart(turn int) {
	r.emit(event{Type: "turn_start", TS: time.Now(), Turn: turn})
}

// Message 把一条 IR 消息原样内嵌进事件行:重放端 unmarshal 直得 llm.Message。
func (r *Recorder) Message(m llm.Message) {
	r.emit(event{Type: "message", TS: time.Now(), Message: &m})
}

// TurnEnd 记录该 turn 的 token 消耗。
func (r *Recorder) TurnEnd(turn int, usage llm.Usage) {
	r.emit(event{Type: "turn_end", TS: time.Now(), Turn: turn, Usage: &usage})
}

// Compact 记录历史压缩:被替换范围 [from,to)(替换前的下标)+ 替换后的消息。
// 重放端按 [from,to) 切片拼接即可复原压缩后的历史。
func (r *Recorder) Compact(from, to int, replacement []llm.Message) {
	r.emit(event{
		Type:     "compact",
		TS:       time.Now(),
		Replaced: &span{From: from, To: to},
		Messages: replacement,
	})
}

// Checkpoint 追加一条 rewind 标记(#51):最后一条决定重放保留多少消息与计数。
// 事件流保持 append-only——回退不删历史,只声明「截至这里有效」。
func (r *Recorder) Checkpoint(keepMsgs, turns, in, out, cacheRead, cacheCreate int) {
	r.emit(event{
		Type: "rewind", TS: time.Now(),
		RewindKeep: keepMsgs, RewindTurns: turns, RewindIn: in, RewindOut: out,
		RewindCacheRead: cacheRead, RewindCacheCreation: cacheCreate,
	})
}

// Restore 记录一次 undo/redo 的恢复态(#53 B):消息数组整段直存为 ground truth。
// rewind_keep 是消息条数,而 compact 会 splice 改写数组——条数只在检查点时刻
// 的视图上有效,跨压缩的多级 undo 用条数标记必然错位(内存态恢复、文件重放
// 复活被撤销的一问)。整段直存让文件重放与内存态逐消息相等;append-only
// 不破坏:被回退的段照旧留在文件里,restore 之后的重放以它为真值。
// 计数列与 rewind 标记同款(绝对口径,stats/预览共用一套消费)。
func (r *Recorder) Restore(restored []llm.Message, turns, in, out, cacheRead, cacheCreate int) {
	if restored == nil {
		restored = []llm.Message{}
	}
	r.emit(event{
		Type: "restore", TS: time.Now(),
		Messages:            restored,
		RewindTurns:         turns,
		RewindIn:            in,
		RewindOut:           out,
		RewindCacheRead:     cacheRead,
		RewindCacheCreation: cacheCreate,
	})
}

// Adopt 接管一个既有会话文件续写(#53 A):--resume / /continue 之后,新事件
// 追加进原文件,而不是首问另开新文件——「一会话一文件」的真相不分裂,任一
// 单独 --resume 都能重放出模型实见历史。换柄语义与 Fork 同款:当前已打开的
// 文件被关闭(其自身历史仍完整保留)。兼容无尾换行的合法文件(Scanner 能
// 解析,但 O_APPEND 直接续写会粘行):先补一个换行再续。
func (r *Recorder) Adopt(path string) error {
	return r.adopt(path, func(f *os.File) (bool, error) {
		reader := newEventReader(f)
		var ev event
		for reader.next(&ev) {
		}
		return reader.recoveredTail, reader.err
	})
}

// adopt 持有文件锁后再重放，避免两个宿主从同一份旧历史并发续写。
func (r *Recorder) adopt(path string, replay func(*os.File) (bool, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.root == "" || r.failed {
		return errors.New("会话记录已停用,无法续写")
	}
	f := r.f
	same := r.path == path && f != nil
	if !same {
		var err error
		f, err = os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		if err := lockSession(f); err != nil {
			f.Close()
			return fmt.Errorf("session is unavailable for writing: %w", err)
		}
		defer func() {
			if r.f != f {
				f.Close()
			}
		}()
	}
	rf, err := os.Open(path)
	if err != nil {
		return err
	}
	defer rf.Close()
	recoveredTail, err := replay(rf)
	if err != nil {
		return err
	}
	if size, err := rf.Seek(0, io.SeekEnd); err == nil && size > 0 {
		var last [1]byte
		if _, err := rf.ReadAt(last[:], size-1); err != nil {
			return err
		}
		padding := ""
		if last[0] != '\n' {
			padding = "\n"
		}
		if recoveredTail {
			padding += "{\"type\":\"session_recovery\"}\n"
		}
		if padding != "" {
			if _, err := f.WriteString(padding); err != nil {
				return err
			}
			if err := f.Sync(); err != nil {
				return err
			}
		}
	}
	if !same {
		if r.f != nil {
			r.f.Close()
		}
		r.f, r.path = f, path
	}
	return nil
}

// TaskProgress 记录一条子代理进度摘要(#49):节流由调用方负责(≥2s 一条),
// 子会话自己的 JSONL 不变——这里只往主会话事件流加摘要。
func (r *Recorder) TaskProgress(id, turn int, summary string) {
	r.emit(event{
		Type: "task_progress", TS: time.Now(),
		TaskID: id, TaskTurn: turn, TaskSummary: summary,
	})
}

// Todo 记录一份完整清单替换(#47):append-only 事件流里最后一条 todo 即当前态,
// resume 按它重建常驻面板。载荷拍平列,todo_items 直接 jq 可读。
func (r *Recorder) Todo(items []todos.Item) {
	r.emit(event{Type: "todo", TS: time.Now(), TodoItems: items})
}

// PermissionDecision 记录一条 permission_decision 事件(#28 权限审计):
// 权限门的判定终局落进会话事件流。载荷是拍平列(Asked 以指针落列,false
// 也要出现在 JSONL 行上);未开会话/已停用一律 no-op,审计绝不拖垮调用方。
func (r *Recorder) PermissionDecision(d PermissionDecision) {
	asked := d.Asked
	r.emit(event{
		Type:                "permission_decision",
		TS:                  time.Now(),
		AuditSubagentCallID: d.SubagentCallID,
		AuditTool:           d.Tool,
		AuditAction:         d.Action,
		AuditMode:           d.Mode,
		AuditDecision:       d.Decision,
		AuditAsked:          &asked,
		AuditAnswer:         d.Answer,
		AuditReason:         d.Reason,
		AuditDetail:         d.Detail,
	})
}

// ReadInvalidated 记录一条工作区文件已读失效事件（如子代理写入/编辑文件），
// 使 --resume 重放按时间顺序撤销此前主会话的 read-before-edit 授权。
func (r *Recorder) ReadInvalidated(relPath string) {
	if relPath == "" {
		return
	}
	r.emit(event{
		Type:            "read_invalidated",
		TS:              time.Now(),
		InvalidatedPath: relPath,
	})
}

// Rename 记录一次会话重命名(#58):append-only 事件,最后一条即当前显示名。
// 不改文件名——id 与 --resume 前缀匹配完全不受影响;旧文件无此事件照常显示。
func (r *Recorder) Rename(name string) {
	r.emit(event{Type: "rename", TS: time.Now(), RenameName: name})
}

// emit 加锁写一行事件;未打开或已停用一律 no-op。
func (r *Recorder) emit(ev event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil || r.failed {
		return
	}
	r.writeLocked(ev)
}
