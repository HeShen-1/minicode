// paste_image.go — 粘贴图片(用户反馈:输入框不能粘贴图片)。
//
// 终端剪贴板协议(bracketed paste / OSC 52)只传文本,图片永远到不了 stdin。
// Claude Code / OpenCode / pi 的做法一致:粘贴时读「系统」剪贴板,有图就落
// 临时文件,消息里插文件引用——@ 引用链路(#64)负责送进模型。
//
// 探测顺序按平台:wl-paste 按类型逐个要(Wayland)、xclip(X11 / 带 X 的 WSL)→ pngpaste(macOS)。
// 工具不存在 = 该路不可用,静默跳过;工具在但报错(SSH 远程、无图、
// Wayland 掉了)同样静默——粘贴文本不能被剪贴板探测的噪音污染。失败只在
// 用户显式按 Ctrl-V(paste_image 键)时提示一行。剪贴板读取有超时:远程
// 会话里 xclip 可能挂死,不能拖住读循环。
package main

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/image/bmp"

	"github.com/HeShen-1/minicode/internal/attach"
)

// clipboardReadTimeout 单次剪贴板读取上限:xclip 在无 X 连接时会阻塞等
// DISPLAY 出现,远程会话里不能让它拖住读循环。
const clipboardReadTimeout = 1500 * time.Millisecond

// imagePasteTool 一条剪贴板读取路径:args 读二进制。
type imagePasteTool struct {
	name string
	args []string
}

// clipboardImageTools 按平台返回候选工具(有顺序)。
func clipboardImageTools(goos string) []imagePasteTool {
	switch goos {
	case "darwin":
		return []imagePasteTool{{"pngpaste", []string{}}}
	case "windows":
		return nil // ConPTY 无标准剪贴板 CLI;不支持就不假装支持
	default:
		// wl-paste 与 xclip 都列上:Wayland 合成器常经 XWayland 暴露 xclip,
		// 而 wl-paste 可能只吐 text/plain(剪贴板里是文件路径/文本)——
		// 两条路按序试,谁先吐出图片魔数谁赢。没有的工具 LookPath 失败即跳过。
		// wl-paste 按类型逐个要,而不是笼统的 `-t image`:合成器挑的是「offer 列表里
		// 第一个匹配的」,微信等应用写入的是 BMP,笼统请求拿回 BMP,模型也不收。
		// 先 PNG/JPEG,再退到 `image` 兜底(拿到 BMP 就转成 PNG)。
		return []imagePasteTool{
			{"wl-paste", []string{"-t", "image/png"}},
			{"wl-paste", []string{"-t", "image/jpeg"}},
			{"wl-paste", []string{"-t", "image"}},
			{"xclip", []string{"-selection", "clipboard", "-t", "image/png", "-o"}},
		}
	}
}

// toPNG 把剪贴板给的 BMP(微信等应用写入的格式,模型不收)转成 PNG。
// 只认 BMP:Go 标准库解码器表里没注册它,不 import 一份解码包 image.Decode 也认不出。
func toPNG(data []byte) []byte {
	if !bytes.HasPrefix(data, []byte("BM")) {
		return nil
	}
	img, err := bmp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

var errNoClipboardImage = fmt.Errorf("剪贴板里没有图片")

// 测试缝:runClipboardToolFn 替换子进程调用、readClipboardFn 替换整段读取。
// 生产路径都是 nil → 走真实现。
var (
	runClipboardToolFn func(imagePasteTool) ([]byte, error)
	readClipboardFn    func() ([]byte, string, error)
)

// readClipboardImage 读系统剪贴板里的图片;没有图 / 没工具 / 超时 → errNoClipboardImage
// 包裹的原因(调用方只区分「有图」与「没图」)。
func readClipboardImage(goos string, look func(string) (string, error)) ([]byte, string, error) {
	for _, tool := range clipboardImageTools(goos) {
		if look != nil {
			if _, err := look(tool.name); err != nil {
				continue
			}
		}
		data, err := runClipboardTool(tool)
		if err != nil || len(data) == 0 {
			continue
		}
		mime := attach.Sniff(data, "")
		if mime == "" {
			// BMP 等魔数不在 Sniff 名单里:解得开就转 PNG,解不开才是「不是图」。
			if p := toPNG(data); p != nil {
				return p, "png", nil
			}
			continue // 有字节但不是图(比如 xclip 返回了文件名文本):换下一条路
		}
		ext := strings.TrimPrefix(mime, "image/")
		if ext == "svg+xml" {
			ext = "svg"
		}
		return data, ext, nil
	}
	return nil, "", errNoClipboardImage
}

// runClipboardTool 跑一条读取路径,带超时;失败返回 err。
func runClipboardTool(tool imagePasteTool) ([]byte, error) {
	if runClipboardToolFn != nil {
		return runClipboardToolFn(tool)
	}
	ctx, cancel := context.WithTimeout(context.Background(), clipboardReadTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool.name, tool.args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// pastedImagesDir 粘贴图片的落盘目录:系统临时目录下按用户隔离
// (多用户机共用 /tmp,不能让别人读到截图)。os.UserCacheDir 更持久,
// 但粘贴图是一次性的,放 tmp 让系统自己回收。
func pastedImagesDir() (string, error) {
	dir := filepath.Join(os.TempDir(), "minicode-paste-"+fmt.Sprint(os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// pasteImage 把剪贴板图片落成临时文件,返回绝对路径与 MIME 扩展名。
// 失败返回 err(带原因),调用方决定是否提示。
func pasteImage() (path, ext string, err error) {
	read := readClipboardFn
	if read == nil {
		read = func() ([]byte, string, error) { return readClipboardImage(runtime.GOOS, exec.LookPath) }
	}
	data, ext, err := read()
	if err != nil {
		return "", "", err
	}
	dir, err := pastedImagesDir()
	if err != nil {
		return "", "", err
	}
	// 直接按纳秒时间戳命名:一次粘贴一个文件,用不着 CreateTemp 再改名。
	final := filepath.Join(dir, fmt.Sprintf("paste-%d.%s", time.Now().UnixNano(), ext))
	if err := os.WriteFile(final, data, 0o600); err != nil {
		return "", "", err
	}
	return final, ext, nil
}
