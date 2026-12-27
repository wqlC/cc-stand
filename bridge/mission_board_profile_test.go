package bridge

import (
	"errors"
	"testing"
	"time"

	"github.com/alibaba/cc-stand/bridge/eventinbox"
	"github.com/alibaba/cc-stand/bridge/tree"
	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestMissionBoardTakeoverPrimaryProfile(t *testing.T) {
	ctx := t.Context()
	group := ccTestSubscription("g1", "Group", "group")
	group.Source.Profile = "pinned"
	s, store, _ := newCCEnsureServer(t, "", func(cfg *dingconfig.Config, _ tree.Workspace, _ *Store) {
		cfg.Subscriptions = []dingconfig.SubscriptionConfig{group}
	})
	e := s.engine
	sub, _ := e.rawSubscription(group.ID)
	rule := mustTakeoverCC(t, store, sub.ID)
	rule.When = CCWhen{TriggerScope: "all"}
	rule = mustPutCCRule(t, store, rule)
	e.reloadCCs()
	board := takeoverBoard(t, e, sub, rule.ID)
	b := board(boardChange{Op: "automation", Mode: "quote"}, boardChange{Op: "worker", Skill: reviewKey, Takeover: true})
	msg := platformapi.Message{ID: "primary", Platform: "dingtalkdws", ConversationID: sub.Source.Target, Sender: "tester", Content: "计划 71001 无曝光", CreateTimeUnixMilli: time.Now().UnixMilli()}
	if sub.Source.Profile != "pinned" {
		t.Fatal("fixture did not preserve explicit account")
	}
	refuse := func(cfg dingconfig.SubscriptionConfig, m platformapi.Message) {
		t.Helper()
		if item, owned, err := store.takeTaskInput(cfg, rule, m, nil); !errors.Is(err, errBoardConflict) || owned || item != nil {
			t.Fatal("unverified origin accepted", err)
		}
	}
	refuse(sub, msg)
	history := msg
	history.ID = "history"
	if _, err := store.PersistMessages(sub.ID, []platformapi.Message{history}, 0); err != nil {
		t.Fatal(err)
	}
	refuse(sub, history)
	page := liveMessagePage{archive: []platformapi.Message{msg}, inputs: []profileIngestMessage{{message: msg}}}
	receipt, err := store.commitLivePage(ctx, sub.ID, page, store.EventInbox(), true)
	if err != nil || len(receipt.events) != 1 {
		t.Fatal("missing live receipt", err)
	}
	for _, change := range []func(*platformapi.Message){
		func(m *platformapi.Message) { m.Profile = "foreign" },
		func(m *platformapi.Message) { m.ConversationID = "foreign" },
		func(m *platformapi.Message) { m.Platform = "foreign" },
		func(m *platformapi.Message) { m.AgentSent = platformapi.AgentSentYes },
	} {
		other := msg
		change(&other)
		refuse(sub, other)
	}
	eventID := receipt.events[0].id
	for range 2 {
		if _, err := e.eventDispatcher().DispatchStored(ctx, eventID); err != nil {
			t.Fatal(err)
		}
	}
	event, ok, err := store.EventInbox().Get(eventID)
	if !ok || err != nil || event.Status != eventinbox.StatusDone {
		t.Fatal("event not settled", event.Status, err)
	}
	repeat, err := store.commitLivePage(ctx, sub.ID, page, store.EventInbox(), true)
	if err != nil || len(repeat.events) != 0 {
		t.Fatal("duplicate delivered", err)
	}
	if err := e.submitMessage(ctx, sub, msg, true); err != nil {
		t.Fatal(err)
	}
	item := store.ItemSnapshot(stackedRoundID(rule.ID, sub.ID, msg.ID))
	if item == nil || item.BoardOwner != b.Worker.Owner || item.AllMessages()[0].Profile != sub.Source.Profile || item.ActionPlan != nil {
		t.Fatal("missing task or incorrect identity")
	}
	if err := e.scanBoards(ctx); err != nil {
		t.Fatal(err)
	}
	got := board()
	if len(got.Auto.Decisions) != 1 || len(got.Tasks) != 0 || len(routePending(routedWorker(e, sub, rule))) != 0 {
		t.Fatal("not exactly one review or unexpected execution")
	}
	archived := store.LoadMessages(sub.ID, 0, 0, 10)
	if len(archived) != 2 {
		t.Fatal("expected history and live message")
	}
	for _, m := range archived {
		if m.Profile != "" {
			t.Fatal("archive rewritten")
		}
	}
	// An explicit manual decision may queue this recovered identity once.
	board(boardChange{Op: "create", Title: "71001", Input: boardInput{item.ID, msg.ID}})
	scope := boardScope{sub.ID, rule.ID, b.Binding}
	job := &taskWork{now: time.Now(), active: map[string]bool{}}
	if err := e.taskStep(ctx, scope, job); err != nil || job.runID == "" {
		t.Fatal("cannot claim normalized input", err)
	}
	if err := e.submitMessage(ctx, sub, msg, false); err != nil {
		t.Fatal(err)
	}
	again := &taskWork{now: time.Now(), active: map[string]bool{job.runID: true}}
	if err := e.taskStep(ctx, scope, again); err != nil || again.runID != "" || len(board().Tasks) != 1 {
		t.Fatal("duplicate claim", err)
	}
}
