package bridge

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"time"

	"github.com/alibaba/cc-stand/bridge/checkpoint"
	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
	"github.com/alibaba/cc-stand/platform/dingtalkdws"
)

// Only resolve an existing group binding. Never accept a caller-selected
// conversation ID or organization, or expose the DWS response on failure.
func (s *Server) handleCCGroupMembers(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Method != http.MethodGet {
		return nil, methodNotAllowed()
	}
	if err := s.checkManagement(r, checkpoint.OpCCGroupMembers); err != nil {
		return nil, err
	}
	sub, ok := s.engine.rawSubscription(r.URL.Query().Get("subscription_id"))
	if !ok || sub.Source.Type != "group" {
		return nil, httpError{status: 404, msg: "未找到绑定群聊"}
	}
	adapter := s.engine.dwsAdapterFor(sub.Platform)
	if adapter == nil {
		return nil, httpError{status: 400, msg: "当前平台不支持读取钉钉群成员"}
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if r.URL.Query().Get("kind") == "bots" {
		bots, err := adapter.GroupBots(ctx, sub.Source)
		if err != nil {
			return nil, httpError{status: 502, msg: "无法读取群机器人，请检查钉钉版本和群权限"}
		}
		return bots, nil
	}
	members, err := adapter.GroupMembers(ctx, sub.Source)
	if err != nil {
		return nil, httpError{status: 502, msg: "无法读取完整群成员，请检查钉钉登录状态和群权限后重试"}
	}
	return members, nil
}

// Only the console owner can sample a conversation. Never fetch missing
// history or enqueue anything. Return no raw platform payload or attachment.
func (s *Server) handleCCTriggerPreview(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Method != http.MethodPost {
		return nil, methodNotAllowed()
	}
	if err := s.checkManagement(r, checkpoint.OpCCTriggerPreview); err != nil {
		return nil, err
	}
	var req struct {
		SubscriptionID string                   `json:"subscription_id"`
		Match          *dingconfig.TriggerMatch `json:"trigger_match"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, httpError{status: 400, msg: "无法读取高级条件"}
	}
	if err := dingconfig.ValidateTriggerMatch(req.Match); err != nil {
		return nil, httpError{status: 400, msg: err.Error()}
	}
	sub, ok := s.engine.rawSubscription(req.SubscriptionID)
	if !ok {
		return nil, httpError{status: 404, msg: "对话不存在"}
	}
	msgs, err := s.engine.store.readTimeline(r.Context(), sub.ID, HistoryRange{0, math.MaxInt64}, math.MaxInt64, 50)
	if err != nil {
		return nil, err
	}
	w.Header().Set("Cache-Control", "no-store")
	rows := make([]map[string]any, 0, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		text := []rune(m.Content)
		if len(text) > 160 {
			text = append(text[:160], '…')
		}
		row := map[string]any{
			"id": m.ID, "sender": m.Sender, "sender_id": m.SenderOpenID,
			"mentions": dingtalkdws.MentionedOpenIDs(m), "time": m.CreateTimeUnixMilli, "text": string(text),
		}
		if req.Match != nil {
			match, reason := s.engine.evaluateTriggerNode(*req.Match, m, false)
			row["matched"] = match && reason == ""
			row["checks"] = s.engine.previewTriggerChecks(nil, *req.Match, m)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// Explain even the leaves skipped by short-circuit evaluation, in form order.
// The authoritative verdict remains evaluateTriggerNode above.
func (e *Engine) previewTriggerChecks(out []bool, node dingconfig.TriggerMatch, m platformapi.Message) []bool {
	children := node.All
	if children == nil {
		children = node.Any
	}
	if children == nil {
		match, reason := e.evaluateTriggerCondition(node, m, false)
		return append(out, match && reason == "")
	}
	for _, child := range children {
		out = e.previewTriggerChecks(out, child, m)
	}
	return out
}
