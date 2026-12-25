package bridge

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestMissionObservationReplay(t *testing.T) {
	samples := []MissionSample{
		{ID: "a", OpenID: "open-a", Text: "计划 1001 无曝光"},
		{ID: "b", Text: "计划 2002 消耗翻倍"},
		{ID: "c", QuoteID: "open-a", QuoteText: "1001", Text: "九点开始"},
		{ID: "d", QuoteID: "c", Text: "计划 3003 消耗异常"},
		{ID: "e", QuoteID: "b", Text: "昨天正常"},
		{ID: "f", Text: "还是不行"},
		{ID: "g", Text: "1001 曝光又跌了"},
		{ID: "h", Text: "谢谢"},
		{ID: "i", QuoteID: "a", QuoteText: "另一个问题"},
		{ID: "j", QuoteID: "lost", Text: "计划 4004 无曝光"},
		{ID: "k", Text: "计划 1001 和 3003 无曝光"},
		{ID: "l", QuoteID: "c", Text: "还是不行"},
	}
	got, err := ObserveMissions(samples)
	if err != nil || len(got.Suggestions) != len(samples) {
		t.Fatalf("replay: %v %+v", err, got)
	}
	for i, want := range []string{"new:G001", "new:G002", "attach:G001", "review:", "attach:G002", "review:", "review:", "ignore:", "review:", "review:", "review:", "attach:G001"} {
		row := got.Suggestions[i]
		if row.Action+":"+row.Group != want || row.Reason == "" {
			t.Errorf("sample %d: got %+v, want %s", i, row, want)
		}
	}
	for _, bad := range [][]MissionSample{{{}}, {{ID: "a"}, {ID: "a"}}, {{ID: "a", OpenID: "x"}, {ID: "x"}}, make([]MissionSample, 201)} {
		if _, err := ObserveMissions(bad); err == nil {
			t.Error("accepted ambiguous or oversized input")
		}
	}
}

func TestMissionObservationReadOnly(t *testing.T) {
	e, sub, _, _, _ := newMissionFlowTestEngine(t)
	sub.Source = dingconfig.SourceConfig{Type: "group", Target: "group", Profile: "corp"}
	e.cfg.Subscriptions[0] = sub
	rule := CCRule{ID: "test-cc", State: CCStateActive, StandID: "worker", Source: CCSource{Kind: CCSourceConversation, Ref: sub.ID}}
	e.ccs.byCC = map[string]ccBinding{rule.ID: {rule: rule}}
	s := &Server{engine: e}
	path := "/api/missions/observe?subscription_id=" + sub.ID + "&cc_id=" + rule.ID
	get := func(agent bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if agent {
			r.Header.Set(ProxySubscriptionHeader, sub.ID)
		}
		w := httptest.NewRecorder()
		s.json(s.handleMissionRecords)(w, r)
		return w
	}
	for i := range 7 {
		id := fmt.Sprint(i)
		m := platformapi.Message{ID: id, Content: "private payload", ConversationID: "group", Profile: "corp", CreateTimeUnixMilli: int64(i + 1)}
		item := &InboxItem{ID: "item" + id, CCID: rule.ID, StandID: rule.StandID, CCStacked: true, SubscriptionID: sub.ID, TriggeredMessageIDs: []string{id}, Message: m}
		switch i {
		case 1:
			item.Message.QuotedMessage = &platformapi.QuotedMessage{ID: "0"}
		case 2:
			item.Message.Profile = "other"
		case 3:
			item.TriggeredMessageIDs = nil
		case 4:
			item.CCID = "other"
		case 5:
			item.CCVersion = "stale"
		case 6:
			item.ConsoleOrigin = true
		}
		if err := e.store.UpsertItem(item); err != nil {
			t.Fatal(err)
		}
	}
	record := &MissionRecord{ID: "mission-example", OriginSubscriptionID: sub.ID, OriginItemID: "item0", Goal: "private goal", Endpoints: map[string]string{sub.ID: missionEndpointRef(sub)}}
	if _, err := e.store.createMissionRecord(t.Context(), record, e.store.ItemSnapshot("item0").CurrentRevision()); err != nil {
		t.Fatal(err)
	}
	before := len(e.store.ListInbox())
	for range 2 {
		w := get(false)
		var report MissionObservation
		if w.Code != 200 || strings.Contains(w.Body.String(), "private") || json.Unmarshal(w.Body.Bytes(), &report) != nil || len(report.Suggestions) != 2 {
			t.Fatalf("unexpected snapshot: %d %s", w.Code, w.Body)
		}
		if report.Suggestions[0].Action != "known" || report.Suggestions[1].Action != "attach" || report.Suggestions[1].Group != record.ID {
			t.Fatal(report)
		}
	}
	if len(e.store.ListInbox()) != before || len(e.store.state.MissionRecords) != 1 || get(true).Code != 403 {
		t.Fatal("mutation or agent access")
	}
	e.ccs.byCC = nil
	if get(false).Code != 403 {
		t.Fatal("unbound CC remained visible")
	}
}
