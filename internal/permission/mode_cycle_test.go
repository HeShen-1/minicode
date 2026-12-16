package permission

import "testing"

// NextMode 四档循环(#24 Shift+Tab):default → work → plan → yolo → default。
func TestNextModeCyclesAllFour(t *testing.T) {
	cases := map[Mode]Mode{
		ModeDefault: ModeWork,
		ModeWork:    ModePlan,
		ModePlan:    ModeYolo,
		ModeYolo:    ModeDefault,
	}
	for from, want := range cases {
		if got := NextMode(from); got != want {
			t.Fatalf("NextMode(%s) = %s, want %s", from, got, want)
		}
	}
	// 连打四次回到起点(循环闭环)
	m := ModeDefault
	for i := 0; i < 4; i++ {
		m = NextMode(m)
	}
	if m != ModeDefault {
		t.Fatalf("循环四步应回到 default, got %s", m)
	}
	// 未知档位 fail-safe 回 default,不产生非法态
	if got := NextMode(Mode("bogus")); got != ModeDefault {
		t.Fatalf("NextMode(未知) = %s, want default", got)
	}
}

// Gate.SetMode 热切换即时生效(#24):Check 用新档位决策,会话 grant 不受影响;
// Mode() 读回当前档位。并发安全由 -race 验证。
func TestGateSetModeLive(t *testing.T) {
	g := NewGate(ModeDefault, Rules{}, nil, nil) // ask=nil:default 档命令必拒,不问人

	cmd := Request{Tool: "run_command", Action: ActionExecute, Command: "go test"}
	if d, _ := g.Check(cmd); d != Ask {
		t.Fatalf("default 档命令应问, got %s", d)
	}

	g.SetMode(ModeYolo)
	if g.Mode() != ModeYolo {
		t.Fatalf("Mode() = %s, want yolo", g.Mode())
	}
	if d, _ := g.Check(cmd); d != Allow {
		t.Fatalf("切 yolo 后同一命令应自动放行(即时生效), got %s", d)
	}

	// plan 档写操作直接拒:档位切换对写同样即时生效
	g.SetMode(ModePlan)
	write := Request{Tool: "write_file", Action: ActionWrite, AbsPath: "/w/a.txt", RelPath: "a.txt"}
	if d, reason := g.Check(write); d != Deny {
		t.Fatalf("切 plan 后写应直接拒, got %s(%s)", d, reason)
	}
}

// SetMode 与 Check 并发调用不数据竞争(Shift+Tab 可在 agent 干活中按)。
func TestGateSetModeConcurrent(t *testing.T) {
	g := NewGate(ModeDefault, Rules{}, nil, nil)
	cmd := Request{Tool: "run_command", Action: ActionExecute, Command: "ls"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_, _ = g.Check(cmd)
		}
	}()
	for i := 0; i < 200; i++ {
		g.SetMode(NextMode(g.Mode()))
		_ = g.Mode()
	}
	<-done
}
