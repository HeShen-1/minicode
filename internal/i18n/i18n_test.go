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
	}
}
