package permission

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func runRequest(cmd string) Request {
	return Request{Action: ActionExecute, Tool: "run_command", Command: cmd}
}

func TestDecisionScopesAndIdentity(t *testing.T) {
	g := NewGate(ModeDefault, Rules{}, nil, nil)
	req := runRequest("go test ./first")
	ctx := WithCallID(t.Context(), "c1")
	var calls int
	var last string
	choice := OutcomeDeny
	g.SetPromptV2(func(_ context.Context, p PromptRequest) (AskResponse, error) {
		calls++
		if !p.CanRemember || p.CallID != "c1" || p.SessionID != "s1" || p.GateID == "" {
			t.Fatalf("wrong binding %+v", p)
		}
		last = p.GateID
		return AskResponse{Decision: choice, Persisted: true, RuleSummary: "untrusted"}, nil
	})
	g.ResetSessionGrants("s1")
	for _, c := range []GrantDecision{OutcomeDeny, OutcomeAllowOnce, OutcomeAllowSession} {
		choice = c
		d, _, r := g.CheckV2(ctx, req)
		if (d == Allow) != (choice != OutcomeDeny) || r.Decision != choice || r.Persisted || r.RuleSummary == "untrusted" {
			t.Fatal(d, r)
		}
	}
	if d, _, r := g.CheckV2(ctx, runRequest("go test ./other")); d != Allow || r.Decision != OutcomeAllowSession || r.RuleSummary != "go test" || calls != 3 {
		t.Fatal(d, r, calls)
	}
	old := last
	g.ResetSessionGrants("s1")
	choice = OutcomeDeny
	if d, _, _ := g.CheckV2(ctx, req); d != Deny || calls != 4 || last == old {
		t.Fatal("session grant or gate identity survived reset")
	}
	for _, kind := range []string{"stale", "cancel", "invalid", "error"} {
		ctx, cancel := context.WithCancel(t.Context())
		g.SetPromptV2(func(context.Context, PromptRequest) (AskResponse, error) {
			switch kind {
			case "stale":
				g.ResetSessionGrants()
			case "cancel":
				cancel()
			case "invalid":
				return AskResponse{Decision: "bogus"}, nil
			case "error":
				return AskResponse{Decision: OutcomeAllowSession}, errors.New("error")
			}
			return AskResponse{Decision: OutcomeAllowSession}, nil
		})
		d, _, _ := g.CheckV2(ctx, req)
		cancel()
		if next, _ := g.Check(req); d != Deny || next != Ask {
			t.Fatal(kind, d, next)
		}
	}
}

func TestAlwaysWorkspaceIsolationAndRevocation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "allowlists")
	ws := t.TempDir()
	alias := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(ws, alias); err != nil {
		t.Fatal(err)
	}
	newGate := func(path string) *Gate {
		g := NewGate(ModeDefault, Rules{}, nil, nil)
		if err := g.SetWorkspace(path, dir); err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := newGate(alias)
	g.SetPromptV2(func(context.Context, PromptRequest) (AskResponse, error) {
		return AskResponse{Decision: OutcomeAllowAlways}, nil
	})
	req := runRequest("go build ./...")
	d, _, r := g.CheckV2(t.Context(), req)
	if d != Allow || !r.Persisted || r.PersistErr != "" || r.RuleSummary != "go build" {
		t.Fatal(d, r)
	}
	rules, err := ListAllowlist(ws, dir)
	if err != nil || !slices.Equal(rules, []string{"go build"}) {
		t.Fatal(rules, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	for path, mode := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, files[0].Name()): 0600} {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != mode {
			t.Fatal(st, err)
		}
	}
	again := newGate(ws)
	if d, _ := again.Check(runRequest("go build .")); d != Allow {
		t.Fatal("grant not restored")
	}
	if d, _ := newGate(t.TempDir()).Check(req); d != Ask {
		t.Fatal("grant escaped workspace")
	}
	if err := RevokeAllowlistRule(alias, "go build", dir); err != nil {
		t.Fatal(err)
	}
	for _, gate := range []*Gate{again, g} {
		if d, _ := gate.Check(req); d != Ask {
			t.Fatal("grant survived revoke")
		}
	}
	if err := g.SetWorkspace(ws, filepath.Join(dir, files[0].Name())); err != nil {
		t.Fatal(err)
	}
	d, _, r = g.CheckV2(t.Context(), req)
	if d != Allow || r.Persisted || r.PersistErr == "" {
		t.Fatal("dishonest persistence result", d, r)
	}
	if d, _ := g.Check(req); d != Ask {
		t.Fatal("failed persistence became session grant")
	}
}

func TestFreshPromptOverridesNormalizedGrant(t *testing.T) {
	for _, choice := range []GrantDecision{OutcomeAllowSession, OutcomeAllowAlways} {
		g := NewGate(ModeDefault, Rules{DenyCommands: []string{"git push forbidden"}}, nil, nil)
		ws, dir := t.TempDir(), filepath.Join(t.TempDir(), "rules")
		if err := g.SetWorkspace(ws, dir); err != nil {
			t.Fatal(err)
		}
		count := 0
		g.SetPromptV2(func(_ context.Context, p PromptRequest) (AskResponse, error) {
			count++
			if p.CanRemember != (count == 1) {
				t.Fatalf("wrong scope %+v", p)
			}
			return AskResponse{Decision: choice}, nil
		})
		g.CheckV2(t.Context(), runRequest("git push origin"))
		for _, cmd := range []string{"git push forbidden", "git   push forbidden", "git push 'forbidden'", "git\tpush forbidden"} {
			if d, _ := g.Check(runRequest(cmd)); d != Deny {
				t.Fatal(cmd, d)
			}
		}
		for _, tail := range []string{"&& echo x", "|| echo x", "; echo x", "| cat", "> x", "< x", "2>&1", "$(pwd)", "\x60pwd\x60", "\"bad", "--force", "\"--force\"", "-f", ";", "\nrm foo", " # x\nrm foo", "$((1))"} {
			req := runRequest("git push " + tail)
			for range 2 {
				before := count
				d, _, r := g.CheckV2(t.Context(), req)
				if d != Allow || r.Decision != OutcomeAllowOnce || r.Persisted || count != before+1 {
					t.Fatal(tail, d, r, count)
				}
			}
		}
		rules, err := ListAllowlist(ws, dir)
		if err != nil || len(rules) > 1 || len(rules) == 1 && rules[0] != "git push" {
			t.Fatal(rules, err)
		}
	}
}

func TestDefaultReadOnlyIsNarrow(t *testing.T) {
	for _, cmd := range []string{"ls -la", "pwd", "find . -type f", "rg --files"} {
		if Decide(ModeDefault, Rules{}, runRequest(cmd)) != Allow {
			t.Error(cmd)
		}
	}
	for _, cmd := range []string{"env", "printenv", "git branch", "git -C repo push", "git diff --output=x", "ls /etc", "ls; pwd", "rg --pre foo", "find . -exec sh", "find . -delete", "cat ../x", "cat /etc/passwd", "/bin/rm -rf x", "PATH=. ls", "ls # a\nrm x"} {
		if Decide(ModeDefault, Rules{}, runRequest(cmd)) != Ask {
			t.Error(cmd)
		}
	}
}

func TestDefaultAllowlistLocationAndFailClosed(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	g := NewGate(ModeDefault, Rules{}, nil, nil)
	if err := g.SetWorkspace(ws, ""); err != nil {
		t.Fatal(err)
	}
	g.SetPromptV2(func(context.Context, PromptRequest) (AskResponse, error) {
		return AskResponse{Decision: OutcomeAllowAlways}, nil
	})
	req := runRequest("go test ./...")
	if _, _, r := g.CheckV2(t.Context(), req); !r.Persisted {
		t.Fatal(r)
	}
	dir := filepath.Join(home, ".config", "minicode", "allowlists")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	if err := os.Chmod(filepath.Join(dir, entries[0].Name()), 0644); err != nil {
		t.Fatal(err)
	}
	if d, _ := g.Check(req); d != Ask {
		t.Fatalf("insecure allowlist reused: %s", d)
	}
}

func TestUnsupportedShellSyntaxNotRemembered(t *testing.T) {
	for _, cmd := range []string{"if true", "for x in a", "/bin/rm -rf x", "git -C repo push --force", "git push '--force'", "git push `echo foo`", "git commit -m x; echo hi"} {
		if canRemember(runRequest(cmd)) {
			t.Error(cmd)
		}
	}
}
