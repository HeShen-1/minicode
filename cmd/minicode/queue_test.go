package main

import "testing"

// 队列状态机(#44C):FIFO 消费、↑↓ 选中、Del 删除、清空,不落盘纯内存。
func TestMessageQueue(t *testing.T) {
	var q messageQueue
	if _, ok := q.Pop(); ok {
		t.Fatal("空队列不该 pop")
	}
	q.Push("一")
	q.Push("二")
	q.Push("三")
	if q.Len() != 3 {
		t.Fatalf("len, got %d", q.Len())
	}
	if s, ok := q.Pop(); !ok || s != "一" {
		t.Fatalf("FIFO 队头, got %q ok=%v", s, ok)
	}

	// 选中第二项并删除。
	items, sel := q.Snapshot()
	if len(items) != 2 || sel != 0 {
		t.Fatalf("snapshot, got %v sel=%d", items, sel)
	}
	q.Move(1)
	if _, sel = q.Snapshot(); sel != 1 {
		t.Fatalf("Move, got %d", sel)
	}
	if !q.Remove() {
		t.Fatal("Remove 第二项")
	}
	items, _ = q.Snapshot()
	if len(items) != 1 || items[0] != "二" {
		t.Fatalf("删除选中项(三)后应剩二, got %v", items)
	}

	q.Move(1) // 回绕
	if _, sel = q.Snapshot(); sel != 0 {
		t.Fatalf("单项回绕, got %d", sel)
	}
	q.Clear()
	if q.Len() != 0 {
		t.Fatal("Clear 后应空")
	}
}

// 中断不清队列(#44C):Pop/Interrupt 是两个独立动作,这里只验证队列自身不受干扰。
func TestQueueSurvivesInterrupt(t *testing.T) {
	var q messageQueue
	q.Push("排队的问题")
	// 模拟回合结束消费队头后,剩余队列仍在。
	if s, ok := q.Pop(); !ok || s != "排队的问题" || q.Len() != 0 {
		t.Fatalf("消费后状态, got %q len=%d", s, q.Len())
	}
}
