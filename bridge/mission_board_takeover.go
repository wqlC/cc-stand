package bridge

import (
	"context"
	"errors"
	"time"

	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func (b *missionBoard) takesOver() bool {
	return b.Worker != nil && b.Worker.Owner != ""
}

// Prior messages may supply context but cannot authorize a new run.
func (s *Store) ownsLatestLocked(b *missionBoard, t *boardTask) bool {
	if !b.takesOver() {
		return true
	}
	if len(t.Inputs) == 0 {
		return false
	}
	item := s.state.Inbox[t.Inputs[len(t.Inputs)-1].ItemID]
	return item != nil && item.BoardOwner == b.Worker.Owner
}

// Called only for automatic triggers, before any pending queue, reaction or
// steer. The store lock serializes ownership with board edits. Never try the
// other executor when the ownership check or durable handoff failed.
func (e *Engine) takeTaskInput(sub dingconfig.SubscriptionConfig, msg platformapi.Message, guard *routeBinding) (*InboxItem, bool, error) {
	if sub.Source.Type != "group" || sub.CCID == "" {
		return nil, false, nil
	}
	e.ccs.mu.RLock()
	defer e.ccs.mu.RUnlock()
	b, ok := e.ccs.byCC[sub.CCID]
	if !ok || b.broken != "" || b.rule.State != CCStateActive || b.rule.Source != (CCSource{Kind: CCSourceConversation, Ref: sub.ID}) {
		return nil, false, nil
	}
	return e.store.takeTaskInput(sub, b.rule, msg, guard)
}

func (s *Store) takeTaskInput(sub dingconfig.SubscriptionConfig, rule CCRule, msg platformapi.Message, guard *routeBinding) (*InboxItem, bool, error) {
	version := ccVersion(rule)
	binding := missionDigest("board-v1", sub.ID, missionEndpointRef(sub), sub.Source.ConversationID, version)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, false, errors.New("task takeover: store closed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tx, err := s.db.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	board, err := readBoard(ctx, tx, sub.ID, binding)
	tx.Rollback()
	if err != nil || !board.takesOver() {
		return nil, false, err
	}
	msg = normalizeRoutePlatform(sub, msg)
	if board.Worker.CCID != rule.ID || board.Worker.Skill == "" || board.Auto == nil || !board.Auto.enabled() ||
		board.Auto.CCID != rule.ID || (guard != nil && (guard.CCID != rule.ID || guard.Version != version)) ||
		msg.ID == "" || msg.ConversationID == "" || msg.ConversationID != firstNonEmpty(sub.Source.ConversationID, sub.Source.Target) ||
		msg.Profile != sub.Source.Profile || msg.Platform != sub.Platform || msg.AgentSent == platformapi.AgentSentYes {
		return nil, false, errBoardConflict
	}
	if rule.Takeover {
		found, err := s.db.inboxMessageIDsPresent(sub.ID, []string{msg.ID})
		if err != nil || found[msg.ID] {
			return nil, found[msg.ID], err
		}
	}
	item := newRoundItem(sub, []platformapi.Message{msg}, nil)
	item.ID = stackedRoundID(rule.ID, sub.ID, msg.ID)
	item.CCID, item.StandID, item.CCStacked, item.CCVersion = rule.ID, rule.StandID, !rule.Takeover, version
	item.TriggeredMessageIDs = []string{msg.ID}
	item.BoardOwner = board.Worker.Owner
	item.Status = StatusIgnored
	item.Decision = &Decision{Action: "ignore", Reasoning: "个人任务已接管，原助手不重复执行"}
	if guard != nil {
		item.RouteIDs = []string{guard.ID}
	}
	created, err := s.insertItemLocked(item)
	if err != nil || !created {
		return nil, !created && err == nil, err
	}
	return item, true, nil
}
