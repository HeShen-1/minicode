package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	base, _ = filepath.Abs(base)
	tool := Tool{
		Name:            "read_file",
		Description:     "读取工作目录内的一个文本文件。单次最多 45 行(可配 [agent].tool_output_max_lines 调大);长文件用 offset 翻页,返回带「共 N 行 + 下一步 offset」指引。路径是图片(png/jpg/jpeg/gif/webp/svg)时直接把图片送给模型看,offset/limit 不适用。",
		Action:          permission.ActionRead,
		ConcurrencySafe: true,
		Properties: map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "相对工作目录的路径,如 'sample.txt';也可以是图片文件",
			},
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
		target, path, err := readResolve(base, gate, input)
		if err != nil {
			return err.Error(), true
		}
		data, err := os.ReadFile(target)
		if err != nil {
			return fmt.Sprintf("错误: 文件不存在或不可读: %s", path), true
		}
		if reads != nil {
			reads.Mark(target) // 读成功才登记(#20):分页读也算读过,防呆靠 edit_file 唯一性兜底
		}
		return readTextPage(data, input, path)
	}
	tool.RunRich = func(ctx context.Context, input map[string]any) ([]llm.Block, bool) {
		if imageReader == nil {
			return nil, false
		}
		path, _ := input["path"].(string)
		if !IsImagePath(path) {
			return nil, false
		}
		target, _, err := readResolve(base, gate, input)
		if err != nil {
			return nil, false // 缺参/越界/拒绝:走普通 Run 的同一条文案
		}
		if _, err := os.Stat(target); err != nil {
			return nil, false // 不存在:走普通 Run 的「文件不存在」文案
		}
		if reads != nil {
			reads.Mark(target)
		}
		text, img := imageReader(target, path)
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
func readResolve(base string, gate *permission.Gate, input map[string]any) (target, path string, err error) {
	path, _ = input["path"].(string)
	if path == "" {
		return "", "", errors.New("错误: 缺少 path 参数")
	}
	target, rerr := resolveIn(base, path)
	if rerr != nil {
		return "", "", fmt.Errorf("错误: %v", rerr)
	}
	rel, rerr := filepath.Rel(base, target)
	if rerr != nil {
		rel = path
	}
	if d, reason := gate.Check(permission.Request{
		Tool: "read_file", Action: permission.ActionRead,
		AbsPath: target, RelPath: rel,
	}); d == permission.Deny {
		return "", "", fmt.Errorf("错误: 权限拒绝: %s", reason)
	}
	return target, path, nil
}

// readTextPage 是分页读取(#30,#5 建议):窗口读取 + 下一步指引。
// 窗口 ≤ readMaxLines(),保证指引行落在 history.Truncate 的窗口内不被吃掉。
func readTextPage(data []byte, input map[string]any, path string) (string, bool) {
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	// 直接调用传 Go int,JSON 解码给 float64——两种都收。
	toInt := func(v any) (int, bool) {
		switch n := v.(type) {
		case int:
			return n, true
		case int64:
			return int(n), true
		case float64:
			return int(n), true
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
	total := len(lines)
	if offset > total {
		return fmt.Sprintf("错误: offset=%d 超出范围,该文件共 %d 行;用 offset≤%d 重读", offset, total, total), true
	}
	end := offset + limit - 1
	if end > total {
		end = total
	}
	window := strings.Join(lines[offset-1:end], "\n")
	if end < total {
		window += fmt.Sprintf("\n[共 %d 行,已读 %d-%d;继续读:offset=%d]", total, offset, end, end+1)
	}
	return history.Truncate(window), false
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

// resolveIn 把 path 解析进 base 圈内;越界返回错误(EvalSymlinks 跟随
// 符号链接后再判界,防"圈内链接指向圈外")。
func resolveIn(base, path string) (string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(base, path)
	}
	// EvalSymlinks 跟随符号链接后再判界,防"圈内链接指向圈外";
	// 目标不存在时保留原路径,交给上层的"文件不存在"分支。
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("路径越界,只允许读取 %s 内的文件", base)
	}
	return abs, nil
}
