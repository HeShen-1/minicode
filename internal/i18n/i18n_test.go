package i18n

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseLang(t *testing.T) {
	valid := []struct {
		in   string
		want Lang
	}{
		{"en", LangEN},
		{"EN", LangEN},
		{"  zh  ", LangZH},
		{"Zh", LangZH},
	}
	for _, tc := range valid {
		got, err := ParseLang(tc.in)
		if err != nil {
			t.Fatalf("ParseLang(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseLang(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{"", " ", "fr", "zh-CN", "english", "chinese"}
	for _, in := range invalid {
		if got, err := ParseLang(in); err == nil {
			t.Fatalf("ParseLang(%q) = %q, want error", in, got)
		} else if !strings.Contains(err.Error(), "en|zh") {
			t.Fatalf("ParseLang(%q) error %q should list valid options", in, err)
		}
	}
}

func TestCatalogCompletenessAndFallback(t *testing.T) {
	for _, lang := range []Lang{LangEN, LangZH} {
		m := For(lang)
		v := reflect.ValueOf(m)
		typ := v.Type()
		for i := 0; i < v.NumField(); i++ {
			if strings.TrimSpace(v.Field(i).String()) == "" {
				t.Errorf("catalog %q field %s is empty", lang, typ.Field(i).Name)
			}
		}
	}
	if For(Lang("invalid")) != For(LangEN) {
		t.Fatal("unknown lang should fall back to default English catalog")
	}
	// 确认双语隐含指令名 minicode inspect 保持英文稳定。
	for _, lang := range []Lang{LangEN, LangZH} {
		if !strings.Contains(For(lang).HiddenLinesFmt, "minicode inspect") {
			t.Errorf("lang %q HiddenLinesFmt must keep stable CLI hint 'minicode inspect'", lang)
		}
		m := For(lang)
		if !strings.Contains(m.ThinkingLiveFmt, "%s") || !strings.Contains(m.ThoughtDoneFmt, "%s") {
			t.Errorf("lang %q thinking formats must keep %%s placeholder: live=%q done=%q", lang, m.ThinkingLiveFmt, m.ThoughtDoneFmt)
		}
		lines := strings.Split(m.SlashHelp, "\n")
		if len(lines) != 17 {
			t.Fatalf("lang %q SlashHelp expected 17 lines (header + 16 commands), got %d:\n%s", lang, len(lines), m.SlashHelp)
		}
		firstDescCol := strings.Index(lines[1], m.SlashDescHelp)
		if firstDescCol <= len("  /help")+3 {
			t.Fatalf("lang %q SlashHelp description column too narrow (%d): %q", lang, firstDescCol, lines[1])
		}
		descs := []string{
			m.SlashDescHelp, m.SlashDescNew, m.SlashDescResume, m.SlashDescModel, m.SlashDescProvider, m.SlashDescEffort, m.SlashDescCompact,
			m.SlashDescMode, m.SlashDescMCP, m.SlashDescThinking, m.SlashDescInspect, m.SlashDescUndo, m.SlashDescInit,
			m.SlashDescAttach, m.SlashDescPaste, m.SlashDescExit,
		}
		for i, desc := range descs {
			if gotCol := strings.Index(lines[i+1], desc); gotCol != firstDescCol {
				t.Errorf("lang %q SlashHelp line %d desc col = %d, want %d: %q", lang, i+1, gotCol, firstDescCol, lines[i+1])
			}
		}
	}
}
