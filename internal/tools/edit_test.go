package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

// edit_file 主路径(#20):读过的文件 + 唯一命中的 old_string → 精准替换。
// 判定看磁盘上的文件内容与返回文案,不看内部实现。
func TestEditFileUniqueHitReplaces(t *testing.T) {
	dir := t.TempDir()
	src := "func a() {}\nfunc b() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "code.txt"}); isErr {
		t.Fatalf("前置 read_file 失败")
	}

	out, isErr := NewEditFile(dir, gate, reads).Run(context.Background(), map[string]any{
		"path": "code.txt", "old_string": "func b() {}", "new_string": "func b(n int) {}",
	})
	if isErr {
		t.Fatalf("唯一命中应成功替换, got isErr=%v out=%q", isErr, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "code.txt"))
	if err != nil || string(data) != "func a() {}\nfunc b(n int) {}\n" {
		t.Fatalf("磁盘内容应只动命中处, got err=%v content=%q", err, data)
	}
	if !strings.Contains(out, "已编辑") {
		t.Fatalf("成功文案应确认编辑, got %q", out)
	}
}

// 多命中拒(#20 防呆一):报命中次数与行号,文件一个字都不动——
// 「改哪一处」的歧义强制摊回给模型,不允许静默改错地方。
func TestEditFileMultiHitRejectedWithLineNumbers(t *testing.T) {
	dir := t.TempDir()
	src := "return nil\nfunc a() {}\nreturn nil\nfunc b() {}\nreturn nil\n"
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "code.txt"}); isErr {
		t.Fatalf("前置 read_file 失败")
	}

	out, isErr := NewEditFile(dir, gate, reads).Run(context.Background(), map[string]any{
		"path": "code.txt", "old_string": "return nil", "new_string": "return err",
	})
	if !isErr {
		t.Fatalf("多命中应拒绝, got out=%q", out)
	}
	for _, want := range []string{"命中 3 处", "行号 1, 3, 5", "加上下文重试"} {
		if !strings.Contains(out, want) {
			t.Fatalf("多命中文案缺 %q, got %q", want, out)
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, "code.txt"))
	if string(data) != src {
		t.Fatalf("拒绝后文件不应被改动, got %q", data)
	}
}

// replace_all(#20 防呆六):显式声明才批量替换——有意批量与误伤分得开,
// 多命中场景不传 replace_all 永远拒(上一测),传了才全量替换。
func TestEditFileReplaceAllExplicit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "log.txt"),
		[]byte("FIXME a\nok\nFIXME b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "log.txt"}); isErr {
		t.Fatalf("前置 read_file 失败")
	}
	out, isErr := NewEditFile(dir, gate, reads).Run(context.Background(), map[string]any{
		"path": "log.txt", "old_string": "FIXME", "new_string": "DONE", "replace_all": true,
	})
	if isErr {
		t.Fatalf("显式 replace_all 应批量替换, got isErr=%v out=%q", isErr, out)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "log.txt"))
	if string(data) != "DONE a\nok\nDONE b\n" {
		t.Fatalf("所有命中都应被替换, got %q", data)
	}
	if !strings.Contains(out, "替换 2 处") {
		t.Fatalf("成功文案应报替换次数, got %q", out)
	}
}

// not found(#20 防呆二):old_string 在文件里不存在 → 错误文案直接给下一步:
// 先 read_file 该文件,对照实际内容重试——模型拿到错误即可自纠。
func TestEditFileNotFoundPointsToRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte("only truth here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "code.txt"}); isErr {
		t.Fatalf("前置 read_file 失败")
	}
	out, isErr := NewEditFile(dir, gate, reads).Run(context.Background(), map[string]any{
		"path": "code.txt", "old_string": "only lies here", "new_string": "x",
	})
	if !isErr {
		t.Fatalf("not found 应拒绝, got out=%q", out)
	}
	for _, want := range []string{"未找到", "先 read_file code.txt"} {
		if !strings.Contains(out, want) {
			t.Fatalf("not found 文案缺 %q, got %q", want, out)
		}
	}
}

// 无意义编辑(#20 防呆三/四):old==new 是模型幻觉信号,空 old 连目标都没有,
// 都直接拒——这类调用不落盘、不污染会话历史。
func TestEditFileRejectsMeaninglessEdits(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte("stable\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "code.txt"}); isErr {
		t.Fatalf("前置 read_file 失败")
	}
	ef := NewEditFile(dir, gate, reads)
	for name, input := range map[string]map[string]any{
		"old==new": {"path": "code.txt", "old_string": "stable", "new_string": "stable"},
		"空 old":    {"path": "code.txt", "old_string": "", "new_string": "x"},
		"缺 old":    {"path": "code.txt", "new_string": "x"},
	} {
		out, isErr := ef.Run(context.Background(), input)
		if !isErr {
			t.Errorf("%s: 应拒绝, got out=%q", name, out)
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, "code.txt"))
	if string(data) != "stable\n" {
		t.Fatalf("无意义编辑不应落盘, got %q", data)
	}
}

// read-before-edit 强制(#20 防呆五,故事 21):会话没读过该文件直接拒,
// 杜绝盲改;读了之后同一调用就放行。登记簿身份是 resolve 后的绝对路径,
// 换个写法指同一个文件也算读过。nil 簿 = 什么都没读过(fail-safe)。
func TestEditFileRequiresReadFirst(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	ef := NewEditFile(dir, gate, reads)
	edit := map[string]any{"path": "code.txt", "old_string": "v1", "new_string": "v2"}

	out, isErr := ef.Run(context.Background(), edit)
	if !isErr || !strings.Contains(out, "会话未读过该文件") || !strings.Contains(out, "先 read_file") {
		t.Fatalf("未读应拒并指路 read_file, got isErr=%v out=%q", isErr, out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "code.txt")); string(data) != "v1\n" {
		t.Fatalf("未读拒绝后文件不应变, got %q", data)
	}

	if _, isErr := NewReadFileTracked(dir, gate, reads).Run(context.Background(),
		map[string]any{"path": "./code.txt"}); isErr {
		t.Fatalf("前置 read_file 失败")
	}
	if out, isErr = ef.Run(context.Background(), edit); isErr {
		t.Fatalf("读过之后应放行, got isErr=%v out=%q", isErr, out)
	}

	if out, isErr = NewEditFile(dir, gate, nil).Run(context.Background(), edit); !isErr || !strings.Contains(out, "会话未读过该文件") {
		t.Fatalf("nil 登记簿 fail-safe 应拒, got isErr=%v out=%q", isErr, out)
	}
}

// 编辑不得动文件权限(Review #9):0755 脚本不掉执行位,0600 密钥不放大。
// 写回前 stat 保住原 mode;读写间隙文件被删的极端情况下按收紧口径重建。
func TestEditFilePreservesFileMode(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "run.sh")
	secret := filepath.Join(dir, "secret.env")
	if err := os.WriteFile(script, []byte("echo hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("TOKEN=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := NewReadTracker()
	rf := NewReadFileTracked(dir, gate, reads)
	for _, p := range []string{"run.sh", "secret.env"} {
		if _, isErr := rf.Run(context.Background(), map[string]any{"path": p}); isErr {
			t.Fatalf("前置 read_file %s 失败", p)
		}
	}
	ef := NewEditFile(dir, gate, reads)
	for _, c := range []struct{ path, old, new string }{
		{"run.sh", "echo hi", "echo bye"},
		{"secret.env", "TOKEN=1", "TOKEN=2"},
	} {
		if _, isErr := ef.Run(context.Background(), map[string]any{
			"path": c.path, "old_string": c.old, "new_string": c.new,
		}); isErr {
			t.Fatalf("编辑 %s 不应失败", c.path)
		}
	}
	for name, want := range map[string]os.FileMode{"run.sh": 0o755, "secret.env": 0o600} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s 编辑后权限应保持 %o, got %o", name, want, got)
		}
	}
}

// edit_file 过权限门(#20,Action=write):plan 档一切写直接拒;
// protect_paths 命中任何档位含 yolo 都拒——禁写在 permission.Decide 一处生效,
// 工具不复制权限逻辑。拒绝文案对模型可执行(说明怎么解除)。
func TestEditFilePermissionGate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reads := NewReadTracker()
	rf := NewReadFileTracked(dir, permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil), reads)
	for _, p := range []string{"code.txt", ".git/config"} {
		if _, isErr := rf.Run(context.Background(), map[string]any{"path": p}); isErr {
			t.Fatalf("前置 read_file %s 失败", p)
		}
	}

	edit := func(path string, gate *permission.Gate) (string, bool) {
		return NewEditFile(dir, gate, reads).Run(context.Background(), map[string]any{
			"path": path, "old_string": "x", "new_string": "y",
		})
	}
	out, isErr := edit("code.txt", permission.NewGate(permission.ModePlan, permission.Rules{}, nil, nil))
	if !isErr || !strings.Contains(out, "权限拒绝") || !strings.Contains(out, "plan 档只读") {
		t.Fatalf("plan 档 edit 应权限拒绝, got isErr=%v out=%q", isErr, out)
	}
	out, isErr = edit(".git/config", permission.NewGate(permission.ModeYolo, permission.Rules{ProtectPaths: []string{".git/**"}}, nil, nil))
	if !isErr || !strings.Contains(out, "protect_paths") {
		t.Fatalf("yolo 档 protect_paths 命中也必须拒, got isErr=%v out=%q", isErr, out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "code.txt")); string(data) != "x\n" {
		t.Fatalf("权限拒绝后文件不应变, got %q", data)
	}
}
