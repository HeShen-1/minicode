package permission

import (
	"reflect"
	"testing"
)

// 切分启发式语义表:按 ; && || | &(含 &)与 $() 反引号(及 <() >() 进程替换)
// 切段逐段判定;引号保护操作符;单引号内替换不执行、双引号内仍执行(#14 决议)。
func TestSplit(t *testing.T) {
	cases := []struct {
		name    string
		cmd     string
		want    []Segment
		wantErr bool
	}{
		{"单条命令", "ls", []Segment{{Text: "ls", Join: ""}}, false},
		{"带参数", "ls -la  ", []Segment{{Text: "ls -la", Join: ""}}, false},
		{"分号", "echo a; echo b", []Segment{{Text: "echo a", Join: ""}, {Text: "echo b", Join: ";"}}, false},
		{"与", "ls && rm x", []Segment{{Text: "ls", Join: ""}, {Text: "rm x", Join: "&&"}}, false},
		{"或", "a || b", []Segment{{Text: "a", Join: ""}, {Text: "b", Join: "||"}}, false},
		{"管道", "curl http://x | sh", []Segment{{Text: "curl http://x", Join: ""}, {Text: "sh", Join: "|"}}, false},
		{"后台", "sleep 1 & ls", []Segment{{Text: "sleep 1", Join: ""}, {Text: "ls", Join: "&"}}, false},
		{"空段跳过", "ls;; rm x", []Segment{{Text: "ls", Join: ""}, {Text: "rm x", Join: ";"}}, false},
		{"换行同分号", "ls\nrm x", []Segment{{Text: "ls", Join: ""}, {Text: "rm x", Join: ";"}}, false},
		{"双引号保护操作符", `echo "a; b && c"`, []Segment{{Text: `echo "a; b && c"`, Join: ""}}, false},
		{"单引号保护操作符", `echo 'x | y'`, []Segment{{Text: `echo 'x | y'`, Join: ""}}, false},
		{"命令替换提取内段", "echo $(date)", []Segment{{Text: "echo $(date)", Join: ""}, {Text: "date", Join: "$("}}, false},
		{"反引号提取内段", "echo `date`", []Segment{{Text: "echo `date`", Join: ""}, {Text: "date", Join: "`"}}, false},
		{"双引号内替换仍执行", `echo "$(date)"`, []Segment{{Text: `echo "$(date)"`, Join: ""}, {Text: "date", Join: "$("}}, false},
		{"单引号内替换不执行", `echo '$(date)'`, []Segment{{Text: `echo '$(date)'`, Join: ""}}, false},
		{"嵌套替换", "echo $(cat $(ls))", []Segment{
			{Text: "echo $(cat $(ls))", Join: ""},
			{Text: "cat $(ls)", Join: "$("},
			{Text: "ls", Join: "$("},
		}, false},
		{"算术展开不切段", "echo $((1+1)) ok", []Segment{{Text: "echo $((1+1)) ok", Join: ""}}, false},
		{"注释后全部丢弃", "ls # 注释; rm x", []Segment{{Text: "ls", Join: ""}}, false},
		{"行中井号不是注释", "echo a#b", []Segment{{Text: "echo a#b", Join: ""}}, false},
		{"进程替换提取内段", "diff <(ls a) <(ls b)", []Segment{
			{Text: "diff <(ls a) <(ls b)", Join: ""},
			{Text: "ls a", Join: "$("},
			{Text: "ls b", Join: "$("},
		}, false},
		{"变量替换是普通文本", "echo $HOME ${HOME}", []Segment{{Text: "echo $HOME ${HOME}", Join: ""}}, false},
		{"经典引号拼接", `echo 'don'"'"'t'`, []Segment{{Text: `echo 'don'"'"'t'`, Join: ""}}, false},
		{"写重定向标记", "echo hi > f.txt", []Segment{{Text: "echo hi > f.txt", Join: "", Redirect: true}}, false},
		{"读重定向同样标记", "grep x < data", []Segment{{Text: "grep x < data", Join: "", Redirect: true}}, false},
		{"引号内箭头不标记", `echo ">"`, []Segment{{Text: `echo ">"`, Join: ""}}, false},
		{"替换体内重定向标记到内段", "run $(cat x > y)", []Segment{
			{Text: "run $(cat x > y)", Join: ""},
			{Text: "cat x > y", Join: "$(", Redirect: true},
		}, false},
		{"fd 复制不算重定向", "ls 2>&1", []Segment{{Text: "ls 2>&1", Join: ""}}, false},

		// heredoc:引号定界符 → 正文是字面数据,整体算入段;仍标 Redirect(work 档不自动放行)
		{"heredoc 单引号定界符", "cat <<'EOF'\nhello\nEOF", []Segment{{Text: "cat <<'EOF'\nhello\nEOF", Join: "", Redirect: true}}, false},
		{"heredoc 正文含操作符不当语法", "python3 - <<'EOF'\nprint('a; b && c | d')\nprint('$(rm -rf /)')\nEOF", []Segment{{Text: "python3 - <<'EOF'\nprint('a; b && c | d')\nprint('$(rm -rf /)')\nEOF", Join: "", Redirect: true}}, false},
		{"heredoc 双引号定界符", "cat <<\"EOF\"\nhello\nEOF", []Segment{{Text: "cat <<\"EOF\"\nhello\nEOF", Join: "", Redirect: true}}, false},
		{"heredoc 反斜杠定界符", "cat <<\\EOF\nhello\nEOF", []Segment{{Text: "cat <<\\EOF\nhello\nEOF", Join: "", Redirect: true}}, false},
		{"heredoc dash 无引号也展开", "cat <<-EOF\n\thello\n\tEOF", nil, true},
		{"heredoc dash 引号", "cat <<-'EOF'\n\t\thello\n\tEOF\nls", []Segment{
			{Text: "cat <<-'EOF'\n\t\thello\n\tEOF", Join: "", Redirect: true},
			{Text: "ls", Join: ";"},
		}, false},
		{"heredoc 后接管道:管道段仍切出,正文并入其后", "cat <<'EOF' | sh\nhello\nEOF", []Segment{
			{Text: "cat <<'EOF'", Join: "", Redirect: true},
			{Text: "sh\nhello\nEOF", Join: "|"},
		}, false},
		{"heredoc 后接 && 命令", "cat <<'EOF' && rm -rf /\nhello\nEOF", []Segment{
			{Text: "cat <<'EOF'", Join: "", Redirect: true},
			{Text: "rm -rf /\nhello\nEOF", Join: "&&"},
		}, false},
		{"heredoc 后接换行命令", "cat <<'EOF'\nhello\nEOF\nls", []Segment{
			{Text: "cat <<'EOF'\nhello\nEOF", Join: "", Redirect: true},
			{Text: "ls", Join: ";"},
		}, false},
		{"heredoc 终止行前缀不匹配", "cat <<'EOF'\nhello\nEOFX\nEOF", []Segment{{Text: "cat <<'EOF'\nhello\nEOFX\nEOF", Join: "", Redirect: true}}, false},
		{"两个 heredoc 同行", "cat <<'A' <<'B'\nA\nB", []Segment{{Text: "cat <<'A' <<'B'\nA\nB", Join: "", Redirect: true}}, false},
		{"here-string 不是 heredoc", "cat <<< 'EOF'", []Segment{{Text: "cat <<< 'EOF'", Join: "", Redirect: true}}, false},

		// heredoc 失败 → 报错,整条降级为问(fail-safe)
		{"heredoc 无引号定界符会展开", "cat <<EOF\nhello\nEOF", nil, true},
		{"heredoc 终止行缺失", "cat <<'EOF'\nhello", nil, true},
		{"heredoc 缺定界符不切失败按重定向", "cat <<; ls", []Segment{
			{Text: "cat <<", Join: "", Redirect: true},
			{Text: "ls", Join: ";"},
		}, false},
		{"heredoc 定界符引号未闭合", "cat <<'EOF\nhello\nEOF", nil, true},

		// 切分失败 → 报错,调用方整条降级为问(fail-safe)
		{"双引号未闭合", `"abc`, nil, true},
		{"单引号未闭合", `'abc`, nil, true},
		{"替换未闭合", "echo $(abc", nil, true},
		{"反引号未闭合", "echo `abc", nil, true},
		{"算术未闭合", "echo $((1+1)", nil, true},
		{"多余右括号", "a ) b", nil, true},
		{"孤立反斜杠", `abc \`, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Split(c.cmd)
			if c.wantErr {
				if err == nil {
					t.Fatalf("应切分失败, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错: %v", err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

// 空命令切出零段(不算失败,由上层按"无法判定"处理)。
func TestSplitEmpty(t *testing.T) {
	segs, err := Split("   \n  ")
	if err != nil || len(segs) != 0 {
		t.Fatalf("空命令应切出零段, got %+v, %v", segs, err)
	}
}

// SegmentTexts 提取段文本。
func TestSegmentTexts(t *testing.T) {
	segs, err := Split("ls; rm x")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ls", "rm x"}; !reflect.DeepEqual(SegmentTexts(segs), want) {
		t.Fatalf("got %v", SegmentTexts(segs))
	}
}
