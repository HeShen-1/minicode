//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"

	"github.com/HeShen-1/minicode/internal/config"
)

type cmdPTY struct {
	master *os.File
	slave  *os.File
}

func openCmdPTY(t *testing.T, cols, rows uint16) *cmdPTY {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open /dev/ptmx unavailable: %v", err)
	}
	var ptyNum uint32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCGPTN, uintptr(unsafe.Pointer(&ptyNum))); errno != 0 {
		master.Close()
		t.Fatalf("TIOCGPTN failed: %v", errno)
	}
	var unlock int32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		master.Close()
		t.Fatalf("TIOCSPTLCK failed: %v", errno)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", ptyNum), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		t.Fatalf("open /dev/pts/%d failed: %v", ptyNum, err)
	}
	ws := &unix.Winsize{Col: cols, Row: rows}
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, ws); err != nil {
		slave.Close()
		master.Close()
		t.Fatalf("TIOCSWINSZ failed: %v", err)
	}
	p := &cmdPTY{master: master, slave: slave}
	t.Cleanup(func() {
		_ = slave.Close()
		_ = master.Close()
	})
	return p
}

type syncedPTYBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedPTYBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedPTYBuf) Plain() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ansi.Strip(b.buf.String())
}

func drainCmdPTY(master *os.File, dst *syncedPTYBuf) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				_, _ = dst.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return done
}

func waitForPTYText(t *testing.T, buf *syncedPTYBuf, needle string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.Plain(), needle) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in PTY output:\n%s", needle, buf.Plain())
}

func writePTY(t *testing.T, f io.Writer, s string) {
	t.Helper()
	if _, err := io.WriteString(f, s); err != nil {
		t.Fatalf("write PTY %q: %v", s, err)
	}
}

func TestSetupCommandInteractivePTY(t *testing.T) {
	base, path := setupTestConfig(t)
	t.Setenv("MINI_AGENT_DIR", base)
	for _, key := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "DEEPSEEK_API_KEY", "GLM_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(key, "")
	}
	const secretVal = "pty-secret-never-appear"
	t.Setenv("CUSTOM_GLM_KEY", secretVal)

	// 预先写入含 [web_fetch] 和 [provider.openai] 的全局配置，验证向导合并写回不丢失其他配置节。
	writeUIHostFile(t, path, `
language = "en"
default_provider = "openai"

[web_fetch]
enabled = true
allow_hosts = ["docs.example.com"]

[provider.openai]
protocol = "openai-compat"
base_url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"
model = "gpt-5"
`)
	// 信任当前项目，并放置 glm-5.4 项目配置，验证自动发现。
	store, err := config.UserTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	writeUIHostFile(t, filepath.Join(base, ".minicode.toml"), `
[provider.glm]
model = "glm-5.4"
`)

	pty := openCmdPTY(t, 96, 24)
	var out syncedPTYBuf
	drained := drainCmdPTY(pty.master, &out)

	errCh := make(chan error, 1)
	go func() {
		cmd := newRoot()
		cmd.SetArgs([]string{"setup", "--lang", "zh"})
		cmd.SetIn(pty.slave)
		cmd.SetOut(pty.slave)
		cmd.SetErr(pty.slave)
		errCh <- cmd.Execute()
	}()

	// 第 1 步：自动发现项目配置 glm-5.4，方向键下移选中 glm 后回车进入第 2 步。
	waitForPTYText(t, &out, "已检测到：", 4*time.Second)
	waitForPTYText(t, &out, "glm [项目已配]", 4*time.Second)
	writePTY(t, pty.master, "\x1b[B") // Down arrow -> glm
	waitForPTYText(t, &out, "▸ glm [项目已配]", 4*time.Second)
	writePTY(t, pty.master, "\r") // Enter -> Step 2

	// 第 2 步：核对预填 glm-5.4，回车到 api_key_env，明文改写为 CUSTOM_GLM_KEY 并看到实时“已在环境设置”。
	waitForPTYText(t, &out, "API 密钥变量名", 4*time.Second)
	waitForPTYText(t, &out, "glm-5.4", 4*time.Second)
	writePTY(t, pty.master, "\r\r\r") // provider -> base_url -> model -> api_key_env
	writePTY(t, pty.master, "\x15")   // Ctrl+U clear GLM_API_KEY
	writePTY(t, pty.master, "CUSTOM_GLM_KEY")
	waitForPTYText(t, &out, "CUSTOM_GLM_KEY", 4*time.Second)
	waitForPTYText(t, &out, "✓ 已在环境设置", 4*time.Second)

	// 回车到语言字段，再回车保存。
	writePTY(t, pty.master, "\r\r")

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("interactive setup failed: %v\nPTY:\n%s", err, out.Plain())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for setup command to exit\nPTY:\n%s", out.Plain())
	}
	waitForPTYText(t, &out, "配置已保存", 2*time.Second)
	_ = pty.slave.Close()
	<-drained

	plain := out.Plain()
	if strings.Contains(plain, secretVal) || strings.Contains(plain, "export CUSTOM_GLM_KEY") {
		t.Fatalf("PTY output leaked secret or asked to export an already-set key:\n%s", plain)
	}
	if !strings.Contains(plain, "运行：minicode") {
		t.Fatalf("expected ready-to-run hint in PTY output:\n%s", plain)
	}

	cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime after interactive PTY setup failed: %v", err)
	}
	if cfg.Language != "zh" || cfg.Selection.Name != "glm" || cfg.Selection.Model != "glm-5.4" || cfg.Selection.APIKeyEnv != "CUSTOM_GLM_KEY" {
		t.Fatalf("unexpected saved runtime selection: lang=%q sel=%+v", cfg.Language, cfg.Selection)
	}
	if !cfg.WebFetch.Enabled || !slices.Equal(cfg.WebFetch.AllowHosts, []string{"docs.example.com"}) {
		t.Fatalf("interactive setup did not preserve [web_fetch]: %+v", cfg.WebFetch)
	}
	t.Setenv("OPENAI_API_KEY", "test-openai")
	other, err := config.LoadRuntime(base, config.RuntimeOverrides{Model: "openai"})
	if err != nil || other.Selection.Name != "openai" {
		t.Fatalf("interactive setup did not preserve [provider.openai]: sel=%+v err=%v", other.Selection, err)
	}
}

func TestSetupCommandInteractivePTYShowsExportHintWhenEnvUnset(t *testing.T) {
	base, path := setupTestConfig(t)
	t.Setenv("MINI_AGENT_DIR", base)
	for _, key := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "DEEPSEEK_API_KEY", "GLM_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(key, "")
	}

	pty := openCmdPTY(t, 84, 24)
	var out syncedPTYBuf
	drained := drainCmdPTY(pty.master, &out)

	errCh := make(chan error, 1)
	go func() {
		cmd := newRoot()
		cmd.SetArgs([]string{"setup", "--lang", "en"})
		cmd.SetIn(pty.slave)
		cmd.SetOut(pty.slave)
		cmd.SetErr(pty.slave)
		errCh <- cmd.Execute()
	}()

	waitForPTYText(t, &out, "Select a model provider", 4*time.Second)
	writePTY(t, pty.master, "\x1b[B") // Down -> openai
	waitForPTYText(t, &out, "▸ openai", 4*time.Second)
	writePTY(t, pty.master, "\r") // Step 2
	waitForPTYText(t, &out, "OPENAI_API_KEY", 4*time.Second)
	waitForPTYText(t, &out, "○ not set in environment", 4*time.Second)
	writePTY(t, pty.master, "\x13") // Ctrl+S immediate save

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("interactive setup failed: %v\nPTY:\n%s", err, out.Plain())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for setup command to exit\nPTY:\n%s", out.Plain())
	}
	waitForPTYText(t, &out, `export OPENAI_API_KEY="..."`, 2*time.Second)
	_ = pty.slave.Close()
	<-drained

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected config written at %s: %v", path, err)
	}
}

func TestFirstRunSetupRouting(t *testing.T) {
	const childBinary = "MINICODE_FIRST_RUN_TEST_BINARY"
	if os.Getenv(childBinary) != "" {
		os.Args = append(os.Args[:1], os.Args[slices.Index(os.Args, "--")+1:]...)
		main()
		return
	}
	for _, tc := range []struct {
		name, input, prompt string
		args                []string
		configured, envKey  bool
	}{
		{name: "skip", input: "s", prompt: "Skip setup"},
		{name: "EOF", args: []string{"--lang=zh"}, input: "\x04", prompt: "跳过设置"},
		{name: "existing config", configured: true},
		{name: "existing key", envKey: true},
		{name: "short print", args: []string{"-p", "hi"}},
		{name: "long print", args: []string{"--print", "hi"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, path := setupTestConfig(t)
			t.Setenv("MINI_AGENT_DIR", base)
			t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
			for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "DEEPSEEK_API_KEY", "GLM_API_KEY", "OPENROUTER_API_KEY"} {
				t.Setenv(key, "")
			}
			if tc.configured {
				writeUIHostFile(t, path, `language = "en"`)
			}
			if tc.envKey {
				t.Setenv("OPENAI_API_KEY", "local-test-key")
			}

			pty := openCmdPTY(t, 90, 24)
			var out syncedPTYBuf
			drained := drainCmdPTY(pty.master, &out)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmdArgs := append([]string{"-test.run=^TestFirstRunSetupRouting$", "--"}, tc.args...)
			cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
			cmd.Env = append(os.Environ(), childBinary+"=1")
			cmd.Stdin = pty.slave
			cmd.Stdout = pty.slave
			cmd.Stderr = pty.slave
			if err := cmd.Start(); err != nil {
				t.Fatalf("start child: %v", err)
			}
			_ = pty.slave.Close()

			if tc.prompt != "" {
				waitForPTYText(t, &out, tc.prompt, 4*time.Second)
				writePTY(t, pty.master, tc.input)
			}

			err := cmd.Wait()
			_ = pty.master.Close()
			<-drained

			var exit *exec.ExitError
			text := out.Plain()
			missingKey := strings.Index(text, "missing API key")
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || missingKey < 0 {
				t.Fatalf("expected normal missing-key diagnostic, got %v:\n%s", err, text)
			}
			if tc.prompt != "" {
				if offer := strings.Index(text, tc.prompt); offer < 0 || offer > missingKey {
					t.Fatalf("expected %q before the runtime diagnostic:\n%s", tc.prompt, text)
				}
			} else if strings.Contains(text, "Select a model provider") || strings.Contains(text, "选择模型供应商") || strings.Contains(text, "Choose a model provider") {
				t.Fatalf("unexpected setup prompt:\n%s", text)
			}
			if !tc.configured {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected config creation: %v", err)
				}
			}
		})
	}
}
