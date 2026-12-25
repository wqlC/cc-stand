package bridge

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestAdvancedCCTriggerRoundTrip(t *testing.T) {
	s, _, sub, cc := consoleTargetFixture(t)
	cc.When = CCWhen{TriggerScope: "all", TriggerMatch: &dingconfig.TriggerMatch{All: []dingconfig.TriggerMatch{
		{Field: "sender_open_id", NotIn: []string{"blocked"}},
		{Field: "mentioned_open_ids", In: []string{"D", "E"}},
		{Any: []dingconfig.TriggerMatch{{Contains: "曝光"}, {Contains: "消耗"}}},
	}}}
	body, err := json.Marshal(cc)
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	path := "/api/cc/" + cc.ID
	requireStandAPIStatus(t, standAPIRequest(handler, "PUT", path, string(body), nil), 200)
	got := standAPIRequest(handler, "GET", path, "", nil)
	requireStandAPIStatus(t, got, 200)
	if !strings.Contains(got.Body.String(), "mentioned_open_ids") {
		t.Fatal("CC lost mention filter")
	}
	s.engine.reloadCCs()
	live := s.engine.applyCCTakeover(sub)
	for _, tc := range []struct {
		from, mention, text string
		want                bool
	}{
		{"blocked", "E", "曝光", false},
		{"ok", "E", "无消耗", true},
		{"ok", "X", "@D 曝光", false},
		{"ok", "D", "点击", false},
	} {
		m := platformapi.Message{SenderOpenID: tc.from, Content: tc.text, Raw: map[string]any{"atOpenDingTalkIds": []string{tc.mention}}}
		if s.engine.messageTriggers(live, m, false, false, nil) != tc.want {
			t.Fatalf("unexpected live verdict after reload: %+v", tc)
		}
	}
}

func TestAdvancedCCTrigger(t *testing.T) {
	const expr = `{"all":[{"field":"sender_open_id","in":["A","B","C"]},{"field":"mentioned_open_ids","in":["D","E","F"]},{"contains":"g"},{"contains":"h"},{"contains":"i"}]}`
	var rule dingconfig.TriggerMatch
	if err := json.Unmarshal([]byte(expr), &rule); err != nil {
		t.Fatal(err)
	}
	if err := dingconfig.ValidateTriggerMatch(&rule); err != nil {
		t.Fatal(err)
	}
	if dingconfig.ValidateTriggerMatch(&dingconfig.TriggerMatch{Field: "mentioned_open_ids", Contains: "D"}) == nil {
		t.Fatal("accepted substring on ID set")
	}
	e, sub := triggerMatchEngine(t, "all", nil, &rule)
	for _, tc := range []struct {
		id, from, text string
		tags           any
		want           bool
	}{
		{"fake", "A", "@D g h i", nil, false},
		{"wrong", "X", "g h i", []string{"D"}, false},
		{"partial", "A", "g i", []string{"D"}, false},
		{"other", "B", "g h i", []string{"d", "DX"}, false},
		{"invalid", "C", "g h i", []any{"D", 123}, false},
		{"ok", "C", "i h G", []any{"X", "F"}, true},
	} {
		m := platformapi.Message{ID: tc.id, SenderOpenID: tc.from, Content: tc.text, ConversationID: "cid-synthetic", CreateTimeUnixMilli: 1000, Raw: map[string]any{"atOpenDingTalkIds": tc.tags, "private": "sensitive"}}
		if e.matchesTrigger(sub, m, true) != tc.want {
			t.Fatal(tc.id)
		}
		if _, skip := e.classifyRoute(sub, m, false, nil); skip == tc.want {
			t.Fatal("semantic gate", tc.id)
		}
		if _, err := e.store.PersistMessages(sub.ID, []platformapi.Message{m}, 0); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{engine: e}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/cc-trigger-preview", strings.NewReader(`{"subscription_id":"`+sub.ID+`","trigger_match":`+expr+`}`))
	s.json(s.handleCCTriggerPreview)(w, r)
	var rows []struct {
		ID      string
		Matched bool
		Checks  []bool
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 6 || strings.Contains(w.Body.String(), "sensitive") {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	for _, row := range rows {
		if len(row.Checks) != 5 || (row.ID == "fake" && (row.Checks[1] || !row.Checks[4])) {
			t.Fatal("missing or incorrect condition breakdown", row)
		}
		if row.Matched != (row.ID == "ok") || e.store.Seen(sub.ID, row.ID) {
			t.Fatal("preview mismatch or side effect", row)
		}
	}
}
