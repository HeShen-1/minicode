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
//   - 顶层 heredoc(<<'W' <<"W" <<\W):正文是字面数据,到 W 行为止整体跳过;
//     无引号 <<W 的正文 shell 会做展开(可藏 $(cmd)),无法可靠切分 → 报错降级为问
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
	// skipTo 非零表示当前行末之后要整体跳过的位置(heredoc 正文结束处);
	// 由 scanHeredoc 设置,region 在遇到换行时消费。
	skipTo int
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
			// heredoc 正文从换行后开始:整块字面数据跳到终止行末,不当语法扫、
			// 不切段(并入当前段文本,确认框能看到完整命令)。推迟到换行处才跳,
			// 是为了让 heredoc 所在行剩余部分(| sh、&& ls、第二个 <<'B')仍按
			// 语法切段——否则管道后的命令会逃过判定。
			if p.skipTo > p.i {
				p.i = p.skipTo
				continue
			}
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
			case next == '<':
				// 顶层 heredoc(<<< here-string 不算:第三个字节是 < 时不满足)。
				// 不是 heredoc 就按普通重定向吃掉两个 <,不能掉到 default 只进一格——
				// 否则 <<< 会在第二格被误认成 heredoc。
				if end == 0 && isHeredocStart(p.src[p.i+2:]) {
					if err := p.scanHeredoc(); err != nil {
						return nil, err
					}
					redirect = true // 仍带重定向标记:work 档不自动放行 heredoc
				} else {
					redirect = true
					p.i += 2
				}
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

// scanHeredoc 从 << 处扫描 heredoc:p.i 停在终止行(WORD 行)之后的第一个字节。
// 只有引号/反斜杠形式的定界符正文才是字面数据(无展开、无命令);无引号形式
// 正文会做参数/命令展开,无法可靠切分 → 报错让整条降级为问(fail-safe)。
// 终止行判定与 sh 一致:整行恰好是 WORD(<<- 时允许前导 tab);找不到也报错。
func (p *splitter) scanHeredoc() error {
	p.i += 2
	dash := false
	if p.i < len(p.src) && p.src[p.i] == '-' {
		dash = true
		p.i++
	}
	for p.i < len(p.src) && (p.src[p.i] == ' ' || p.src[p.i] == '\t') {
		p.i++
	}
	if p.i >= len(p.src) {
		return fmt.Errorf("heredoc 缺定界符: %q", p.src)
	}
	q := p.src[p.i]
	var word string
	literal := true
	switch {
	case q == '\'' || q == '"':
		j := strings.IndexByte(p.src[p.i+1:], q)
		if j < 0 {
			return fmt.Errorf("heredoc 定界符引号未闭合: %q", p.src)
		}
		word = p.src[p.i+1 : p.i+1+j]
		p.i += j + 2
	case q == '\\':
		j := p.i + 1
		for j < len(p.src) && isWordByte(p.src[j]) {
			j++
		}
		if j == p.i+1 {
			return fmt.Errorf("heredoc 定界符为空: %q", p.src)
		}
		word = p.src[p.i+1 : j]
		p.i = j
	default:
		j := p.i
		for j < len(p.src) && isWordByte(p.src[j]) {
			j++
		}
		word, literal = p.src[p.i:j], false
		p.i = j
	}
	if !literal {
		return fmt.Errorf("heredoc 定界符 %q 未加引号,正文会展开,无法可靠切分: %q", word, p.src)
	}
	// 跳到本行末尾(heredoc 正文从下一行开始;本行剩余部分仍由 region 按语法扫)
	nl := strings.IndexByte(p.src[p.i:], '\n')
	if nl < 0 {
		return fmt.Errorf("heredoc 正文缺失: %q", p.src)
	}
	// 找终止行:整行恰好是 WORD(<<- 时允许前导 tab);找不到 → 报错。
	// 正文不在这里跳过,而是记到 p.skipTo,由 region 在本行换行处消费:
	// 本行剩余部分(如 `| sh`)还得按语法扫,不然管道后的命令会逃过判定。
	// 同行多个 heredoc 时取最远的终止位置(后一个的正文接在前一个之后)。
	pos := p.i + nl + 1
	for pos <= len(p.src) {
		nl := strings.IndexByte(p.src[pos:], '\n')
		lineEnd := len(p.src)
		if nl >= 0 {
			lineEnd = pos + nl
		}
		line := p.src[pos:lineEnd]
		if dash {
			line = strings.TrimLeft(line, "\t")
		}
		if line == word {
			if lineEnd > p.skipTo {
				p.skipTo = lineEnd
			}
			return nil
		}
		if nl < 0 {
			return fmt.Errorf("heredoc 定界符 %q 的终止行缺失: %q", word, p.src)
		}
		pos = lineEnd + 1
	}
	return fmt.Errorf("heredoc 定界符 %q 的终止行缺失: %q", word, p.src)
}

// isHeredocStart 判断 << 之后是否像 heredoc 定界符的开头(允许先有 - 与空白):
// 词字节、引号、反斜杠都算;<<< here-string、<< 空操作符(如 `a <<|b`)不算。
func isHeredocStart(s string) bool {
	i := 0
	if i < len(s) && s[i] == '-' {
		i++
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i >= len(s) {
		return false
	}
	switch c := s[i]; {
	case c == '<':
		return false
	case c == '\'' || c == '"' || c == '\\':
		return true
	case isWordByte(c):
		// 单独的数字可能是 fd 相关写法(如 `2<<`):不常见,仍按 heredoc 处理,
		// 由 scanHeredoc 对缺定界符/无终止行报错,fail-safe 降级为问。
		return true
	default:
		return false
	}
}

func isWordByte(c byte) bool {
	return c == '_' || c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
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

// commandWords 与 Split 分工：Split 校验引号、转义及分段，这里只还原字面参数边界，
// 供拒绝规则和黑名单共用。保留空参数，绝不展开变量或执行替换。
func commandWords(text string) []string {
	fields := []string{} // nil 专指词法错误，不能按无黑名单命中处理。
	var word strings.Builder
	var quote byte
	started := false
	emit := func() {
		if started {
			fields = append(fields, word.String())
			word.Reset()
			started = false
		}
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote == 0 && (c == ' ' || c == '\t' || c == '\n'):
			emit()
		case c == quote && quote != 0:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
			started = true
		case c == '\\' && quote != '\'':
			if i+1 >= len(text) {
				return nil
			}
			next := text[i+1]
			// 双引号内只有少数特殊字符能被反斜杠转义。
			if quote == '"' && strings.IndexByte("$\x60\"\\\n", next) < 0 {
				word.WriteByte(c)
				continue
			}
			i++
			if next != '\n' {
				word.WriteByte(next)
				started = true
			}
		default:
			word.WriteByte(c)
			started = true
		}
	}
	if quote != 0 {
		return nil
	}
	emit()
	return stripEnvAssigns(fields)
}
