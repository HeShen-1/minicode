package main

import (
	"bytes"
	"errors"
	"image"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/theme"
	"golang.org/x/image/bmp"
)

// 剪贴板探测:按序试工具;有字节但不是图(文本路径)→ 换下一条;全失败 → errNoClipboardImage。
func TestReadClipboardImageFallback(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nxxxx")
	jpg := []byte("\xff\xd8\xff\xe0xxxx")
	bmp := testBMP(t)
	cases := []struct {
		name   string
		tools  map[string][]byte // 工具名 → 输出(nil = 工具报错)
		absent []string          // LookPath 找不到的
		goos   string
		want   []byte // 期望原样返回;nil 且 !fail = 期望转码后的 PNG
		ext    string
		fail   bool
	}{
		{name: "wayland 首选命中", goos: "linux", tools: map[string][]byte{"wl-paste": png}, want: png, ext: "png"},
		{name: "wl-paste 返回文本(不是图)→ xclip 兜底", goos: "linux",
			tools: map[string][]byte{"wl-paste": []byte("hello"), "xclip": jpg}, want: jpg, ext: "jpeg"},
		{name: "wl-paste 不在 → xclip", goos: "linux", absent: []string{"wl-paste"},
			tools: map[string][]byte{"xclip": png}, want: png, ext: "png"},
		{name: "全部失败", goos: "linux", tools: map[string][]byte{"wl-paste": nil, "xclip": nil}, fail: true},
		// 微信写入的是 BMP:按类型的两条路都报错,`image` 兜底拿到 BMP → 转 PNG。
		{name: "wl-paste 兜底拿到 BMP → 转 PNG", goos: "linux",
			tools: map[string][]byte{"wl-paste|-t image/png": nil, "wl-paste|-t image/jpeg": nil, "wl-paste|-t image": bmp}, ext: "png"},
		{name: "macOS pngpaste", goos: "darwin", tools: map[string][]byte{"pngpaste": png}, want: png, ext: "png"},
		{name: "windows 不支持", goos: "windows", fail: true},
	}
	// linux 分支按 WAYLAND_DISPLAY 决定顺序;两种顺序都覆盖。
	for _, wd := range []string{"wayland-0", ""} {
		t.Setenv("WAYLAND_DISPLAY", wd)
		for _, tc := range cases {
			t.Run(tc.name+"/"+wd, func(t *testing.T) {
				if tc.goos != "linux" && wd != "" {
					t.Skip() // 非 linux 用例只跑一轮
				}
				orig := runClipboardToolFn
				runClipboardToolFn = func(tool imagePasteTool) ([]byte, error) {
					out, ok := tc.tools[tool.name+"|"+strings.Join(tool.args, " ")]
					if !ok {
						out, ok = tc.tools[tool.name]
					}
					if !ok || out == nil {
						return nil, errors.New("exit status 1")
					}
					return out, nil
				}
				defer func() { runClipboardToolFn = orig }()
				look := func(name string) (string, error) {
					for _, a := range tc.absent {
						if a == name {
							return "", errors.New("not found")
						}
					}
					return name, nil
				}
				data, ext, _, err := readClipboardImage(tc.goos, look)
				if tc.fail {
					if !errors.Is(err, errNoClipboardImage) {
						t.Fatalf("应报 errNoClipboardImage, got %v", err)
					}
					return
				}
				if err != nil || !bytes.Equal(data, tc.want) || ext != tc.ext {
					if tc.want == nil && err == nil {
						if ext != tc.ext || !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
							t.Fatalf("BMP 应转成 PNG: ext=%s head=%q", ext, data[:min(len(data), 8)])
						}
						return
					}
					t.Fatalf("got %q ext=%s err=%v, want %q ext=%s", data, ext, err, tc.want, tc.ext)
				}
			})
		}
	}
}

// 落盘:文件在用户私有目录、权限 0600、扩展名按魔数;失败路径不落残文件。
func TestPasteImageWritesFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	orig := readClipboardFn
	readClipboardFn = func() ([]byte, string, string, error) { return []byte("\x89PNG\r\n\x1a\nzz"), "png", "", nil }
	defer func() { readClipboardFn = orig }()

	path, ext, _, err := pasteImage()
	if err != nil || ext != "png" {
		t.Fatalf("pasteImage: ext=%s err=%v", ext, err)
	}
	if filepath.Dir(path) != filepath.Join(tmp, "minicode-paste-"+itoa(os.Getuid())) {
		t.Fatalf("应落在私有目录: %s", path)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("文件权限应 0600: %v %v", st, err)
	}
	if !strings.HasSuffix(path, ".png") {
		t.Fatalf("扩展名: %s", path)
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("目录权限应 0700: %v %v", dir, err)
	}

	readClipboardFn = func() ([]byte, string, string, error) { return nil, "", "", errNoClipboardImage }
	if _, _, _, err := pasteImage(); !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("无图应原样透传错误: %v", err)
	}
}

// 内容去重(实机反馈:同一张图粘两次落两个文件):同字节 → 同路径、不新建;
// 不同字节 → 不同文件。
func TestPasteImageDedupByContent(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	orig := readClipboardFn
	defer func() { readClipboardFn = orig }()
	img := []byte("\x89PNG\r\n\x1a\nzz")
	readClipboardFn = func() ([]byte, string, string, error) { return img, "png", "", nil }
	a, _, _, err := pasteImage()
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, err := pasteImage()
	if err != nil {
		t.Fatal(err)
	}
	readClipboardFn = func() ([]byte, string, string, error) { return append(append([]byte{}, img...), 1), "png", "", nil }
	c, _, _, err := pasteImage()
	if err != nil {
		t.Fatal(err)
	}
	if a != b || a == c {
		t.Fatalf("同内容应同路径、异内容应异路径: a=%s b=%s c=%s", a, b, c)
	}
	if n := len(globPNG(t, filepath.Dir(a))); n != 2 {
		t.Fatalf("应只落 2 个文件, got %d", n)
	}
}

func globPNG(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.png"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// uri-list 兜底:位图探测全落空后读 text/uri-list,首条是本地图片文件就返回字节;
// 非图片扩展名 / 非 file 方案 / 目录 / 文件不存在 → 仍报 errNoClipboardImage。
func TestReadClipboardImageURIList(t *testing.T) {
	tmp := t.TempDir()
	img := filepath.Join(tmp, "粘贴的图像 (14).png") // 原路径带空格+中文
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nzz"), 0o600); err != nil {
		t.Fatal(err)
	}
	goFile := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(goFile, []byte("package main"), 0o600); err != nil {
		t.Fatal(err)
	}
	uri := func(p string) string { return "file://" + (&url.URL{Path: p}).EscapedPath() + "\r\n" }
	look := func(string) (string, error) { return "", nil } // wl-paste 在:位图路径靠 mock 落空

	cases := []struct {
		name string
		uri  string // uri-list 内容;"" = 工具报错
		fail bool
		ext  string
	}{
		{name: "本地图片 → 读出字节", uri: uri(img), ext: "png"},
		{name: "注释行 + 多条取首条", uri: "# comment\r\n" + uri(img) + uri(img), ext: "png"},
		{name: "非图片扩展名不认", uri: uri(goFile), fail: true},
		{name: "非 file 方案不认", uri: "https://example.com/a.png\r\n", fail: true},
		{name: "文件不存在", uri: uri(filepath.Join(tmp, "nope.png")), fail: true},
		{name: "目录不认", uri: uri(tmp + "/"), fail: true},
		{name: "空内容", uri: "\r\n", fail: true},
		{name: "工具报错", uri: "", fail: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := runClipboardToolFn
			runClipboardToolFn = func(tool imagePasteTool) ([]byte, error) {
				if tool.name != "wl-paste" || strings.Join(tool.args, " ") != "-t text/uri-list" {
					return nil, errors.New("exit status 1") // 位图路径全部落空
				}
				if tc.uri == "" {
					return nil, errors.New("exit status 1")
				}
				return []byte(tc.uri), nil
			}
			defer func() { runClipboardToolFn = orig }()
			data, ext, _, err := readClipboardImage("linux", look)
			if tc.fail {
				if !errors.Is(err, errNoClipboardImage) {
					t.Fatalf("应报 errNoClipboardImage, got %v", err)
				}
				return
			}
			if err != nil || ext != tc.ext || !bytes.HasPrefix(data, []byte("\x89PNG")) {
				t.Fatalf("got %q ext=%s err=%v", data, ext, err)
			}
		})
	}
	// windows 没有 uri-list 读取路径:不能因此 panic。
	t.Setenv("WAYLAND_DISPLAY", "")
	if _, _, _, err := readClipboardImage("windows", look); !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("windows 应报 errNoClipboardImage: %v", err)
	}
}

// testBMP 现编一张 2x2 的 BMP,模拟微信写入剪贴板的字节。
func testBMP(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := bmp.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// parser:auto 档粘贴开始先出 evPasteImage 再收文本;off/key 档不出;
// Ctrl-V 在 off 档被吞,其余档出事件且 Text=key(显式,失败要提示)。
func TestParserPasteImageEvents(t *testing.T) {
	newP := func(mode string) *inputParser {
		p := newInputParser()
		p.SetPasteImage(mode)
		return p
	}
	evs := feedAll(t, newP(config.PasteImageAuto), "hi\x1b[200~abc\x1b[201~")
	if len(evs) != 4 || evs[2].Kind != evPasteImage || evs[3].Kind != evEcho || evs[3].Text != "abc" {
		t.Fatalf("auto 档应在粘贴开始时出 evPasteImage: %+v", evs)
	}
	if evs := feedAll(t, newP(config.PasteImageKey), "\x1b[200~abc\x1b[201~"); len(evs) != 1 || evs[0].Kind != evEcho {
		t.Fatalf("key 档粘贴文本不该出 evPasteImage: %+v", evs)
	}
	if evs := feedAll(t, newP(config.PasteImageOff), "\x16"); len(evs) != 0 {
		t.Fatalf("off 档 Ctrl-V 应被吞: %+v", evs)
	}
	for _, mode := range []string{config.PasteImageKey, config.PasteImageAuto} {
		evs := feedAll(t, newP(mode), "\x16")
		if len(evs) != 1 || evs[0].Kind != evPasteImage || evs[0].Text != "key" {
			t.Fatalf("%s 档 Ctrl-V 应出显式 evPasteImage: %+v", mode, evs)
		}
	}
}

// dispatch:剪贴板有图 → @绝对路径 插进缓冲(前面有空格隔开已有文字);
// 没图:auto 档静默、文本粘贴照常;显式键提示一行。
func TestDispatchPasteImage(t *testing.T) {
	newSrc := func(mode string, fn func() (string, string, string, error)) *lineSource {
		src := newDispatchSrc()
		src.parser.SetPasteImage(mode)
		src.parser.pasteImageFn = fn
		return src
	}
	ok := func() (string, string, string, error) { return "/tmp/minicode-paste-7/paste-1.png", "png", "", nil }
	no := func() (string, string, string, error) { return "", "", "", errNoClipboardImage }

	// 有图:先敲字,再 Ctrl-V,再 Enter。lines 无缓冲:收行放 goroutine。
	src := newSrc(config.PasteImageKey, ok)
	src.dispatch(feedAll(t, src.parser, "看"))
	lineCh := make(chan string, 1)
	go func() { lineCh <- <-src.lines }()
	src.dispatch(feedAll(t, src.parser, "\x16\r"))
	select {
	case line := <-lineCh:
		if line != "看 @/tmp/minicode-paste-7/paste-1.png" {
			t.Fatalf("应插入 @引用: %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到提交行")
	}

	// auto 档 + 没图:粘贴文本照常进缓冲,无提示、无多余字节。
	var out bytes.Buffer
	src = newSrc(config.PasteImageAuto, no)
	src.out = &out
	lineCh = make(chan string, 1)
	go func() { lineCh <- <-src.lines }()
	src.dispatch(feedAll(t, src.parser, "\x1b[200~plain\x1b[201~\r"))
	select {
	case line := <-lineCh:
		if line != "plain" {
			t.Fatalf("没图时文本粘贴应照常: %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到提交行")
	}
	if strings.Contains(out.String(), "剪贴板") {
		t.Fatalf("auto 档没图不该提示: %q", out.String())
	}

	// 显式键 + 没图:提示一行(提示走框在场分支,与非 TTY 不打印的契约一致),缓冲不动。
	out.Reset()
	src = newSrc(config.PasteImageKey, no)
	src.out = &out
	src.box = newInputBox(&out, func() int { return 80 })
	src.box.DrawPrompt(theme.Spectrum(), "")
	out.Reset() // 只看提示:DrawPrompt 的入场画不算
	src.dispatch(feedAll(t, src.parser, "\x16"))
	if !strings.Contains(out.String(), "剪贴板里没有图片") {
		t.Fatalf("显式键没图应提示: %q", out.String())
	}
	if src.parser.Text() != "" {
		t.Fatalf("缓冲不该变: %q", src.parser.Text())
	}
}

// @ 引用粘贴图片:沙箱外但落在粘贴目录 → 放行并走图片分支;
// 借粘贴目录做 ../ 穿越 → 仍被沙箱拒绝(路径原样留给模型)。
func TestAtRefPastedImageSandboxExempt(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir := filepath.Join(tmp, "minicode-paste-"+itoa(os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "paste-9.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nzz"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", base)

	msg, atts := expandAtMessageCfg("看 @"+img, base, 32, func(abs, rel string) (string, *llm.ImageData) {
		return "[image: ok]", nil
	})
	if len(atts) != 1 || atts[0].Content != "[image: ok]" {
		t.Fatalf("粘贴目录图片应放行并走图片分支: msg=%q atts=%+v", msg, atts)
	}

	// 穿越:paste 目录外的文件即使写成 ../ 形式也要被拒。
	outside := filepath.Join(tmp, "evil.png")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	traversal := dir + "/../evil.png"
	_, atts = expandAtMessageCfg("看 @"+traversal, base, 32, nil)
	if len(atts) != 0 {
		t.Fatalf("穿越到粘贴目录外应被拒: %+v", atts)
	}
}

// 回归:终端一次 read 送达 "\x16\r"(Ctrl-V 与 Enter 同批)——解析期 evLine 不能
// 提前定型,否则 @ 引用落在已清空的缓冲里、提交行丢了图片(#64)。
func TestDispatchPasteImageSameBatchAsEnter(t *testing.T) {
	ok := func() (string, string, string, error) { return "/tmp/minicode-paste-7/paste-2.png", "png", "", nil }
	for _, mode := range []string{config.PasteImageKey, config.PasteImageAuto} {
		src := newDispatchSrc()
		src.parser.SetPasteImage(mode)
		src.parser.pasteImageFn = ok
		src.dispatch(feedAll(t, src.parser, "看"))
		in := "\x16\r"
		if mode == config.PasteImageAuto { // auto 档:粘贴标记探图,紧跟换行提交
			in = "\x1b[200~\x1b[201~\r"
		}
		lineCh := make(chan string, 1)
		go func() { lineCh <- <-src.lines }()
		src.dispatch(feedAll(t, src.parser, in))
		select {
		case line := <-lineCh:
			want := "看 @/tmp/minicode-paste-7/paste-2.png"
			if line != want {
				t.Fatalf("%s 档同批提交应带 @ 引用: %q(要 %q)", mode, line, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("未收到提交行")
		}
	}
	// 图片事件已全部派发:之后的 Enter 恢复即时定型(held 不残留)。
	src := newDispatchSrc()
	src.parser.SetPasteImage(config.PasteImageKey)
	src.parser.pasteImageFn = func() (string, string, string, error) { return "", "", "", errNoClipboardImage }
	src.dispatch(feedAll(t, src.parser, "\x16"))
	if evs := feedAll(t, src.parser, "x\r"); len(evs) != 2 || evs[1].Kind != evLine || evs[1].held ||
		evs[1].Text != "x" {
		t.Fatalf("图片事件派发后 Enter 应回到即时定型: %+v", evs)
	}
}

// 回归(实机反馈 #64):文件管理器里「复制图片文件」→ 剪贴板同时有位图与
// text/uri-list,终端把路径当文本粘进来,输入框里出现
// 「@/tmp/…paste-N.png/home/river/下载/粘贴的图像 (14).png」两份引用。
// 读取链路带回 srcPath,PasteImage 把光标前紧邻的那段路径文本删掉。
func TestDispatchPasteImageDropsSourcePathText(t *testing.T) {
	src := "/home/river/下载/粘贴的图像 (14).png"
	ok := func(s string) func() (string, string, string, error) {
		return func() (string, string, string, error) { return "/tmp/minicode-paste-7/paste-3.png", "png", s, nil }
	}
	want := "看 @/tmp/minicode-paste-7/paste-3.png"
	uri := "file://" + (&url.URL{Path: src}).EscapedPath()
	for _, tc := range []struct{ name, pasted, srcPath, want string }{
		{"裸路径", src, src, want},
		{"file:// 形态", uri, src, want},
		{"路径前粘了别的字(x 保留,路径删)", "x" + src, src, "看x @/tmp/minicode-paste-7/paste-3.png"},
		{"路径不紧邻光标(srcPath 与粘贴文本不符)不动", "plain", src, "看plain @/tmp/minicode-paste-7/paste-3.png"},
		{"位图粘贴(srcPath 空)文本照常", "plain", "", "看plain @/tmp/minicode-paste-7/paste-3.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDispatchSrc()
			s.parser.SetPasteImage(config.PasteImageAuto)
			s.parser.pasteImageFn = ok(tc.srcPath)
			s.dispatch(feedAll(t, s.parser, "看"))
			lineCh := make(chan string, 1)
			go func() { lineCh <- <-s.lines }()
			s.dispatch(feedAll(t, s.parser, "\x1b[200~"+tc.pasted+"\x1b[201~\r"))
			select {
			case line := <-lineCh:
				if line != tc.want {
					t.Fatalf("got %q, want %q", line, tc.want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("未收到提交行")
			}
		})
	}
}
