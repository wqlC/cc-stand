package bridge

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func takeoverBoard(t *testing.T, e *Engine, sub dingconfig.SubscriptionConfig, cc string) func(...boardChange) *missionBoard {
	t.Helper()
	return func(changes ...boardChange) *missionBoard {
		t.Helper()
		b, err := e.missionBoard(t.Context(), sub.ID, cc, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			c.Binding, c.Revision = b.Binding, b.Revision
			b, err = e.missionBoard(t.Context(), sub.ID, cc, &c)
			if err != nil {
				t.Fatal(err)
			}
		}
		return b
	}
}

func TestMissionBoardTakeoverExclusive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX program")
	}
	s, store, sub, rule := consoleTargetFixture(t)
	e := s.engine
	e.SetBatchWindow(time.Hour)
	rule.When = CCWhen{TriggerScope: "all"}
	rule = mustPutCCRule(t, store, rule)
	e.reloadCCs()
	w := routedWorker(e, sub, rule)
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.timer != nil {
			w.timer.Stop()
		}
	}()
	dir := filepath.Join(store.dataDir, "task-skills", rule.StandID, "inspect")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	program := `#!/bin/sh
cat >/dev/null
echo '{"status":"done","summary":"checked","reply":""}'
`
	if err := os.WriteFile(filepath.Join(dir, "run"), []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	skills := boardSkills(store.dataDir, rule.StandID)
	if len(skills) != 2 {
		t.Fatal("missing test skill")
	}
	board := takeoverBoard(t, e, sub, rule.ID)
	activate := boardChange{Op: "worker", Skill: skills[1].Key, Takeover: true}
	if err := board().configureWorker(store.dataDir, rule, activate); err != errBoardConflict {
		t.Fatal("takeover without routing")
	}
	b := board(boardChange{Op: "automation", Mode: "quote"}, activate)
	if !b.takesOver() {
		t.Fatal("unowned")
	}
	ctx := t.Context()
	if _, err := e.missionBoard(ctx, sub.ID, rule.ID, &boardChange{Op: "automation", Mode: "off", Binding: b.Binding, Revision: b.Revision}); err != errBoardConflict {
		t.Fatal("disabled routing while exclusive")
	}
	submit := func(id, quote string) {
		t.Helper()
		msg := platformapi.Message{ID: id, Platform: sub.Platform, Profile: sub.Source.Profile, ConversationID: sub.Source.Target, Sender: "tester", Content: "计划 71001 没曝光", CreateTimeUnixMilli: time.Now().UnixMilli()}
		if quote != "" {
			msg.QuotedMessage = &platformapi.QuotedMessage{ID: quote}
		}
		if err := e.submitMessage(ctx, sub, msg, false); err != nil {
			t.Fatal(err)
		}
	}
	submit("a", "")
	submit("a", "")
	id := stackedRoundID(rule.ID, sub.ID, "a")
	item := store.ItemSnapshot(id)
	if item == nil || item.BoardOwner != b.Worker.Owner || item.Status != StatusIgnored || item.ActionPlan != nil || w.beginRound(id) || len(routePending(w)) != 0 {
		t.Fatal("unexpected proxy or missing task receipt")
	}
	if err := e.scanBoards(ctx); err != nil || len(board().Auto.Decisions) != 1 || len(board().Tasks) != 0 {
		t.Fatal("uncertain message must await owner", err)
	}
	b = board(boardChange{Op: "create", Title: "计划 71001", Input: boardInput{id, "a"}})
	sc := boardScope{sub.ID, rule.ID, b.Binding}
	active := map[string]bool{}
	claim := func() *taskWork {
		t.Helper()
		job := &taskWork{now: time.Now(), active: active}
		if err := e.taskStep(ctx, sc, job); err != nil {
			t.Fatal(err)
		}
		if job.runID != "" {
			active[job.runID] = true
		}
		return job
	}
	job := claim()
	if job.runID == "" || claim().runID != "" {
		t.Fatal("multiple claims")
	}
	e.runTaskWork(ctx, sc, job)
	submit("a", "")
	if err := e.scanBoards(ctx); err != nil || claim().runID != "" || board().Tasks[0].Run.Summary != "checked" {
		t.Fatal("replay", err)
	}
	submit("b", "a")
	if n, err := store.EvictTerminalInbox(time.Now().Add(time.Hour)); err != nil || n < 2 {
		t.Fatal("expected archived task and unprocessed follow-up", n, err)
	}
	if err := e.scanBoards(ctx); err != nil {
		t.Fatal(err)
	}
	job = claim()
	if job.runID == "" || len(board().Tasks[0].Inputs) != 2 || len(routePending(w)) != 0 {
		t.Fatal("lost quote or leaked to proxy")
	}
	if err := e.scanBoards(ctx); err != nil || len(board().Tasks[0].Inputs) != 2 || claim().runID != "" {
		t.Fatal("archive replay duplicated work", err)
	}
	board(boardChange{Op: "worker"})
	job.finish = true
	if err := e.taskStep(ctx, sc, job); err != errBoardConflict || board().Tasks[0].Run.Status != "cancelled" {
		t.Fatal("late result")
	}
	submit("c", "")
	if pending := routePending(w); len(pending) != 1 || pending[0] != "c" {
		t.Fatal("proxy not restored", pending)
	}
	b = board(activate)
	if b.Worker.Owner == item.BoardOwner {
		t.Fatal("generation reused")
	}
	submit("c", "")
	if store.ItemSnapshot(stackedRoundID(rule.ID, sub.ID, "c")) != nil || len(routePending(w)) != 1 {
		t.Fatal("pending proxy trigger transferred on attachment replay")
	}
	submit("d", "")
	if store.ItemSnapshot(stackedRoundID(rule.ID, sub.ID, "d")) == nil || len(routePending(w)) != 1 {
		t.Fatal("new trigger should bypass pending proxy work")
	}
	board(boardChange{Op: "run", TaskID: b.Tasks[0].ID})
	if claim().runID != "" || board().Tasks[0].Run.Status != "blocked" {
		t.Fatal("prior generation re-executed")
	}
	t.Log("duplicate input -> one task attempt, quoted supplement -> new claim, disabled -> proxy only")
}

func TestMissionBoardTakeoverSemanticMain(t *testing.T) {
	e, sub, _ := routeFixture(t)
	main := mustTakeoverCC(t, e.store, sub.ID)
	main.When = CCWhen{TriggerScope: "all", Semantic: &dingconfig.SemanticTrigger{Description: "investigate"}}
	main = mustPutCCRule(t, e.store, main)
	e.reloadCCs()
	board := takeoverBoard(t, e, sub, main.ID)
	board(boardChange{Op: "automation", Mode: "quote"}, boardChange{Op: "worker", Skill: reviewKey, Takeover: true})
	e.semantic.matcher = routeMatcherFunc(func(_ context.Context, ev MatchEvent, cs []MatchCondition) (MatchResult, error) {
		var hits []MatchHit
		for _, c := range cs {
			if c.Description == "investigate" {
				hits = append(hits, MatchHit{Ref: c.Ref})
			}
		}
		return MatchResult{Matches: hits}, nil
	})
	msg := platformapi.Message{ID: "main", Content: "排查异常", Sender: "tester", Platform: sub.Platform, ConversationID: sub.Source.Target, Profile: sub.Source.Profile, CreateTimeUnixMilli: time.Now().UnixMilli()}
	if err := e.submitMessage(t.Context(), sub, msg, false); err != nil {
		t.Fatal(err)
	}
	e.semantic.wg.Wait()
	rows, err := e.store.routes("sub_id=? AND cc_id=?", sub.ID, main.ID)
	if err != nil || len(rows) != 1 || rows[0].Stage != "opened" || !e.store.MessageInInbox(sub.ID, msg.ID) || len(routePending(routedWorker(e, sub, main))) != 0 {
		t.Fatal("main route did not commit atomically", err)
	}
}

func TestMissionBoardTakeoverChannels(t *testing.T) {
	for _, semantic := range []bool{false, true} {
		e, sub, side := routeFixture(t)
		main := mustTakeoverCC(t, e.store, sub.ID)
		main.When = CCWhen{TriggerScope: "all"}
		if !semantic {
			side.When.Semantic = nil
			side = mustPutCCRule(t, e.store, side)
		}
		main = mustPutCCRule(t, e.store, main)
		e.reloadCCs()
		board := takeoverBoard(t, e, sub, side.ID)
		board(boardChange{Op: "automation", Mode: "quote"}, boardChange{Op: "worker", Takeover: true, Skill: reviewKey})
		e.semantic.matcher = routeMatcherFunc(func(_ context.Context, ev MatchEvent, cs []MatchCondition) (MatchResult, error) {
			return MatchResult{Matches: []MatchHit{{Ref: "r1"}}}, nil
		})
		msg := platformapi.Message{ID: "side", Content: "review", Sender: "tester", Platform: sub.Platform, ConversationID: sub.Source.Target, Profile: sub.Source.Profile, CreateTimeUnixMilli: time.Now().UnixMilli()}
		if semantic {
			msg.Content = "please inspect"
		}
		if err := e.submitMessage(t.Context(), sub, msg, false); err != nil {
			t.Fatal(err)
		}
		e.semantic.wg.Wait()
		id := stackedRoundID(side.ID, sub.ID, msg.ID)
		got := e.store.ItemSnapshot(id)
		if got == nil || got.BoardOwner == "" || !got.CCStacked || len(routePending(routedWorker(e, sub, side))) != 0 || len(routePending(routedWorker(e, sub, main))) != 1 {
			t.Fatalf("channel ownership semantic=%v", semantic)
		}
		if semantic {
			rows, err := e.store.routes("sub_id=? AND cc_id=?", sub.ID, side.ID)
			if err != nil || len(rows) != 1 || rows[0].Stage != "opened" || rows[0].RoundID != id {
				t.Fatal("semantic receipt", err)
			}
		}
		t.Logf("semantic=%v side task only, main proxy queued", semantic)
	}
}
