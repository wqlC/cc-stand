package bridge

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

// Read the current binding, not the pinned binding of a previously started turn.
func (e *Engine) observeCC(ctx context.Context, subID, ccID string) (MissionObservation, error) {
	sub, ok := e.rawSubscription(subID)
	e.ccs.mu.RLock()
	b, found := e.ccs.byCC[ccID]
	e.ccs.mu.RUnlock()
	if !ok || sub.ID != subID || !sub.IsEnabled() || sub.Source.Type != "group" || !found || b.broken != "" ||
		b.rule.State != CCStateActive || b.rule.Source != (CCSource{Kind: CCSourceConversation, Ref: subID}) {
		return MissionObservation{}, errors.New("mission_access_denied")
	}
	samples, err := e.store.observationInputs(ctx, sub, b.rule)
	if err != nil {
		return MissionObservation{}, err
	}
	slices.SortFunc(samples, func(a, b MissionSample) int {
		return cmp.Or(cmp.Compare(a.AtMS, b.AtMS), cmp.Compare(a.ID, b.ID))
	})
	truncated := len(samples) > missionObservationLimit
	if truncated {
		samples = samples[len(samples)-missionObservationLimit:]
	}
	out, err := ObserveMissions(samples)
	if err != nil {
		return MissionObservation{}, errors.New("observation_identity_conflict")
	}
	out.Truncated = truncated
	return out, nil
}

// Copy only the fields used for replay. Never hydrate archived items or mutate
// a stored message; run classification after releasing the store lock.
func (s *Store) observationInputs(ctx context.Context, sub dingconfig.SubscriptionConfig, rule CCRule) ([]MissionSample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.observationInputsLocked(ctx, sub, rule, s.state.Inbox)
}

// Read only receipts still needed by this takeover. Never repopulate the
// resident inbox, or let archived messages widen the observation preview.
func (s *Store) boardInputsLocked(ctx context.Context, tx *sql.Tx, sub dingconfig.SubscriptionConfig, rule CCRule, b *missionBoard) ([]MissionSample, error) {
	items := s.state.Inbox
	if b.takesOver() && b.Auto != nil && len(s.inboxSummaries) > 0 {
		active := map[string]bool{}
		for _, task := range b.Tasks {
			active[task.ID] = task.State == "open" || task.State == "waiting"
		}
		skip := map[string]bool{}
		for _, d := range b.Auto.Decisions {
			skip[d.Input.ItemID] = !active[d.Task]
		}
		var copied bool
		for id, summary := range s.inboxSummaries {
			if summary.SubscriptionID != sub.ID || summary.BoardOwner != b.Worker.Owner || skip[id] || items[id] != nil {
				continue
			}
			var raw []byte
			err := tx.QueryRowContext(ctx, "SELECT data FROM inbox WHERE id = ?", id).Scan(&raw)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			var item InboxItem
			if err := json.Unmarshal(raw, &item); err != nil {
				return nil, err
			}
			if item.ID != id || item.BoardOwner != b.Worker.Owner {
				continue
			}
			if !copied {
				items = maps.Clone(items)
				copied = true
			}
			items[id] = &item
		}
	}
	return s.observationInputsLocked(ctx, sub, rule, items)
}

func (s *Store) observationInputsLocked(ctx context.Context, sub dingconfig.SubscriptionConfig, rule CCRule, items map[string]*InboxItem) ([]MissionSample, error) {
	endpoint := missionEndpointRef(sub)
	conversation := cmp.Or(sub.Source.ConversationID, sub.Source.Target)
	anchors := make(map[string][]string)
	for _, record := range s.state.MissionRecords {
		if record.ArchivedAt == nil && record.OriginSubscriptionID == sub.ID && record.Endpoints[sub.ID] == endpoint {
			anchors[record.OriginItemID] = append(anchors[record.OriginItemID], record.ID)
		}
	}
	var samples []MissionSample
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if item == nil || item.SubscriptionID != sub.ID || item.CCID != rule.ID || item.StandID != rule.StandID ||
			item.CCStacked == rule.Takeover || !compatibleTarget(item, rule) || item.ConsoleOrigin ||
			item.ParentID != "" || item.UserInterrupted || item.Continuation != nil || item.SubscriptionMessage != nil ||
			item.ChatSession != "" || len(item.TriggeredMessageIDs) == 0 {
			continue
		}
		for _, m := range item.AllMessages() {
			m = normalizeRoutePlatform(sub, m)
			if m.ID == "" || !slices.Contains(item.TriggeredMessageIDs, m.ID) || m.AgentSent == platformapi.AgentSentYes ||
				m.Platform != sub.Platform || m.Profile != sub.Source.Profile || m.ConversationID == "" || m.ConversationID != conversation {
				continue
			}
			sample := MissionSample{ID: m.ID, OpenID: m.OpenMessageID, AtMS: cmp.Or(m.CreateTimeUnixMilli, item.CreatedAt.UnixMilli()), Text: m.Content, itemID: item.ID}
			sample.owner = item.BoardOwner
			if q := m.QuotedMessage; q != nil {
				sample.QuoteID, sample.QuoteText = q.ID, q.Content
				sample.ambiguous = q.ID == ""
			}
			if ids := anchors[item.ID]; len(ids) != 0 {
				if len(ids) == 1 && len(item.TriggeredMessageIDs) == 1 {
					sample.anchor = ids[0]
				} else {
					sample.ambiguous = true
				}
			}
			samples = append(samples, sample)
		}
	}
	return samples, nil
}
