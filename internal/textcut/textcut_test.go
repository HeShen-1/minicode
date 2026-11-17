package textcut

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCut(t *testing.T) {
	t.Run("no truncation needed", func(t *testing.T) {
		s := "hello 中文"
		if got := Cut(s, 100); got != s {
			t.Fatalf("Cut(短串) = %q, 原样返回才对", got)
		}
	})
	t.Run("ascii exact", func(t *testing.T) {
		if got := Cut("abcdef", 3); got != "abc" {
			t.Fatalf("Cut(ascii) = %q, 要 abc", got)
		}
	})
	t.Run("never splits a rune", func(t *testing.T) {
		// "汉" = 3 字节;上限 4 → 前缀在第 2 个"汉"的第 2 字节处,应回退到完整 1 个汉字
		s := "汉汉汉"
		got := Cut(s, 4)
		if !utf8.ValidString(got) {
			t.Fatalf("Cut 产出无效 UTF-8: %q", got)
		}
		if got != "汉" {
			t.Fatalf("Cut(汉汉汉, 4) = %q, 要 汉", got)
		}
	})
	t.Run("rune boundary exactly at max", func(t *testing.T) {
		s := "汉汉"
		if got := Cut(s, 3); got != "汉" {
			t.Fatalf("Cut = %q, 要 汉", got)
		}
	})
	t.Run("max zero or negative", func(t *testing.T) {
		if got := Cut("abc", 0); got != "" {
			t.Fatalf("Cut(max=0) = %q", got)
		}
		if got := Cut("abc", -1); got != "" {
			t.Fatalf("Cut(max=-1) = %q", got)
		}
	})
	t.Run("4-byte rune walks back", func(t *testing.T) {
		s := "a😀" // 😀 4 字节;max=2 → 落在 emoji 内部,回退到 "a"
		got := Cut(s, 2)
		if got != "a" || !utf8.ValidString(got) {
			t.Fatalf("Cut = %q", got)
		}
	})
	t.Run("long cjk string stays valid", func(t *testing.T) {
		s := strings.Repeat("验收截断", 500) // 每个 rune 3 字节
		got := Cut(s, 4001)              // 故意落在多字节中间
		if !utf8.ValidString(got) {
			t.Fatalf("Cut 产出无效 UTF-8")
		}
		if len(got) > 4001 {
			t.Fatalf("Cut 超上限: %d", len(got))
		}
	})
}
