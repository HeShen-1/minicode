package permission

import "testing"

// gitignore 风格 glob 语义表(保护 glob 的判定口径,单测钉死)。
func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		// 含 "/":整条相对路径匹配
		{".git/**", ".git/config", true},
		{".git/**", ".git/hooks/pre-commit", true},
		{".git/**", ".gitignore", false}, // 不同段,不误伤
		{".git/**", "src/.git/config", false},
		{"secrets/**", "secrets/a/b.txt", true},
		{"secrets/*", "secrets/a.txt", true},
		{"secrets/*", "secrets/a/b.txt", false}, // * 不跨段
		{"a/**/b", "a/b", true},                 // ** 可吞零层
		{"a/**/b", "a/x/y/b", true},
		{"**/node_modules/**", "web/node_modules/pkg/x.js", true},
		{"**/node_modules/**", "node_modules/x.js", true},

		// 不含 "/":任意段边界后缀命中(gitignore 基名规则)
		{"*.env", "prod.env", true},
		{"*.env", "secrets/prod.env", true},
		{"*.env", "prod.env.bak", false},
		{"build", "build", true},
		{"build", "a/build", true},
		{"build", "builder", false},

		// 段内通配与字符类
		{"test-?.txt", "test-1.txt", true},
		{"test-?.txt", "test-12.txt", false},
		{"[abc].txt", "b.txt", true},
		{"[a-c].txt", "b.txt", true},
		{"[!abc].txt", "d.txt", true},
		{"[!abc].txt", "a.txt", false},

		// 尾随 "/" = 目录内容
		{"build/", "build/out.o", true},
		{"build/", "build", false},

		// 绝对路径模式只对绝对路径生效
		{"/etc/**", "/etc/passwd", true},
	}
	for _, c := range cases {
		if got := GlobMatch(c.pattern, c.path); got != c.want {
			t.Errorf("GlobMatch(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

// 非法 glob(未闭合字符类)在加载期显式报错,不让半残模式悄悄匹配不到。
func TestValidateGlob(t *testing.T) {
	if err := ValidateGlob(".git/**"); err != nil {
		t.Fatalf("合法模式不应报错: %v", err)
	}
	if err := ValidateGlob("[unclosed"); err == nil {
		t.Fatalf("未闭合字符类必须报错")
	}
}

// protect_paths 命中 → 拒写:任何档位含 yolo 与 plan 都拒;读不受影响(读默认全开)。
func TestDecideProtectPathsDeniesWriteInAllModes(t *testing.T) {
	rules := Rules{ProtectPaths: []string{".git/**", "*.env"}}
	for _, mode := range []Mode{ModeDefault, ModeWork, ModePlan, ModeYolo} {
		req := Request{Tool: "write_file", Action: ActionWrite, RelPath: ".git/config", AbsPath: "/w/.git/config"}
		if d := Decide(mode, rules, req); d != Deny {
			t.Fatalf("mode=%s protect_paths 命中必须拒写, got %s", mode, d)
		}
		req2 := Request{Tool: "write_file", Action: ActionWrite, RelPath: "secrets/prod.env", AbsPath: "/w/secrets/prod.env"}
		if d := Decide(mode, rules, req2); d != Deny {
			t.Fatalf("mode=%s 无斜杠规则应按段后缀命中拒写, got %s", mode, d)
		}
		req3 := Request{Tool: "read_file", Action: ActionRead, RelPath: ".git/config", AbsPath: "/w/.git/config"}
		if d := Decide(mode, rules, req3); d != Allow {
			t.Fatalf("mode=%s 保护规则不拦读, got %s", mode, d)
		}
	}
	// 边界不误伤:.gitignore 不命中 .git/**;work 档正常放行
	req := Request{Tool: "write_file", Action: ActionWrite, RelPath: ".gitignore", AbsPath: "/w/.gitignore"}
	if d := Decide(ModeWork, rules, req); d != Allow {
		t.Fatalf(".gitignore 不应命中 .git/**, got %s", d)
	}
}

// 绝对路径的 protect 规则用 AbsPath 匹配;相对规则用 RelPath。
func TestDecideProtectAbsolutePathPattern(t *testing.T) {
	rules := Rules{ProtectPaths: []string{"/etc/**"}}
	req := Request{Tool: "write_file", Action: ActionWrite, RelPath: "passwd", AbsPath: "/etc/passwd"}
	if d := Decide(ModeYolo, rules, req); d != Deny {
		t.Fatalf("绝对模式应命中拒写, got %s", d)
	}
}
