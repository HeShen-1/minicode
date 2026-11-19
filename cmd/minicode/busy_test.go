package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestBusySpinnerStartStop(t *testing.T) {
	var out bytes.Buffer
	b := newBusySpinner(&out, true)
	b.Start()
	time.Sleep(220 * time.Millisecond) // 至少一帧
	b.Stop()
	if !strings.Contains(out.String(), "思考中") {
		t.Fatalf("转轮应显示思考中, got %q", out.String())
	}
	if !strings.Contains(out.String(), "\x1b[2K") {
		t.Fatalf("Stop 应清行, got %q", out.String())
	}
}

func TestBusySpinnerNonTTYNoop(t *testing.T) {
	var out bytes.Buffer
	b := newBusySpinner(&out, false)
	b.Start()
	b.Stop()
	if out.Len() != 0 {
		t.Fatalf("非 TTY 不应有任何输出, got %q", out.String())
	}
}
