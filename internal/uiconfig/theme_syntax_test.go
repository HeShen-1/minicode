package uiconfig

import (
	"strings"
	"testing"
)

func TestSyntaxThemeTokensConfig(t *testing.T) {
	writeConfig(t, "[themes.mine]\nbase = \"eclipse\"\nsyntax_keyword = \"#FF0000\"\nsyntax_string = \"#00FF00\"\nsyntax_comment = \"#0000FF\"\nselection = \"#FFFFFF\"\n")
	themes, err := AvailableThemes()
	if err != nil {
		t.Fatal(err)
	}
	mine := themes["mine"]
	if mine.SyntaxKeyword != "#FF0000" || mine.SyntaxString != "#00FF00" ||
		mine.SyntaxComment != "#0000FF" || mine.Selection != "#FFFFFF" {
		t.Fatalf("令牌未装载: %+v", mine)
	}

	writeConfig(t, "[themes.bad]\nbase = \"plain\"\nsyntax_keyword = \"not-a-color\"\n")
	if _, err := AvailableThemes(); err == nil || !strings.Contains(err.Error(), "syntax_keyword") {
		t.Fatalf("非法颜色应点名报错, got %v", err)
	}
}

func TestPlainThemeHasNoSyntaxColors(t *testing.T) {
	themes, err := AvailableThemes()
	if err != nil {
		t.Fatal(err)
	}
	p := themes["plain"]
	if p.SyntaxKeyword != "" || p.SyntaxString != "" || p.SyntaxComment != "" || p.Selection != "" {
		t.Fatalf("plain 必须无色: %+v", p)
	}
}
