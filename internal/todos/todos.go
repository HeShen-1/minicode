// Package todos 持有 todo 清单的结构、校验与会话内状态(#47)。
// 工具写入 → Store → 事件流/常驻面板,三处共用这一份真值。
package todos

import (
	"fmt"
	"sync"
	"unicode/utf8"
)

// 状态取值:模型只能写这三种,别的不认(#47)。
const (
	Pending    = "pending"
	InProgress = "in_progress"
	Done       = "done"
)

// 上限(#47):防止模型把清单写成一堵墙。
const (
	MaxItems        = 20
	MaxContentRunes = 80
)

// Item 一条待办。JSON 标签同时服务会话事件流(jq 可读)。
type Item struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// Validate 全量校验一份清单(#47):超限/非法状态点名报错,绝不静默截。
func Validate(items []Item) error {
	if len(items) > MaxItems {
		return fmt.Errorf("todo 超过 %d 项( got %d)", MaxItems, len(items))
	}
	for i, it := range items {
		if n := utf8.RuneCountInString(it.Content); n > MaxContentRunes {
			return fmt.Errorf("todo[%d] 内容超过 %d 字( got %d)", i, MaxContentRunes, n)
		}
		switch it.Status {
		case Pending, InProgress, Done:
		default:
			return fmt.Errorf("todo[%d].status 非法( got %q;只能 pending|in_progress|done)", i, it.Status)
		}
	}
	return nil
}

// Store 是会话内的 todo 真值(#47)。Set 触发 onChange(记录事件流+刷面板),
// Load 不触发(用于 resume 重放,避免把历史再记一遍)。
type Store struct {
	mu       sync.RWMutex
	items    []Item
	onChange func([]Item)
}

func NewStore() *Store { return &Store{} }

// OnChange 注册变更回调(#47):一次会话只设一次。
func (s *Store) OnChange(fn func([]Item)) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Set 全量替换清单(#47):先校验,再落库,最后回调。
func (s *Store) Set(items []Item) error {
	if err := Validate(items); err != nil {
		return err
	}
	s.mu.Lock()
	s.items = append([]Item(nil), items...)
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn(s.Current())
	}
	return nil
}

// Load 静默载入(resume 重放,#47):不触发 onChange。
func (s *Store) Load(items []Item) {
	s.mu.Lock()
	s.items = append([]Item(nil), items...)
	s.mu.Unlock()
}

// Current 返回清单副本(#47)。
func (s *Store) Current() []Item {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Item(nil), s.items...)
}

// Summary 给常驻面板用(#47):进行中项 + 已完成/总数。
func (s *Store) Summary() (active string, done, total int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total = len(s.items)
	for _, it := range s.items {
		switch it.Status {
		case InProgress:
			if active == "" {
				active = it.Content
			}
		case Done:
			done++
		}
	}
	return
}
