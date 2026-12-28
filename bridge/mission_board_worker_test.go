package bridge

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestMissionBoardWorkerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter fixture")
	}
	ctx := t.Context()
	h := newProgramNotifyHarness(t, dingconfig.SendPolicyAlways, func(cfg *dingconfig.Config) {
		cfg.Subscriptions[0].Source = dingconfig.SourceConfig{Type: "group", Target: "g", Profile: "p"}
	})
	e := h.engine
	sub := h.sub
	rule, err := e.store.PutCC(CCRule{ID: "cc-work", State: CCStateActive, StandID: "worker", Folder: "test", Source: CCSource{Kind: CCSourceConversation, Ref: sub.ID}, Boundary: &CCBoundary{SendPolicy: dingconfig.SendPolicyAlways}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.ccs.mu.Lock()
	e.ccs.byCC = map[string]ccBinding{rule.ID: {rule: rule}}
	e.ccs.mu.Unlock()
	read := func() *missionBoard {
		t.Helper()
		b, err := e.missionBoard(ctx, sub.ID, rule.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	edit := func(c boardChange) {
		t.Helper()
		b := read()
		c.Binding, c.Revision = b.Binding, b.Revision
		if _, err := e.missionBoard(ctx, sub.ID, rule.ID, &c); err != nil {
			t.Fatal(err)
		}
	}
	put := func(id string) boardInput {
		m := platformapi.Message{ID: id, Profile: "p", ConversationID: "g", Content: "evidence-" + id}
		item := &InboxItem{ID: "i" + id, CCID: rule.ID, StandID: rule.StandID, CCStacked: true, CCVersion: ccVersion(rule), SubscriptionID: sub.ID, TriggeredMessageIDs: []string{id}, Message: m}
		if err := e.store.UpsertItem(item); err != nil {
			t.Fatal(err)
		}
		return boardInput{item.ID, id}
	}
	dir := filepath.Join(e.store.dataDir, "task-skills", rule.StandID, "readonly")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "run")
	script := `#!/bin/sh
set -eu
test "$HOME" = "$PWD"
test ! -f marker
touch marker
payload=$(cat)
case "$payload" in
 *evidence-a*evidence-b*|*evidence-b*evidence-a*) exit 4 ;;
 *evidence-a*) echo '{"status":"followup","summary":"private A","reply":"A reply"}' ;;
 *evidence-b*) echo '{"status":"done","summary":"private B","reply":"B reply"}' ;;
 *) exit 5 ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	skills := boardSkills(e.store.dataDir, rule.StandID)
	if len(skills) != 2 || len(boardSkills(e.store.dataDir, "other")) != 1 {
		t.Fatal("stand scope")
	}
	edit(boardChange{Op: "create", Title: "A", Input: put("a")})
	edit(boardChange{Op: "worker", Skill: skills[1].Key, Follow: true})
	b := read()
	if b.Tasks[0].Run != nil {
		t.Fatal("historical task replay")
	}
	a := b.Tasks[0].ID
	edit(boardChange{Op: "run", TaskID: a})
	edit(boardChange{Op: "create", Title: "B", Input: put("b")})
	sc := boardScope{sub.ID, rule.ID, b.Binding}
	active := map[string]bool{}
	claim := func(now time.Time) *taskWork {
		w := &taskWork{now: now, active: active}
		if err := e.taskStep(ctx, sc, w); err != nil {
			t.Fatal(err)
		}
		if w.runID != "" {
			active[w.runID] = true
		}
		return w
	}
	now := time.Now()
	first, second := claim(now), claim(now)
	if first.runID == "" || second.runID == "" || first.runID == second.runID || claim(now).runID != "" {
		t.Fatal("claims")
	}
	e.runTaskWork(ctx, sc, second)
	e.runTaskWork(ctx, sc, first)
	b = read()
	if b.Tasks[0].Run.Status != "scheduled" || b.Tasks[1].Run.Summary != "private B" || b.Tasks[0].Run.Summary != "private A" || claim(now).runID != "" {
		t.Fatalf("reverse return: %+v %+v", b.Tasks[0].Run, b.Tasks[1].Run)
	}
	request := boardChange{Binding: b.Binding, Revision: b.Revision, TaskID: b.Tasks[1].ID}
	report, err := e.boardReport(ctx, sub.ID, rule.ID, request)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.boardReport(ctx, sub.ID, rule.ID, request)
	if err != nil || again.(map[string]string)["item_id"] != report.(map[string]string)["item_id"] {
		t.Fatal("duplicate draft")
	}
	item := e.store.ItemSnapshot(report.(map[string]string)["item_id"])
	if item.Status != StatusDraft || item.ReplyDraft != "B reply" || h.sendCount(t) != 0 || h.programNotifyItemCount(t) != 1 {
		t.Fatalf("draft: %s %q", item.Status, item.ReplyDraft)
	}
	for range 2 {
		w := claim(time.Now().Add(16 * time.Minute))
		if w.runID == "" {
			t.Fatal("missing followup")
		}
		e.runTaskWork(ctx, sc, w)
	}
	b = read()
	if b.Tasks[0].Run.Attempt != 3 || b.Tasks[0].State != "waiting" || claim(time.Now().Add(time.Hour)).runID != "" {
		t.Fatal("unbounded followup")
	}
	history := b.Tasks[0].History
	if len(history) != 3 || history[0].Status != "scheduled" || history[2].Status != "waiting" || history[2].At == 0 ||
		len(b.Tasks[1].History) != 1 || b.Tasks[1].History[0].Summary != "private B" {
		t.Fatal("expected separate reports for each task and follow-up")
	}
	edit(boardChange{Op: "note", TaskID: a, Note: "new evidence"})
	if task := read().Tasks[0]; task.Run != nil || len(task.History) != 3 || task.History[0].Summary != "private A" {
		t.Fatal("note must invalidate the reply but preserve prior reports")
	}
	edit(boardChange{Op: "attach", TaskID: a, Input: put("c")})
	old := claim(time.Now())
	edit(boardChange{Op: "cancel", TaskID: a})
	old.finish = true
	old.result = taskResult{Status: "done", Summary: "stale"}
	if err := e.taskStep(ctx, sc, old); err != errBoardConflict || read().Tasks[0].Run.Status != "cancelled" {
		t.Fatal("stale return")
	}
	if len(read().Tasks[0].History) != 3 {
		t.Fatal("stale result entered history")
	}
	edit(boardChange{Op: "run", TaskID: a})
	lost := claim(time.Now())
	delete(active, lost.runID)
	if claim(time.Now()).runID != "" || read().Tasks[0].Run.Status != "interrupted" {
		t.Fatal("orphan repeated")
	}
	edit(boardChange{Op: "run", TaskID: a})
	stop := e.startTaskWorkers(ctx)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && read().Tasks[0].Run.Status != "scheduled" {
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	if r := read().Tasks[0].Run; r.Status != "scheduled" || r.Summary != "private A" || h.sendCount(t) != 0 {
		t.Fatalf("daemon pickup: %+v", r)
	}
	edit(boardChange{Op: "cancel", TaskID: a})
	edit(boardChange{Op: "run", TaskID: a})
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if claim(time.Now()).runID != "" || read().Tasks[0].Run.Status != "blocked" {
		t.Fatal("skill substitution")
	}
	if len(read().Tasks[0].History) != 4 {
		t.Fatal("expected one more report after rerun")
	}
}

func TestMissionBoardWorkerProtocol(t *testing.T) {
	for _, raw := range []string{`{"status":"send","summary":"a","reply":"b"}`, `{"status":"done","summary":"a","reply":"b","send":true}`, `{"status":"done","summary":"a","reply":null}`} {
		if _, err := parseTaskResult(raw); err == nil {
			t.Fatal("invalid result accepted")
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := runBoardProgram(ctx, []byte("#!/bin/sh\nsleep 30\n"), nil); err == nil || ctx.Err() == nil {
		t.Fatal("deadline")
	}
	if _, err := runBoardProgram(t.Context(), []byte("#!/bin/sh\ncat\n"), []byte(strings.Repeat("a", 17000))); err == nil {
		t.Fatal("oversized output")
	}
}
