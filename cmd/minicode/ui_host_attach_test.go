package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/ui"
)

func TestUIHostImageAttachmentEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.SetRGBA(0, 0, color.RGBA{12, 34, 56, 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	inputPNG := pngBuf.Bytes()

	var seenImageURL atomic.Value
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		var parts []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if err := json.Unmarshal(last.Content, &parts); err == nil {
			for _, p := range parts {
				if p.Type == "image_url" && p.ImageURL != nil {
					seenImageURL.Store(p.ImageURL.URL)
				}
			}
		}
		writeUISSE(w, "image-received", "stop", nil)
	}))
	defer mock.Close()

	base := setupUIHostConfig(t, mock.URL)
	path, err := config.GlobalConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	global, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeUIHostFile(t, path, string(global)+"\n[attachments]\nmax_edge = 4\n")
	shotPath := filepath.Join(base, "shot.png")
	if err := os.WriteFile(shotPath, inputPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, inputPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	engine, opts, _ := openUIHost(t, "--lang=en")
	defer engine.Close()
	if opts.PasteImage == nil || opts.AttachFile == nil {
		t.Fatal("host did not wire PasteImage/AttachFile callbacks")
	}
	for _, bad := range []string{"~", "../outside.png", outside} {
		if _, err := opts.AttachFile(ctx, bad); err == nil {
			t.Fatalf("AttachFile unexpectedly allowed %q", bad)
		}
	}

	input, keys := io.Pipe()
	defer keys.Close()
	var output uiHostOutput
	opts.Input, opts.Output = input, &output
	opts.InitialWidth, opts.InitialHeight = 100, 24

	done := make(chan struct{})
	var uiErr error
	go func() {
		uiErr = ui.Run(ctx, opts)
		close(done)
	}()
	defer func() {
		cancel()
		_ = keys.Close()
		<-done
	}()

	waitText := func(from int, want string) {
		t.Helper()
		for {
			if strings.Contains(output.since(from), want) {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %q, saw %q", want, output.since(from))
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	waitText(0, "ready")
	mark := output.mark()
	_, _ = io.WriteString(keys, "/attach shot.png\r")
	waitText(mark, "shot.png")
	mark = output.mark()
	_, _ = io.WriteString(keys, "describe shot\r")
	waitText(mark, "image-received")
	waitText(mark, "ready")
	_, _ = io.WriteString(keys, "/exit\r")
	select {
	case <-done:
		if uiErr != nil {
			t.Fatalf("/exit returned %v", uiErr)
		}
	case <-ctx.Done():
		t.Fatal("/exit did not return")
	}

	gotURL, _ := seenImageURL.Load().(string)
	encoded, ok := strings.CutPrefix(gotURL, "data:image/png;base64,")
	if !ok {
		t.Fatalf("HTTP LLM request missing attached PNG image_url, got %q", gotURL)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	dimensions, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil || dimensions.Width != 4 || dimensions.Height != 4 {
		t.Fatalf("attached image must honor configured max_edge=4, got %+v, %v", dimensions, err)
	}

	jsonlPath, err := sessions.FindAuditSession(sessions.Dir(), base, engine.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	rawJSONL, err := os.ReadFile(jsonlPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawJSONL, []byte(encoded)) {
		t.Fatal("JSONL bloated with inline base64 image instead of sidecar ref")
	}
	sum := sha256.Sum256(pngBytes)
	sidecarName := hex.EncodeToString(sum[:]) + ".bin"
	if !bytes.Contains(rawJSONL, []byte(sidecarName)) {
		t.Fatalf("JSONL missing sidecar ref %q", sidecarName)
	}
	sidecarBytes, err := os.ReadFile(filepath.Join(filepath.Dir(jsonlPath), "attachments", sidecarName))
	if err != nil || !bytes.Equal(sidecarBytes, pngBytes) {
		t.Fatalf("sidecar file mismatch: err=%v len=%d want=%d", err, len(sidecarBytes), len(pngBytes))
	}
	report, err := readInspection(sessions.Dir(), base, engine.SessionID(), 1)
	if err != nil || len(report.Requests) != 1 || len(report.Requests[0].AttachmentBytes) != 1 || report.Requests[0].AttachmentBytes[0] != int64(len(pngBytes)) {
		t.Fatalf("inspect attachment audit mismatch: err=%v reqs=%+v", err, report.Requests)
	}
}
