package permission

import (
	"context"
	"testing"
)

func TestNetworkPolicyAndAudit(t *testing.T) {
	for _, mode := range []Mode{ModeDefault, ModeWork, ModePlan, ModeYolo} {
		t.Run(string(mode), func(t *testing.T) {
			rules := Rules{AllowCommands: []string{"curl"}, AllowHosts: []string{"*.Example.COM.", "ok.test", "blocked.test", "*.deny.test", "8.8.8.8"}, DenyHosts: []string{"private.example.com", "blocked.test", "*.DENY.TEST.", "::ffff:8.8.8.8"}}
			g := NewGate(mode, rules, nil, nil)
			var audits []PermissionAudit
			g.SetAudit(func(a PermissionAudit) { audits = append(audits, a) })
			for host, want := range map[string]Decision{
				"Example.COM.": Ask, "fooexample.com": Ask, "a.b.example.com": Allow, "OK.TEST.": Allow,
				"Private.example.com.": Deny, "blocked.test": Deny, "x.deny.test": Deny, "8.8.8.8": Deny,
				"not.test": Ask, "ok.test:443": Deny, "": Deny,
			} {
				req := Request{Tool: "web_fetch", Action: ActionNetwork, Host: host, Command: "curl", Trusted: true}
				if d, _ := g.Check(req); d != want {
					t.Errorf("%s: %s want %s", host, d, want)
				}
			}
			ctx := WithCallID(context.Background(), "fetch")
			req := Request{Tool: "web_fetch", Action: ActionNetwork, Host: "ask.test"}
			if d, _, _ := g.CheckV2(ctx, req); d != Deny {
				t.Fatal("unattended access")
			}
			for _, choice := range []GrantDecision{OutcomeAllowAlways, OutcomeAllowSession, OutcomeAllowOnce, OutcomeDeny} {
				calls := 0
				g.SetPromptV2(func(_ context.Context, p PromptRequest) (AskResponse, error) {
					calls++
					if p.CanRemember || GrantScopeOf(mode, p.Request) != GrantOnce {
						t.Fatal("network grant is reusable")
					}
					return AskResponse{Decision: choice}, nil
				})
				d, _, r := g.CheckV2(ctx, req)
				a := audits[len(audits)-1]
				if calls != 1 || a.Action != ActionNetwork || a.Detail != req.Host || a.CallID != "fetch" || a.Decision != d || !a.Asked || r.Persisted || r.RuleSummary != "" {
					t.Fatalf("audit %+v", a)
				}
				if choice == OutcomeDeny {
					if d != Deny {
						t.Fatal("denial lost")
					}
				} else if d != Allow || r.Decision != OutcomeAllowOnce {
					t.Fatalf("grant %s %+v", d, r)
				}
			}
		})
	}
}
