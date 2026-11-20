// resize.go — SIGWINCH 监听与合并(#35)。
//
// 拖动窗口会连发大量 SIGWINCH:直接每次重排会刷屏。这里把信号合并成
// 50ms 静默后的一次「该重排了」通知,主循环在既有 select 里消费。
// 非 TTY 不注册(由调用方保证),收不到信号也就没有任何行为。
package main

import (
	"os"
	"os/signal"
	"time"
)

const resizeDebounce = 50 * time.Millisecond

// watchResize 收 SIGWINCH、合并后向返回的通道投递一次通知。debounce 是
// 静默期(<=0 用默认 50ms,[ui].resize_debounce_ms 可调,配置即产品);
// stop 关闭后协程退出;调用方负责 signal.Stop 与 close(stop)。
func watchResize(sig <-chan os.Signal, stop <-chan struct{}, debounce time.Duration) <-chan struct{} {
	if debounce <= 0 {
		debounce = resizeDebounce
	}
	out := make(chan struct{}, 1)
	go func() {
		for {
			// 等第一枚信号
			select {
			case <-stop:
				return
			case <-sig:
			}
			// 静默期:期间再来信号就重置计时器
			timer := time.NewTimer(debounce)
			quiet := true
			for quiet {
				select {
				case <-stop:
					timer.Stop()
					return
				case <-sig:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(debounce)
				case <-timer.C:
					quiet = false
				}
			}
			select {
			case out <- struct{}{}: // 容量 1,正忙的通知合并
			default:
			case <-stop:
				return
			}
		}
	}()
	return out
}

// resizer 把「注册信号 + 合并 + 退订」收成一个对象,REPL 退出时 Close。
type resizer struct {
	sig  chan os.Signal
	stop chan struct{}
	ch   <-chan struct{}
}

// newResizer 注册给定信号(通常 syscall.SIGWINCH)并启动合并协程。
// debounce 传 0 = 默认 50ms([ui].resize_debounce_ms)。仅 TTY 调用:
// 非 TTY 不注册、不产生任何行为(#35)。
func newResizer(debounce time.Duration, signals ...os.Signal) *resizer {
	sig := make(chan os.Signal, 1)
	if len(signals) > 0 {
		signal.Notify(sig, signals...)
	}
	stop := make(chan struct{})
	return &resizer{sig: sig, stop: stop, ch: watchResize(sig, stop, debounce)}
}

// Events 合并后的重排通知通道。非 TTY 时返回 nil(select 中永不就绪)。
func (r *resizer) Events() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.ch
}

// Close 退订并停掉合并协程;幂等。
func (r *resizer) Close() {
	if r == nil {
		return
	}
	signal.Stop(r.sig)
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
}
