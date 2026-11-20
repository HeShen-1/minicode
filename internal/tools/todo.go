package tools

import (
	"context"
	"fmt"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/todos"
)

// NewTodo 造 todo 工具(#47):全量替换写入,输入是 items 数组。
// 描述里显式约束「只给多步任务用」——评测里单步任务若自发写 todo 会行为漂移。
// Action=read:清单是会话内状态,不碰文件系统,任何档位(含 plan)都放行。
func NewTodo(store *todos.Store) Tool {
	return Tool{
		Name:        "todo",
		Description: "维护任务清单。仅用于多步骤(≥3 步)复杂任务;单步任务禁止调用。全量替换写入 items:[{content,status}],status 只能是 pending|in_progress|done,最多 20 项、每项最多 80 字。",
		Action:      permission.ActionRead,
		Properties: map[string]any{
			"items": map[string]any{
				"type":        "array",
				"description": "完整清单(全量替换,不是追加)",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"content": map[string]any{"type": "string", "description": "待办内容"},
						"status":  map[string]any{"type": "string", "enum": []string{todos.Pending, todos.InProgress, todos.Done}},
					},
					"required": []string{"content", "status"},
				},
			},
		},
		Required: []string{"items"},
		Run: func(_ context.Context, input map[string]any) (string, bool) {
			raw, ok := input["items"].([]any)
			if !ok {
				return "错误: todo 需要 items 数组", true
			}
			items := make([]todos.Item, 0, len(raw))
			for i, v := range raw {
				m, ok := v.(map[string]any)
				if !ok {
					return fmt.Sprintf("错误: todo[%d] 不是对象", i), true
				}
				content, _ := m["content"].(string)
				status, _ := m["status"].(string)
				items = append(items, todos.Item{Content: content, Status: status})
			}
			if err := store.Set(items); err != nil {
				return "错误: " + err.Error(), true
			}
			active, done, total := store.Summary()
			if active == "" {
				return fmt.Sprintf("todo 已更新:%d 项,已完成 %d/%d。", total, done, total), false
			}
			return fmt.Sprintf("todo 已更新:%d 项,已完成 %d/%d,进行中「%s」。", total, done, total, active), false
		},
	}
}
