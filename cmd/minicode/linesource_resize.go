// linesource_resize.go — 终端尺寸与全屏查看器之间的接缝(#65)。
//
// SIGWINCH 合并后的通知平时由 REPL 主循环消费(resize.go → replScreen.resize)。
// 全场 transcript 查看器开着时主循环阻塞在查看器里,通知没人接,查看器只能
// 一直按打开时的尺寸画。现在查看器自己接通知、按新尺寸重画;通知被它消费
// 之后,REPL 在查看器退出时靠几何是否落后(replScreen.staleSize)发现该
// 重排。没有第二个信号监听器;非 TTY 没有通知,这里的接口一律是空操作。
package main

import (
	"os"

	"github.com/charmbracelet/x/term"
)

// Size 当前终端尺寸的原始探测结果:测试缝钉住的值优先,否则问终端。
// 各处的兜底值(宽 80 / 高 24)仍由 Width / Height 自己给。
func (s *lineSource) Size() (width, height int, err error) {
	if w, h := int(s.fixedW.Load()), int(s.fixedH.Load()); w > 0 && h > 0 {
		return w, h, nil
	}
	if s.in == nil {
		return 0, 0, os.ErrInvalid
	}
	return term.GetSize(s.in.Fd())
}

// ResizeEvents 改窗通知(合并后)。非 TTY 为 nil:select 里永不就绪。
func (s *lineSource) ResizeEvents() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.rz.Events()
}

// TakeResize 取走挂着的改窗通知;没有返回 false。
func (s *lineSource) TakeResize() bool {
	select {
	case <-s.ResizeEvents():
		return true
	default:
		return false
	}
}

// SetFixedSize 测试缝:把终端尺寸钉在给定值,返回还原函数。生产不调用,
// Size 恒走 term.GetSize 探测;字段是原子的,测试可以在查看器开着的时候
// 改尺寸来模拟缩窗。
func (s *lineSource) SetFixedSize(width, height int) (restore func()) {
	s.fixedW.Store(int32(width))
	s.fixedH.Store(int32(height))
	return func() {
		s.fixedW.Store(0)
		s.fixedH.Store(0)
	}
}
