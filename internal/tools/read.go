package tools

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

// NewReadFile 构造 read_file 工具,读写圈死在 base 目录内。
// 路径圈死:resolve 符号链接后必须仍落在 base 里——../、绝对路径、
// 指向圈外的符号链接全部拒绝(能力可枚举 → 空间白名单,stage-1 笔记)。
// 读动作过权限门保持统一(#17:读默认全开,门只做登记,不拦读)。
func NewReadFile(base string, gate *permission.Gate) Tool {
	return NewReadFileTracked(base, gate, nil)
}

// NewReadFileTracked read_file + read-before-edit 登记(#20):读成功即把
// 解析后的绝对路径喂进登记簿,edit_file 靠它判断"会话读过没"。
// reads 为 nil 时不登记(评测路径,eval 不注册 edit_file,无需簿)。
// 图片路径(#64):由 SetImageReader 注入的读取器接管,RunRich 返回「占位文本 +
// image 块」;未注入(eval / 旧调用方)时图片按文本读,行为与此前一致。
func NewReadFileTracked(base string, gate *permission.Gate, reads *ReadTracker) Tool {
	base, baseErr := canonicalBase(base)
	tool := Tool{
		gate:            gate,
		Name:            "read_file",
		Description:     "读取工作目录内的一个文本文件。单次最多 45 行(可配 [agent].tool_output_max_lines 调大);长文件用 offset 翻页,返回已读范围与下一步 offset，长行用 byte_offset 续读。路径是图片(png/jpg/jpeg/gif/webp/svg)时直接把图片送给模型看,offset/limit 不适用。",
		Action:          permission.ActionRead,
		ConcurrencySafe: true,
		Properties: map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "相对工作目录的路径,如 'sample.txt';也可以是图片文件",
			},
			"byte_offset": map[string]any{"type": "integer", "description": "超长行内的续读字节位置，仅按返回指引使用"},
			"offset": map[string]any{
				"type":        "integer",
				"description": "起始行号(1 起始),默认 1",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "本次读取行数,默认与上限相同(缺省 45)",
			},
		},
		Required: []string{"path"},
	}
	tool.Run = func(ctx context.Context, input map[string]any) (string, bool) {
		if baseErr != nil {
			return baseErr.Error(), true
		}
		f, target, info, err := openRead(ctx, base, gate, input)
		if err != nil {
			return err.Error(), true
		}
		defer f.Close()
		text, bad := readTextPage(ctx, f, info.Size(), input)
		if !bad {
			reads.record(target, info)
		}
		return text, bad
	}
	tool.RunRich = func(ctx context.Context, input map[string]any) ([]llm.Block, bool) {
		if imageReader == nil || baseErr != nil {
			return nil, false
		}
		path, _ := input["path"].(string)
		if !IsImagePath(path) {
			return nil, false
		}
		f, target, info, err := openRead(ctx, base, gate, input)
		if err != nil {
			return []llm.Block{{Type: llm.BlockText, Text: err.Error()}}, true
		}
		defer f.Close()
		// 旧图片接口只能传路径，用已打开的文件描述符固定目标，防止二次打开被调包。
		if info.Size() > 32<<20 {
			return []llm.Block{{Type: llm.BlockText, Text: "错误: 图片超过 32 MiB"}}, true
		}
		text, img := imageReader(fmt.Sprintf("/proc/self/fd/%d", f.Fd()), path)
		if img != nil {
			reads.record(target, info)
		}
		if img == nil {
			return []llm.Block{{Type: llm.BlockText, Text: text}}, false
		}
		return []llm.Block{
			{Type: llm.BlockText, Text: text},
			{Type: llm.BlockImage, Text: text, Image: img}, // Text 同占位:会话流/导出/摘要都读得到
		}, false
	}
	return tool
}

// ImageReader 把一张图片文件变成「给模型的文本占位」+ ImageData(失败时 img=nil,text 说明原因)。
// 由 cmd 层按 [attachments] 配置注入;tools 不 import attach,评测路径保持纯文本确定性。
type ImageReader func(absPath, relPath string) (text string, img *llm.ImageData)

var imageReader ImageReader

// SetImageReader 注入图片读取器(#64);nil = 关闭(图片按文本读)。
// 启动期调一次,Run 间隙不与工具 goroutine 并发写。
func SetImageReader(r ImageReader) { imageReader = r }

// IsImagePath 按扩展名判断是否图片。清单与 attach.KnownFormats 一致
// (tools 不依赖 attach,两处一致性由 attach 测试守护)。
func IsImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return true
	}
	return false
}

// readResolve 解析 + 权限门:Run 与 RunRich 共用,错误文案逐字一致。
func openRead(ctx context.Context, base string, gate *permission.Gate, input map[string]any) (*os.File, string, os.FileInfo, error) {
	path, _ := input["path"].(string)
	if path == "" {
		return nil, "", nil, errors.New("错误: 缺少 path 参数")
	}
	policy := writeTargetPolicy(ctx)
	if policy != nil && policy.ForbidSymlink {
		if err := enforcePolicyPre(base, path, policy, false); err != nil {
			return nil, "", nil, fmt.Errorf("错误: %v", err)
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", nil, err
	}
	defer root.Close()
	target, rel, err := resolveTarget(base, path)
	if err != nil {
		return nil, "", nil, fmt.Errorf("错误: %v", err)
	}
	var lstatInfo os.FileInfo
	policyApplies := false
	if policy != nil && policy.ForbidSymlink {
		policyApplies, lstatInfo, err = enforcePolicyOnRoot(root, base, path, rel, policy, false)
		if err != nil {
			return nil, "", nil, fmt.Errorf("错误: %v", err)
		}
	}

	if d, reason, _ := gate.CheckV2(ctx, permission.Request{Tool: "read_file", Action: permission.ActionRead, AbsPath: target, RelPath: rel}); d != permission.Allow {
		return nil, "", nil, fmt.Errorf("错误: 权限拒绝: %s", reason)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, "", nil, fmt.Errorf("错误: 文件不存在或不可读: %s", path)
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, "", nil, fmt.Errorf("错误: 不是普通文件: %s", path)
	}
	if policyApplies && (lstatInfo == nil || !os.SameFile(lstatInfo, info)) {
		f.Close()
		return nil, "", nil, fmt.Errorf("错误: 目标路径 %s 已被替换（可能涉及符号链接），拒绝读取", path)
	}
	return f, target, info, nil
}

// 小文件保留总行数，大文件只读到窗口结束。行内分页以 UTF-8 字符边界为准。
func readTextPage(ctx context.Context, f io.Reader, size int64, input map[string]any) (string, bool) {
	// 直接调用传 Go int,JSON 解码给 float64——两种都收。
	toInt := func(v any) (int, bool) {
		switch n := v.(type) {
		case int:
			return n, true
		case int64:
			return int(n), true
		case float64:
			return int(n), float64(int(n)) == n
		}
		return 0, false
	}
	offset := 1
	if v, ok := toInt(input["offset"]); ok && v >= 1 {
		offset = v
	}
	maxLines := readMaxLines()
	limit := maxLines
	if v, ok := toInt(input["limit"]); ok && v >= 1 {
		limit = v
	}
	if limit > maxLines {
		limit = maxLines
	}
	skip, valid := toInt(input["byte_offset"])
	if _, present := input["byte_offset"]; present && (!valid || skip < 0) {
		return "错误: byte_offset 必须为非负整数", true
	}
	_, chars := history.Limits()
	budget := max(5, chars-100)
	br := bufio.NewReader(f)
	var page, line strings.Builder
	total, shown, pos := 0, 0, 0
	more, unknown := false, false
	for {
		if ctx.Err() != nil {
			return canceled(ctx.Err()), true
		}
		r, n, err := br.ReadRune()
		if err != nil && err != io.EOF {
			return fmt.Sprintf("错误: %v", err), true
		}
		if err == io.EOF && pos == 0 {
			break
		}
		if err == nil && (r == 0 || (r == utf8.RuneError && n == 1)) {
			return "错误: 二进制文件或非 UTF-8 文本，无法按行读取", true
		}
		if err == nil && r != '\n' {
			pos += n
			if total+1 < offset || more || (total+1 == offset && pos <= skip) {
				continue
			}
			if total+1 == offset && pos-n < skip {
				return "错误: byte_offset 不在字符边界", true
			}
			if r == '\r' {
				if next, _ := br.Peek(1); len(next) == 1 && next[0] == '\n' {
					continue
				}
			}
			if page.Len()+line.Len()+n+1 > budget {
				if shown == 0 {
					return fmt.Sprintf("%s\n[第 %d 行未完;继续读:offset=%d byte_offset=%d]", line.String(), offset, offset, pos-n), false
				}
				more = true
				if size > 65536 {
					unknown = true
					break
				}
				continue
			}
			line.WriteRune(r)
			continue
		}
		total++
		if total == offset && skip > pos {
			return "错误: byte_offset 超出行长度", true
		}
		if total >= offset && !more {
			if shown > 0 {
				page.WriteByte('\n')
			}
			page.WriteString(line.String())
			shown++
			line.Reset()
			if shown >= limit {
				more = true
			}
		}
		pos = 0
		if err == io.EOF {
			break
		}
		if more && size > 65536 {
			_, err := br.Peek(1)
			unknown = err != io.EOF
			break
		}
	}
	if total == 0 && offset == 1 {
		return "", false
	}
	if offset > total {
		return fmt.Sprintf("错误: offset=%d 超出范围,该文件共 %d 行;用 offset≤%d 重读", offset, total, total), true
	}
	end := offset + shown - 1
	if unknown {
		return fmt.Sprintf("%s\n[已读 %d-%d;继续读:offset=%d]", page.String(), offset, end, end+1), false
	}
	if end < total {
		return fmt.Sprintf("%s\n[共 %d 行,已读 %d-%d;继续读:offset=%d]", page.String(), total, offset, end, end+1), false
	}
	if offset > 1 || skip > 0 {
		return fmt.Sprintf("%s\n[共 %d 行,已读 %d-%d]", page.String(), total, offset, end), false
	}
	return page.String(), false
}

// readMaxLines 单次读取上限:由 history 的封顶行数推导(缺省 50 - 5 = 45 行),
// 留几行余量给「共 N 行 + 下一步 offset」指引,让指引永不被截断器吃掉。
// [agent].tool_output_max_lines 调大后这里自动跟上,不必再改代码。
func readMaxLines() int {
	lines, _ := history.Limits()
	if n := lines - 5; n > 0 {
		return n
	}
	return 1
}

// ResolveIn 是 resolveIn 的导出面:read-before-edit 的 resume 重建(#20)
// 需要把事件流里的原始 path 归一成与活会话相同的绝对路径身份;
// cmd 层的 @ 附件(#44A)也走它,沙箱判界全仓只有这一个实现。
func ResolveIn(base, path string) (string, error) {
	return resolveIn(base, path)
}

func resolveIn(base, path string) (string, error) {
	base, err := canonicalBase(base)
	if err != nil {
		return "", err
	}
	target, _, err := resolveTarget(base, path)
	return target, err
}

// 根目录与目标必须在同一规范路径下比较。构造时固定根，避免工作区别名被改指后跟着切换。
func canonicalBase(base string) (string, error) {
	abs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	return canonicalPath(abs)
}

// 新建目标可能尚不存在，仍须解析最近的现存祖先。只有缺失的后缀沿用字面路径。
func canonicalPath(abs string) (string, error) {
	ancestor := filepath.Clean(abs)
	for {
		_, err := os.Lstat(ancestor)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || filepath.Dir(ancestor) == ancestor {
			return "", err
		}
		ancestor = filepath.Dir(ancestor)
	}
	resolved, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", fmt.Errorf("路径越界或链接无效: %w", err)
	}
	suffix, err := filepath.Rel(ancestor, abs)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, suffix), nil
}

// 只计算一次 Rel，将同一份已校验的相对路径交给权限门和 os.Root。
func resolveTarget(base, path string) (string, string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	abs, err := canonicalPath(path)
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil {
		return "", "", fmt.Errorf("无法解析工作区相对路径: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("路径越界,只允许读取 %s 内的文件", base)
	}
	return abs, rel, nil
}
