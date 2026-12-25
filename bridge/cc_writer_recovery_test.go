package bridge

import (
	"context"
	"errors"
	"testing"

	"github.com/alibaba/cc-stand/agent/runtime"
)

type busyCCAgent struct {
	*stubAgent
	forks int
	fail  bool
}

func (a *busyCCAgent) StartSession(ctx context.Context, id string) (agentruntime.AgentSession, error) {
	if id == "busy" {
		return nil, agentruntime.ErrResumeWriterBusy
	}
	return a.stubAgent.StartSession(ctx, id)
}

func (a *busyCCAgent) ForkSession(ctx context.Context, source string) (agentruntime.AgentSession, error) {
	a.forks++
	if a.fail || source != "busy" {
		return nil, errors.New("no rollout found")
	}
	return a.stubAgent.StartSession(ctx, "copy")
}

func TestCCWriterRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, cc     string
		fail         bool
		forks, sends int
	}{
		{"CC", "test-cc", false, 1, 1},
		{"fork failure", "test-cc", true, 1, 0},
		{"legacy", "", false, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &busyCCAgent{stubAgent: &stubAgent{behaviors: []stubBehavior{{respond: func(string) string { return "ok" }}}}, fail: tc.fail}
			e, sub := newRoundTestEngine(t, a)
			sub.CCID = tc.cc
			rt, _, err := e.runtimeFor(sub, "proxy")
			if err != nil {
				t.Fatal(err)
			}
			key := e.runtimeKey(sub, "proxy")
			if err := e.store.SetSessionWithRuntimeMetadata(key, "busy", rt.promptHash, rt.agentType, rt.configHash); err != nil {
				t.Fatal(err)
			}
			seedTurnOutputItem(t, e, "item")
			e.beforeProxyAgentTurnForTest = func(_, _, _ string) {
				if e.store.Session(key) != "stub-session" {
					t.Error("sent before binding commit")
				}
			}
			out, err := e.runAgentTurn(t.Context(), sub, "item", "proxy", buildDirectiveOnlyProxyTurnInput(sub, "test_task", "test"), nil)
			if a.forks != tc.forks || a.promptCount() != tc.sends {
				t.Fatalf("forks=%d sends=%d err=%v", a.forks, a.promptCount(), err)
			}
			if tc.sends == 0 {
				if !errors.Is(err, errNotDelivered) || e.store.Session(key) != "busy" {
					t.Fatalf("source lost: %v", err)
				}
			} else if err != nil || out != "ok" || e.store.Session(key) != "stub-session" {
				t.Fatalf("branch not saved: %v", err)
			}
		})
	}
}
