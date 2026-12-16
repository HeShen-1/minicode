package sessions

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/HeShen-1/minicode/internal/llm"
)

const maxAttachmentBytes = 64 << 20

// AttachmentRef associates a content-addressed sidecar with a message block.
// 单条 message 事件的消息索引恒为零。
type AttachmentRef struct {
	Ref       string `json:"ref"`
	MediaType string `json:"media_type"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
	Message   int    `json:"message_index,omitempty"`
	Block     int    `json:"block_index,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Name      string `json:"name,omitempty"`
}

func externalizeImages(dir string, ev *event) error {
	messages := slices.Clone(ev.Messages)
	if ev.Message != nil {
		messages = []llm.Message{*ev.Message}
	}
	for i := range messages {
		for j, block := range messages[i].Blocks {
			if block.Type != llm.BlockImage || block.Image == nil {
				continue
			}
			image := block.Image
			if base64.StdEncoding.DecodedLen(len(image.Base64)) > maxAttachmentBytes+2 {
				return errors.New("image exceeds the session attachment size limit")
			}
			data, err := base64.StdEncoding.DecodeString(image.Base64)
			if err != nil {
				return fmt.Errorf("decode session image: %w", err)
			}
			if len(data) > maxAttachmentBytes {
				return errors.New("image exceeds the session attachment size limit")
			}
			hash := sha256.Sum256(data)
			sum := hex.EncodeToString(hash[:])
			ref := AttachmentRef{Ref: sum + ".bin", MediaType: image.MIME, Bytes: len(data), SHA256: sum,
				Message: i, Block: j, Width: image.Width, Height: image.Height, Name: image.Name}
			if err := storeAttachment(dir, ref.Ref, data); err != nil {
				return err
			}
			if len(ev.Attachments) == 0 || ev.Attachments[len(ev.Attachments)-1].Message != i {
				messages[i].Blocks = slices.Clone(messages[i].Blocks)
			}
			messages[i].Blocks[j].Image = nil
			ev.Attachments = append(ev.Attachments, ref)
		}
	}
	if ev.Message != nil {
		ev.Message = &messages[0]
	} else {
		ev.Messages = messages
	}
	return nil
}

func storeAttachment(dir, ref string, data []byte) error {
	dir = filepath.Join(dir, "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("attachment directory is not a real directory: %s", dir)
	}
	dest := filepath.Join(dir, ref)
	if info, err := os.Lstat(dest); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
		return nil
	}
	// 先持久化完整数据，再原子发布。并发写入同一哈希的内容相同。
	f, err := os.CreateTemp(dir, ".attachment-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), dest); err != nil {
		return err
	}
	// Windows 支持文件 FlushFileBuffers，目录句柄没有对应的 fsync。
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func restoreImages(root *os.Root, ev *event, warn func(error)) {
	messages := ev.Messages
	if ev.Message != nil {
		messages = []llm.Message{*ev.Message}
	}
	for _, ref := range ev.Attachments {
		if ref.Message < 0 || ref.Message >= len(messages) || ref.Block < 0 || ref.Block >= len(messages[ref.Message].Blocks) {
			warn(errors.New("invalid attachment block position"))
			continue
		}
		block := &messages[ref.Message].Blocks[ref.Block]
		data, err := loadAttachment(root, ref)
		if err != nil {
			warn(fmt.Errorf("attachment %q: %w", ref.Ref, err))
			*block = llm.Block{Type: llm.BlockText, Text: "[Image attachment unavailable]"}
			continue
		}
		block.Image = &llm.ImageData{MIME: ref.MediaType, Base64: base64.StdEncoding.EncodeToString(data),
			Width: ref.Width, Height: ref.Height, Name: ref.Name}
	}
}

func loadAttachment(root *os.Root, ref AttachmentRef) ([]byte, error) {
	sum, err := hex.DecodeString(ref.SHA256)
	if err != nil || len(sum) != sha256.Size || ref.Ref != ref.SHA256+".bin" || ref.Bytes < 0 || ref.Bytes > maxAttachmentBytes {
		return nil, errors.New("invalid sidecar reference")
	}
	if root == nil {
		return nil, errors.New("attachment directory unavailable")
	}
	path := filepath.Join("attachments", ref.Ref)
	info, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(ref.Bytes) {
		return nil, errors.New("sidecar file size or type mismatch")
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(ref.Bytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) != ref.Bytes || sha256.Sum256(data) != [sha256.Size]byte(sum) {
		return nil, errors.New("sidecar integrity check failed")
	}
	return data, nil
}

// 旧目录里的会话可能已续写过旁车引用。跨目录分叉只复制其引用的附件。
func copyAttachmentRefs(src *os.File, dest string) error {
	root, err := os.OpenRoot(filepath.Dir(src.Name()))
	if err != nil {
		return err
	}
	defer root.Close()
	reader := newEventReader(src)
	var ev event
	copied := make(map[string]bool)
	for reader.next(&ev) {
		for _, ref := range ev.Attachments {
			if copied[ref.SHA256] {
				continue
			}
			data, err := loadAttachment(root, ref)
			if err != nil {
				continue // 保留原引用；分叉重放时同样能诊断原始附件缺失。
			}
			if err := storeAttachment(dest, ref.Ref, data); err != nil {
				return err
			}
			copied[ref.SHA256] = true
		}
	}
	return reader.err
}
