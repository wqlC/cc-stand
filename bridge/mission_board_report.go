package bridge

import (
	"context"

	"github.com/alibaba/cc-stand/dingconfig"
)

// Never accept a reply body or a destination from the browser or a Skill.
func (e *Engine) boardReport(ctx context.Context, subID, ccID string, c boardChange) (any, error) {
	conflict := missionAPIError(errBoardConflict)
	b, err := e.missionBoard(ctx, subID, ccID, nil)
	if err != nil {
		return nil, missionAPIError(err)
	}
	if b.Binding != c.Binding || b.Revision != c.Revision {
		return nil, conflict
	}
	var run *taskRun
	for _, t := range b.Tasks {
		if t.ID == c.TaskID && t.State != "stopped" {
			run = t.Run
		}
	}
	if run == nil || run.Reply == "" || (run.Status != "done" && run.Status != "waiting") {
		return nil, conflict
	}
	sub, ok := e.rawSubscription(subID)
	if !ok || !sub.IsEnabled() || !sub.AllowExtendedSend || programNotifyTargetUnavailable(sub) != "" {
		return nil, httpError{status: 403, msg: "请核对原群的扩展发送授权"}
	}
	rule, found, err := e.store.GetCC(ccID)
	if err != nil || !found || rule.Source.Ref != subID || rule.State != CCStateActive || missionDigest("board-v1", subID, missionEndpointRef(sub), sub.Source.ConversationID, ccVersion(rule)) != b.Binding {
		return nil, conflict
	}
	source := "mission-board"
	key := missionDigest(b.Binding, c.TaskID, run.ID)
	item := newProgramNotificationItem(sub, source, key, run.Reply, programNotifyBodyHash(run.Reply))
	item.CCID, item.StandID, item.CCVersion, item.CCStacked = ccID, rule.StandID, ccVersion(rule), !rule.Takeover
	item.ProgramNotification.BoardBinding = b.Binding
	item.SendPolicy = dingconfig.SendPolicyApproval
	if e.ccActionAllowed(item, ActionTypeReply) != nil {
		return nil, httpError{status: 403, msg: "当前 CC 不允许回复"}
	}
	created, err := e.store.CreateProgramNotificationItem(item)
	if err != nil {
		return nil, missionAPIError(err)
	}
	if !created {
		old, exists, err := e.store.LookupProgramNotification(source, subID, key)
		if err != nil || !exists || old.BodyHash != item.ProgramNotification.BodyHash {
			return nil, conflict
		}
		return map[string]string{"item_id": old.ItemID}, nil
	}
	e.emit("inbox_created", item)
	outcome, err := e.deliverProgramNotification(ctx, item.ID, key)
	if err != nil || outcome.Envelope.Status == nil || *outcome.Envelope.Status != ProgramNotifyStatusPendingApprove {
		return nil, httpError{status: 409, msg: "请核对原群审批记录，不要重复提交"}
	}
	return map[string]string{"item_id": item.ID}, nil
}
