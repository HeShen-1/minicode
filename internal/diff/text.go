package diff

import (
	"strconv"
	"strings"
)

// ParseText 把现成的 diff 字符串(权限请求里的 req.Diff)转成带行号的
// 结构化行(#50):按前缀识别 +/-/空格,行号按各自侧递增;@@ 头按声明的起点
// 重置两侧行号。评审修复:「…」跳行代表的行数从文本里恢复不出来,跳行之后
// 的行号不再标注(留空栏,不给错数),直到出现下一个 @@ 头重新锚定。
func ParseText(text string) []Line {
	raws := splitLines(text)
	var out []Line
	oldNo, newNo := 1, 1
	known := true // 行号是否还可推:遇到 … 置假,@@ 头重新锚定
	for _, raw := range raws {
		l := Line{Kind: ' ', Text: raw, OldNo: oldNo, NewNo: newNo}
		switch {
		case strings.HasPrefix(raw, "@@"):
			if o, n, ok := parseHunkHeader(raw); ok {
				oldNo, newNo, known = o, n, true
			}
			l.Kind, l.Text, l.OldNo, l.NewNo = '@', raw, 0, 0
		case strings.HasPrefix(raw, "…"):
			l.Kind, l.Text, l.OldNo, l.NewNo = '~', raw, 0, 0
			known = false
		case len(raw) > 0 && raw[0] == '+':
			l.Kind, l.Text, l.OldNo, l.NewNo = '+', raw[1:], 0, newNo
			newNo++
		case len(raw) > 0 && raw[0] == '-':
			l.Kind, l.Text, l.OldNo, l.NewNo = '-', raw[1:], oldNo, 0
			oldNo++
		default:
			oldNo++
			newNo++
		}
		if !known && l.Kind != '@' && l.Kind != '~' {
			l.OldNo, l.NewNo = 0, 0 // 不可推的行号:空栏,绝不给错数
		}
		out = append(out, l)
	}
	return out
}

// parseHunkHeader 解析 @@ -a[,b] +c[,d] @@ 头声明的两侧行号起点。
// Sscanf 会被 ",b" 截断格式匹配,这里手动切。
func parseHunkHeader(raw string) (oldNo, newNo int, ok bool) {
	rest := strings.TrimPrefix(raw, "@@")
	i := strings.Index(rest, "-")
	j := strings.Index(rest, "+")
	if i < 0 || j <= i {
		return 0, 0, false
	}
	o, err1 := strconv.Atoi(strings.SplitN(strings.TrimSpace(rest[i+1:j]), ",", 2)[0])
	n, err2 := strconv.Atoi(strings.SplitN(strings.TrimSpace(rest[j+1:]), ",", 2)[0])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return o, n, true
}
