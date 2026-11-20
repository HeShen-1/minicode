package syntax

import "testing"

func TestLangWhitelist(t *testing.T) {
	for path, want := range map[string]string{
		"a.go": "go", "b.py": "py", "c.ts": "ts", "d.md": "md",
		"x.rs": "", "noext": "", "e.GO": "go",
	} {
		if got := Lang(path); got != want {
			t.Fatalf("Lang(%q)=%q want %q", path, got, want)
		}
	}
}

func TestTokens(t *testing.T) {
	kinds := func(line, lang string) map[string]bool {
		out := map[string]bool{}
		for _, tok := range Tokens(line, lang) {
			out[tok.Kind] = true
			if tok.Text == "" {
				t.Fatalf("空 token: %q / %q", line, lang)
			}
		}
		return out
	}
	got := kinds(`func main() { // hi`, "go")
	if !got["keyword"] || !got["comment"] {
		t.Fatalf("go 关键字/注释识别失败: %+v", got)
	}
	got = kinds(`s := "hello"`, "go")
	if !got["string"] {
		t.Fatalf("字符串识别失败: %+v", got)
	}
	got = kinds(`# 标题`, "md")
	if !got["keyword"] {
		t.Fatalf("md 标题识别失败: %+v", got)
	}
	if got := kinds(`func main()`, "rs"); len(got) != 1 || !got["plain"] {
		t.Fatalf("白名单外应纯文本: %+v", got)
	}
}
