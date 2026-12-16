package runner

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/textcut"
)

const maxWorkspaceText = 1 << 20
const maxReferenceContext = 32 << 10

var referenceRange = regexp.MustCompile(`[:#]L([0-9]+)(?:-L?([0-9]+))?$`)

func expandReferences(base, prompt string) string {
	if !strings.Contains(prompt, "@") {
		return prompt
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return prompt
	}
	defer root.Close()
	var appended strings.Builder
	seen := make(map[string]bool)
	for word := range strings.FieldsSeq(prompt) {
		word = strings.TrimLeft(word, "([{「（")
		if !strings.HasPrefix(word, "@") || appended.Len() >= maxReferenceContext {
			continue
		}
		ref := strings.TrimRight(word[1:], ",;!?)]}，。；！？）」")
		if seen[ref] {
			continue
		}
		seen[ref] = true
		path, from, to := ref, 0, 0
		if m := referenceRange.FindStringSubmatchIndex(ref); m != nil {
			path = ref[:m[0]]
			from, err = strconv.Atoi(ref[m[2]:m[3]])
			if err != nil || from < 1 {
				continue
			}
			to = from
			if m[4] >= 0 {
				to, err = strconv.Atoi(ref[m[4]:m[5]])
				if err != nil || to < from {
					continue
				}
			}
		}
		// os.Root 约束最终打开的文件，路径检查后被改指的链接也不能逃出工作区。
		if !filepath.IsLocal(path) || strings.Contains(path, ":") ||
			strings.IndexFunc(path, unicode.IsControl) >= 0 {
			continue
		}
		text, err := readWorkspaceText(root, path)
		if err != nil {
			continue
		}
		if from > 0 {
			lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
			if from > len(lines) {
				continue
			}
			text = strings.Join(lines[from-1:min(to, len(lines))], "\n")
		}
		head, tail := fmt.Sprintf("\n\n<file %q>\n", ref), "\n</file>"
		room := maxReferenceContext - appended.Len() - len(head) - len(tail)
		if room <= 0 {
			continue
		}
		if len(text) > room {
			const notice = "\n[File reference truncated]"
			if room <= len(notice) {
				continue
			}
			text = textcut.Cut(text, room-len(notice)) + notice
		}
		appended.WriteString(head + text + tail)
	}
	return prompt + appended.String()
}

func readWorkspaceText(root *os.Root, path string) (string, error) {
	info, err := root.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxWorkspaceText {
		return "", fmt.Errorf("unsupported file type or size")
	}
	f, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxWorkspaceText+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxWorkspaceText || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", fmt.Errorf("unsupported file contents")
	}
	return string(data), nil
}
