package todos

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	ok := []Item{{Content: "a", Status: InProgress}, {Content: "b", Status: Done}}
	if err := Validate(ok); err != nil {
		t.Fatalf("合法清单应通过: %v", err)
	}
	bad := []struct {
		name string
		in   []Item
		want string
	}{
		{"状态非法", []Item{{Content: "x", Status: "doing"}}, "status"},
		{"内容超长", []Item{{Content: strings.Repeat("字", MaxContentRunes+1), Status: Pending}}, "内容超过"},
		{"项数超限", make([]Item, MaxItems+1), "超过 20"},
	}
	for _, c := range bad {
		err := Validate(c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: want %q, got %v", c.name, c.want, err)
		}
	}
}

func TestStoreSetLoadSummary(t *testing.T) {
	s := NewStore()
	var recorded [][]Item
	s.OnChange(func(items []Item) { recorded = append(recorded, items) })
	items := []Item{{Content: "step1", Status: Done}, {Content: "step2", Status: InProgress}, {Content: "step3", Status: Pending}}
	if err := s.Set(items); err != nil {
		t.Fatal(err)
	}
	active, done, total := s.Summary()
	if active != "step2" || done != 1 || total != 3 {
		t.Fatalf("Summary 不对: %q %d/%d", active, done, total)
	}
	if len(recorded) != 1 || len(recorded[0]) != 3 {
		t.Fatalf("onChange 未触发: %v", recorded)
	}
	// Load 静默:不触发 onChange
	s.Load([]Item{{Content: "restored", Status: InProgress}})
	if len(recorded) != 1 {
		t.Fatal("Load 不该触发 onChange")
	}
	if active, _, total = s.Summary(); active != "restored" || total != 1 {
		t.Fatalf("Load 后状态不对: %q total=%d", active, total)
	}
}
