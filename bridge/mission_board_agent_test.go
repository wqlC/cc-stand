package bridge

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	agentruntime "github.com/alibaba/cc-stand/agent/runtime"
	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestMissionBoardAgentSkill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	ctx := t.Context()
	e, sub, _, _, _ := newMissionFlowTestEngine(t)
	sub.Source = dingconfig.SourceConfig{Type: "group", Target: "group-test", Profile: "p"}
	sub.ProxyAgent, sub.ExecutionRules = "test-plan", "read-only rule"
	e.cfg.Agents[sub.ProxyAgent] = dingconfig.AgentConfig{Type: sub.ProxyAgent}
	e.cfg.Subscriptions[0] = sub
	rule := CCRule{ID: "cc", State: CCStateActive, Takeover: true, StandID: "stand", Prompt: "test mandate", Source: CCSource{Kind: CCSourceConversation, Ref: sub.ID}, When: CCWhen{TriggerScope: "all"}}
	e.ccs.byCC = map[string]ccBinding{rule.ID: {rule: rule}}
	e.ccs.takeover = map[string]string{sub.ID: rule.ID}
	dir := filepath.Join(e.store.dataDir, "task-skills", rule.StandID, "test")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(file, data string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("run", "#!/bin/sh\ncat >/dev/null\necho '{\"status\":\"done\",\"summary\":\"verified\",\"reply\":\"\"}'\n")
	write("SKILL.md", "test guide")
	key := boardSkills(e.store.dataDir, rule.StandID)[1].Key
	board := takeoverBoard(t, e, sub, rule.ID)
	b := board(boardChange{Op: "automation", Mode: "quote"}, boardChange{Op: "worker", Skill: key, Takeover: true})
	sc := boardScope{sub.ID, rule.ID, b.Binding}
	calls := 0
	registerTestAgent(t, sub.ProxyAgent, func(opts map[string]any) (agentruntime.Agent, error) {
		for _, phrase := range []string{"read-only rule", "test mandate", "test guide"} {
			if !strings.Contains(opts["system_prompt"].(string), phrase) {
				t.Error("missing task context", phrase)
			}
		}
		calls++
		return &stubAgent{behaviors: []stubBehavior{{respond: func(prompt string) string {
			if strings.Contains(prompt, "不是这个计划") {
				return `{"action":"waiting","summary":"等待正确编号"}`
			}
			if calls == 3 {
				write("SKILL.md", "replaced")
			}
			return `{"action":"query","summary":"查询本次告警"}`
		}}}}, nil
	})
	for i, text := range []string{"计划 71001", "不是这个计划", "计划 82002"} {
		id := string(rune('a' + i))
		m := platformapi.Message{ID: id, Content: text, Sender: "tester", ConversationID: sub.Source.Target, Platform: sub.Platform, Profile: "p", CreateTimeUnixMilli: time.Now().UnixMilli()}
		if err := e.submitMessage(ctx, sub, m, false); err != nil {
			t.Fatal(err)
		}
		input := boardInput{stackedRoundID(rule.ID, sub.ID, id), id}
		if i == 1 {
			board(boardChange{Op: "attach", Input: input, TaskID: board().Tasks[0].ID})
		} else {
			board(boardChange{Op: "create", Input: input, Title: text})
		}
		w := &taskWork{now: time.Now()}
		if err := e.taskStep(ctx, sc, w); err != nil || w.runID == "" {
			t.Fatal("claim failed", err)
		}
		e.runTaskWork(ctx, sc, w)
		tasks := board().Tasks
		run := tasks[len(tasks)-1].Run
		if run.Status != []string{"done", "waiting", "blocked"}[i] || calls != i+1 || run.Reply != "" {
			t.Fatalf("step %d: %+v, calls %d", i, run, calls)
		}
	}
}
