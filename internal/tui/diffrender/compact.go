package diffrender

import "github.com/HeShen-1/minicode/internal/diff"

// Compact 从首处变更附近取预览,把省略提示也算入物理行预算(#96/#98)。
func Compact(lines []diff.Line, opts Options, maxLines int) []string {
	if maxLines <= 0 {
		return nil
	}
	first := -1
	for i, line := range lines {
		if line.Kind == '+' || line.Kind == '-' {
			first = i
			break
		}
	}
	if first < 0 {
		return nil
	}
	start := first
	if first > 0 && lines[first-1].Kind == ' ' && maxLines >= 4 {
		start-- // #98:只留一行前文,给真实增删留位置。
	}
	var selected []diff.Line
	omitted := false
	for _, line := range lines[start:] {
		if line.Kind == '@' {
			continue
		}
		if len(selected) == maxLines || line.Kind == '~' {
			omitted = true
			break
		}
		selected = append(selected, line)
	}
	if omitted && maxLines > 1 {
		selected = append(selected[:min(len(selected), maxLines-1)], diff.Line{Kind: '~', Text: "…"})
	}
	opts.WithNo = true
	noWidth := numberWidth(lines, opts)
	out := make([]string, 0, len(selected))
	for _, line := range selected {
		out = append(out, renderLine(line, opts, noWidth))
	}
	return out
}
