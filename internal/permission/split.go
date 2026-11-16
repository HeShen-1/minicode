package permission

import (
	"fmt"
	"strings"
)

// Segment 一段命令。Join 是它与前段的连接符("" = 首段);Redirect 表示该段
// 含顶层重定向(> < 及进程替换)——重定向能把任意写藏进无害前缀里,
// 自动放行前必须额外人工把关(work 档降级为问,plan 档不算只读)。
type Segment struct {
	Text     string
	Join     string // "" | ";" | "&&" | "||" | "|" | "&" | "$(" | "`"
	Redirect bool
}

// Split 把一条 shell 命令启发式切分成段,供逐段判定(#14 决议):
//   - 顶层(引号外)切分点:; && || | &(含单个 &)与换行
//   - $( )、反引号、<( )、>( ) 是执行类替换:内部命令递归切分、原位并入段落列表
//   - 引号保护操作符;单引号内替换不执行,双引号内仍执行(sh 语义)
//   - # 注释(段首或空白后)到区域末尾整体丢弃
//   - $(( )) 算术展开不执行命令,平衡括号扫过即可
//
// 任何无法可靠切分的输入(未闭合引号/替换/反引号、多余右括号、孤立反斜杠)
// 返回错误 → 调用方整条降级为问(fail-safe,绝不见段就拆然后放行)。
func Split(command string) ([]Segment, error) {
	p := &splitter{src: strings.TrimSpace(command)}
	if p.src == "" {
		return nil, nil
	}
	return p.region(0, "")
}

// SegmentTexts 提取段文本列表。
func SegmentTexts(segs []Segment) []string {
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		out = append(out, s.Text)
	}
	return out
}

type splitter struct {
	src string
	i   int
}

// region 扫描一个区域:顶层(end==0,扫描到输入尾)或替换体(end 为 ')' 或 '`')。
// 输出顺序:可见命令段在前,其内嵌替换的段随后(外层先见,内段紧随)。
func (p *splitter) region(end byte, what string) ([]Segment, error) {
	var segs []Segment
	var inner []Segment // 尚未随所在命令段一起发出的替换内段
	join := ""          // 下一段的连接符
	segStart := p.i
	redirect := false
	comment := false

	emit := func(textEnd int) {
		if t := strings.TrimSpace(p.src[segStart:textEnd]); t != "" {
			segs = append(segs, Segment{Text: t, Join: join, Redirect: redirect})
		}
		segs = append(segs, inner...)
		inner = nil
		segStart, redirect = textEnd, false
	}

	for p.i < len(p.src) {
		c := p.src[p.i]

		if end != 0 && c == end { // 本区域的收尾符(注释区也认它)
			emit(p.i)
			p.i++
			return segs, nil
		}

		if comment { // 注释区:其余一概丢弃
			p.i++
			continue
		}

		switch c {
		case ';':
			emit(p.i)
			p.i++
			join, segStart = ";", p.i
		case '&':
			if p.i+1 < len(p.src) && p.src[p.i+1] == '&' {
				emit(p.i)
				p.i += 2
				join, segStart = "&&", p.i
			} else {
				emit(p.i)
				p.i++
				join, segStart = "&", p.i
			}
		case '|':
			if p.i+1 < len(p.src) && p.src[p.i+1] == '|' {
				emit(p.i)
				p.i += 2
				join, segStart = "||", p.i
			} else {
				emit(p.i)
				p.i++
				join, segStart = "|", p.i
			}
		case '\n':
			emit(p.i)
			p.i++
			join, segStart = ";", p.i
		case '>', '<':
			next := byte(0)
			if p.i+1 < len(p.src) {
				next = p.src[p.i+1]
			}
			switch {
			case next == '(': // <(cmd) / >(cmd) 进程替换:内部命令单独切段判定
				got, err := p.scanSubstitution()
				if err != nil {
					return nil, err
				}
				inner = append(inner, got...)
			case next == '&' && p.i > 0 && isDigit(p.src[p.i-1]) && p.i+2 < len(p.src) && isDigit(p.src[p.i+2]):
				p.i += 3 // N>&M 描述符复制,不落盘:连同目标一起吃掉,免得混进段文本
			default:
				redirect = true // 文件重定向:任意读写都可能藏在无害前缀后
				p.i++
			}
		case '#':
			before := p.src[segStart:p.i]
			if strings.TrimSpace(before) == "" || endsWithBlank(before) {
				// 段首或空白后的 #:sh 丢弃其后一切;顶层直接收尾
				emit(p.i)
				if end == 0 {
					return segs, nil
				}
				comment = true
			}
			p.i++
		case '\\':
			if p.i+1 >= len(p.src) {
				return nil, fmt.Errorf("命令以孤立反斜杠结尾: %q", p.src)
			}
			p.i += 2
		case '\'':
			j := strings.IndexByte(p.src[p.i+1:], '\'')
			if j < 0 {
				return nil, fmt.Errorf("未闭合的引号: %q", p.src)
			}
			p.i += j + 2 // 单引号内一切字面,无转义无替换
		case '"':
			got, err := p.scanDouble()
			if err != nil {
				return nil, err
			}
			inner = append(inner, got...)
		case '`', '$':
			if c == '$' && (p.i+1 >= len(p.src) || p.src[p.i+1] != '(') {
				p.i++ // $VAR / ${VAR} 是普通文本,不是替换
				continue
			}
			got, err := p.scanSubstitution()
			if err != nil {
				return nil, err
			}
			inner = append(inner, got...)
		case ')':
			return nil, fmt.Errorf("多余右括号: %q", p.src)
		default:
			p.i++
		}
	}

	if end != 0 {
		return nil, fmt.Errorf("未闭合的 %s: %q", what, p.src)
	}
	emit(len(p.src))
	return segs, nil
}

// scanDouble 从开头 " 扫描双引号体:操作符不切段,\ 转义,
// 但 $() 与反引号在双引号内仍会执行 → 递归提取内段。
func (p *splitter) scanDouble() ([]Segment, error) {
	var inner []Segment
	p.i++ // 开头 "
	for p.i < len(p.src) {
		switch c := p.src[p.i]; c {
		case '\\':
			if p.i+1 >= len(p.src) {
				return nil, fmt.Errorf("未闭合的引号: %q", p.src)
			}
			p.i += 2
		case '"':
			p.i++
			return inner, nil
		case '`':
			segs, err := p.scanSubstitution()
			if err != nil {
				return nil, err
			}
			inner = append(inner, segs...)
		case '$':
			if p.i+1 < len(p.src) && p.src[p.i+1] == '(' {
				segs, err := p.scanSubstitution()
				if err != nil {
					return nil, err
				}
				inner = append(inner, segs...)
			} else {
				p.i++
			}
		default:
			p.i++
		}
	}
	return nil, fmt.Errorf("未闭合的引号: %q", p.src)
}

// scanSubstitution 处理执行类替换:$(cmd)、$(( ))算术、反引号、<(cmd)、>(cmd)。
// 返回替换体内部递归切分出的段;p.i 停在替换整体之后。
func (p *splitter) scanSubstitution() ([]Segment, error) {
	switch {
	case p.src[p.i] == '`':
		p.i++
		segs, err := p.region('`', "反引号")
		if err != nil {
			return nil, err
		}
		return markJoin(segs, "`"), nil
	case strings.HasPrefix(p.src[p.i:], "$(("):
		p.i += 3 // 算术展开不执行命令:平衡括号扫过,不产内段
		depth := 2
		for p.i < len(p.src) && depth > 0 {
			switch p.src[p.i] {
			case '(':
				depth++
			case ')':
				depth--
			}
			p.i++
		}
		if depth != 0 {
			return nil, fmt.Errorf("未闭合的算术展开 $((: %q", p.src)
		}
		return nil, nil
	case strings.HasPrefix(p.src[p.i:], "$("):
		p.i += 2
		segs, err := p.region(')', "$( ")
		if err != nil {
			return nil, err
		}
		return markJoin(segs, "$("), nil
	case strings.HasPrefix(p.src[p.i:], "<("), strings.HasPrefix(p.src[p.i:], ">("):
		p.i += 2
		segs, err := p.region(')', "进程替换")
		if err != nil {
			return nil, err
		}
		return markJoin(segs, "$("), nil
	}
	return nil, fmt.Errorf("内部错误: scanSubstitution 用在了非替换处 %q", p.src[p.i:])
}

// markJoin 把替换产生的首段连接符标成替换类型,其余段保留自己的操作符。
func markJoin(segs []Segment, join string) []Segment {
	if len(segs) > 0 {
		segs[0].Join = join
	}
	return segs
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func endsWithBlank(s string) bool {
	if s == "" {
		return true
	}
	switch s[len(s)-1] {
	case ' ', '\t', '\n', '\r':
		return true
	}
	return false
}
