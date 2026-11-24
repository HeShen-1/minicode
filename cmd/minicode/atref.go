// atref.go — @ 文件引用(#44A)。TTY 与管道共用同一套「解析 → 展开」语义:
// @path 注入附件(路径 + 内容 + 行段),原文保留;解析/展开是纯函数,可单测。
package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// atRef 是文本里的一处 @ 引用。Start/End 是其在原文里的字节区间。
type atRef struct {
	Full     string // "@internal/a.go#L20-45"
	Path     string // "internal/a.go"
	From, To int    // 1 基行段;无行段时 0
	HasRange bool   // 是否带 #L 行段
	Start    int    // 字节下标
	End      int
}

// parseAtRef 解析文本里全部 @ 引用。'@' 必须在词首(行首或前面是空白/标点)。
func parseAtRefs(text string) []atRef {
	var out []atRef
	for i := 0; i < len(text); i++ {
		if text[i] != '@' || !atWordStart(text, i) {
			continue
		}
		j := i + 1
		for j < len(text) && !atPathStop(text[j]) {
			j++
		}
		if j == i+1 { // 空路径
			continue
		}
		path := text[i+1 : j]
		ref := atRef{Full: text[i:j], Path: path, Start: i, End: j}
		if k := strings.IndexByte(path, '#'); k >= 0 {
			ref.Path = path[:k]
			if from, to, ok := parseLineRange(path[k+1:]); ok {
				ref.From, ref.To, ref.HasRange = from, to, true
				ref.Full = "@" + path
			}
		}
		if ref.Path == "" {
			continue
		}
		out = append(out, ref)
		i = j - 1
	}
	return out
}

func atWordStart(text string, i int) bool {
	if i == 0 {
		return true
	}
	r := rune(text[i-1])
	return unicode.IsSpace(r) || strings.ContainsRune("([{<\"'`,;=:", r)
}

func atPathStop(b byte) bool {
	if b <= ' ' {
		return true
	}
	// '#' 不是终止符:它是 #L20-45 行段前缀,扫进来后再拆。
	return strings.IndexByte(",;)]}\"'<>", b) >= 0
}

// parseLineRange 解析 L20 / L20-45 / 20-45 / 20(大小写不敏感),1 基闭区间。
func parseLineRange(s string) (from, to int, ok bool) {
	s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "L")
	if s == "" {
		return 0, 0, false
	}
	parts := strings.Split(s, "-")
	from, ok = atoiPositive(parts[0])
	if !ok {
		return 0, 0, false
	}
	to = from
	if len(parts) == 2 {
		if n, good := atoiPositive(parts[1]); good {
			to = n
		}
	}
	if to < from {
		from, to = to, from
	}
	return from, to, true
}

func atoiPositive(s string) (int, bool) {
	n := 0
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n > 0
}

// atAttachment 是一处成功展开的附件。Found=false 的引用(文件不存在/不可读)
// 不进附件表,路径原样留给模型。
// Image 非 nil(#64):该附件是图片,Content 是给模型/会话流的占位文案,
// 真正的图作为 BlockImage 随 user 消息发出。
type atAttachment struct {
	Ref       atRef
	Content   string
	Truncated bool
	Total     int // 原文总字节数(截断前)
	Image     *llm.ImageData
}

// expandAtMessage 把文本里的 @ 引用展开成附件注入消息。无附件时原文逐字节不变。
// 图片按文本读(attachments 关闭形态,旧测试与调用方的既定行为);
// 开了 [attachments] 的 REPL 走 expandAtMessageCfg。
func expandAtMessage(text, base string, maxBytes int) (string, []atAttachment) {
	return expandAtMessageCfg(text, base, maxBytes, nil)
}

// expandAtMessageCfg 是 expandAtMessage 的图片感知版(#64):imgReader 非 nil 且
// 引用是图片时,附件不塞二进制正文,改为占位文案 + ImageData;imgReader 返回
// img=nil 时把它的占位文案(含失败原因)当附件正文,模型知道「有图但看不了」。
func expandAtMessageCfg(text, base string, maxBytes int, imgReader func(abs, rel string) (string, *llm.ImageData)) (string, []atAttachment) {
	refs := parseAtRefs(text)
	if len(refs) == 0 {
		return text, nil
	}
	if maxBytes <= 0 {
		maxBytes = config.DefaultAtAttachMaxBytes
	}
	var atts []atAttachment
	for _, ref := range refs {
		// 粘贴图片豁免沙箱判界:文件是用户自己按 Ctrl-V / 粘贴时由 minicode 写进
		// 用户私有临时目录的(0700),不是模型能写的地方;@ 引用只是把它送进模型。
		// 其余一切 @ 引用仍走 ResolveIn 圈死沙箱根。
		path, err := resolvePastedImage(ref.Path)
		if err != nil || path == "" {
			// 沙箱红线(AGENTS.md:工具读写圈死沙箱根):@ 附件与 read_file 共用
			// 同一判界(EvalSymlinks 防圈内链接指向圈外);越界视为不可读,
			// 路径原样留给模型 —— 也堵住 @secret.env / @/etc/passwd 这类外泄。
			path, err = tools.ResolveIn(base, ref.Path)
			if err != nil {
				continue
			}
		}
		// 图片分支(#64):不读进字符串、不吃 at_attach_max_bytes(由 attach 的
		// max_bytes/max_edge 管),行段对图片无意义、忽略。
		if imgReader != nil && tools.IsImagePath(ref.Path) {
			if _, statErr := os.Stat(path); statErr != nil {
				continue
			}
			placeholder, img := imgReader(path, ref.Path)
			atts = append(atts, atAttachment{Ref: ref, Content: placeholder, Image: img})
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue // 不存在/不可读:路径原样留给模型
		}
		total := len(data)
		// 先裁行段再截断(评审 P1):@big.go#L100-200 若先按字节砍头,
		// 行号基准就变成了截断后的文本,行段语义整体错位。
		content := string(data)
		if ref.HasRange {
			content = cropLines(content, ref.From, ref.To)
		}
		truncated := false
		if len(content) > maxBytes {
			truncated = true
			content = truncateRunes(content, maxBytes)
		}
		atts = append(atts, atAttachment{Ref: ref, Content: content, Truncated: truncated, Total: total})
	}
	if len(atts) == 0 {
		return text, nil
	}
	var b strings.Builder
	b.WriteString(text)
	for _, a := range atts {
		b.WriteString("\n\n<附件 ")
		b.WriteString(a.Ref.Path)
		if a.Ref.HasRange {
			fmt.Fprintf(&b, "#L%d-%d", a.Ref.From, a.Ref.To)
		}
		b.WriteString(">\n")
		b.WriteString(a.Content)
		if a.Truncated {
			fmt.Fprintf(&b, "\n[已截断:仅前 %d 字节,原 %d 字节]", len(a.Content), a.Total)
		}
		b.WriteString("\n</附件>")
	}
	return b.String(), atts
}

// resolvePastedImage 判断 ref 是否指向粘贴图片目录内且是图片;是则返回解析后
// 的绝对路径,否则返回 ""(调用方回落到沙箱判界)。只豁免粘贴目录本身:
// EvalSymlinks 后必须仍在该目录内,`@/tmp/minicode-paste-uid/../../etc/passwd`
// 这类穿越照旧被拒。
func resolvePastedImage(ref string) (string, error) {
	dir, err := pastedImagesDir()
	if err != nil {
		return "", err
	}
	if !attach.IsImagePath(ref) {
		return "", nil
	}
	abs := ref
	if !filepath.IsAbs(abs) {
		return "", nil
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(dir, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("不在粘贴图片目录内")
	}
	return resolved, nil
}

// truncateRunes 按字节上限截头但不劈开 UTF-8(评审 P1):中文文件按
// data[:maxBytes] 硬切可能落在多字节序列中间,附件里会混入替换符。
// 判定法:切口后一字节若是 rune 首字节,切口即干净;否则回退。
func truncateRunes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if maxBytes >= len(s) {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	if maxBytes == 0 {
		return ""
	}
	return s[:maxBytes]
}

// cropLines 按 1 基闭区间裁剪行段(超出末尾自动夹取)。
func cropLines(s string, from, to int) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if from < 1 {
		from = 1
	}
	if from > len(lines) {
		return ""
	}
	if to < from {
		to = from
	}
	if to > len(lines) {
		to = len(lines)
	}
	return strings.Join(lines[from-1:to], "\n")
}

// scanFileIndex 扫沙箱根下的文件路径(相对、/ 分隔),跳过 .git/node_modules,
// 最多 max 条(防大仓库爆内存)。
func scanFileIndex(base string, max int) []string {
	if max <= 0 {
		max = 4000
	}
	var out []string
	_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || len(out) >= max {
			if len(out) >= max {
				return filepath.SkipAll
			}
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".codegraph" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out
}

// fuzzyFileMatches 对相对路径做大小写不敏感的子序列匹配,按分数排序,最多 limit 条。
func fuzzyFileMatches(files []string, query string, limit int) []string {
	if limit <= 0 {
		limit = 50
	}
	q := strings.ToLower(strings.TrimSpace(query))
	type scored struct {
		path  string
		score int
	}
	var hits []scored
	for _, f := range files {
		if score, ok := fuzzyScore(strings.ToLower(f), q); ok {
			hits = append(hits, scored{f, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return len(hits[i].path) < len(hits[j].path)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.path
	}
	return out
}

// fuzzyScore 子序列匹配:连续命中、词首命中、basename 命中都加分;匹配不上 ok=false。
func fuzzyScore(path, q string) (int, bool) {
	if q == "" {
		return 0, true
	}
	q = strings.ToLower(q) // 调用方已小写 path,查询侧对齐(大小写不敏感)
	// 查询串按 rune 取(评审修复:此前 rune(q[qi]) 按字节取,中文查询永不命中)。
	qr := []rune(q)
	score, qi := 0, 0
	last := -2
	for i, c := range path {
		if qi < len(qr) && c == qr[qi] {
			score++
			if i == last+1 {
				score += 2 // 连续
			}
			if i == 0 || path[i-1] == '/' || path[i-1] == '-' || path[i-1] == '_' || path[i-1] == '.' {
				score += 3 // 词首
			}
			last = i
			qi++
		}
	}
	if qi < len(qr) {
		return 0, false
	}
	if idx := strings.LastIndex(path, "/"); idx >= 0 && strings.HasPrefix(path[idx+1:], q) {
		score += 8 // basename 前缀
	}
	return score, true
}

// completeAt Tab 补全光标处的 @ 查询(#44A):唯一命中补成 "@path ",多命中
// 补到最长公共前缀;无命中/不在 @ 上下文返回 ok=false。
func completeAt(buffer string, cursor int, files []string) (string, bool) {
	q, ok := atMenuQuery(buffer, cursor)
	if !ok {
		return "", false
	}
	matches := fuzzyFileMatches(files, q, 50)
	if len(matches) == 0 {
		return "", false
	}
	rs := []rune(buffer)
	if cursor > len(rs) {
		cursor = len(rs)
	}
	// @ 查询串占的 rune 数 = cursor - (@ 位置 + 1);由 atMenuQuery 反推起点。
	atPos := cursor - 1 - len([]rune(q))
	for atPos >= 0 && rs[atPos] != '@' {
		atPos--
	}
	if atPos < 0 {
		return "", false
	}
	completion := matches[0]
	if len(matches) > 1 {
		completion = commonPrefix(matches)
	}
	out := make([]rune, 0, atPos+len([]rune(completion))+2)
	out = append(out, rs[:atPos]...)
	out = append(out, '@')
	out = append(out, []rune(completion)...)
	if len(matches) == 1 {
		out = append(out, ' ') // 唯一命中给尾随空格,继续输入下一个词
	}
	return string(out), true
}

// commonPrefix 一组路径的最长公共前缀。
func commonPrefix(items []string) string {
	if len(items) == 0 {
		return ""
	}
	p := items[0]
	for _, s := range items[1:] {
		for !strings.HasPrefix(s, p) {
			p = p[:len(p)-1]
			if p == "" {
				return ""
			}
		}
	}
	return p
}

// atMenuQuery 取当前光标所在的 @ 查询串(词首 @ 之后到光标),无则 ok=false。
func atMenuQuery(buffer string, cursor int) (string, bool) {
	rs := []rune(buffer)
	if cursor > len(rs) {
		cursor = len(rs)
	}
	for i := cursor - 1; i >= 0; i-- {
		c := rs[i]
		if c == '@' && (i == 0 || unicode.IsSpace(rs[i-1]) || strings.ContainsRune("([{<\"'`,;=:", rs[i-1])) {
			return string(rs[i+1 : cursor]), true
		}
		if c == ' ' || c == '\n' {
			break
		}
	}
	return "", false
}
