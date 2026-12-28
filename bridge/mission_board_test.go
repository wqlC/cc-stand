package bridge

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	agentruntime "github.com/alibaba/cc-stand/agent/runtime"
	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestMissionBoardLegacyReport(t *testing.T) {
	e, sub, _, _, _ := newMissionFlowTestEngine(t)
	ctx := t.Context()
	b := &missionBoard{Binding: "legacy", Tasks: []boardTask{{
		ID: "T1", State: "waiting", Inputs: []boardInput{{"i", "m"}},
		Run: &taskRun{Skill: "lookup", Status: "waiting", Summary: "old result", Reply: "old draft"},
	}}}
	for _, op := range []string{"detach", "note"} {
		tx, err := e.store.db.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = persistBoard(ctx, tx, sub.ID, b); err != nil {
			t.Fatal(err)
		}
		tx, err = e.store.db.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		b, err = readBoard(ctx, tx, sub.ID, "legacy")
		tx.Rollback()
		if err != nil {
			t.Fatal(err)
		}
		if err = b.apply(boardChange{Op: op, TaskID: "T1", Input: boardInput{"i", "m"}, Note: "note"}); err != nil {
			t.Fatal(err)
		}
		task := b.Tasks[0]
		if task.Run != nil || len(task.History) != 1 || task.History[0].Summary != "old result" || task.History[0].At != 0 {
			t.Fatal("lost or duplicated legacy result")
		}
	}
}

func TestMissionBoardIsolationAndRecovery(t *testing.T) {
	e, sub, _, _, _ := newMissionFlowTestEngine(t)
	sub.Source = dingconfig.SourceConfig{Type: "group", Target: "g", Profile: "p"}
	e.cfg.Subscriptions[0] = sub
	rule := CCRule{ID: "cc", State: CCStateActive, StandID: "worker", Source: CCSource{Kind: CCSourceConversation, Ref: sub.ID}}
	e.ccs.byCC = map[string]ccBinding{"cc": {rule: rule}}
	for _, id := range []string{"a", "b", "c", "d"} {
		m := platformapi.Message{ID: id, Profile: "p", ConversationID: "g", Content: "private text" + id}
		item := &InboxItem{ID: "i" + id, SubscriptionID: sub.ID, CCID: rule.ID, StandID: rule.StandID, CCStacked: true, CCVersion: ccVersion(rule), TriggeredMessageIDs: []string{id}, Message: m}
		if err := e.store.UpsertItem(item); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{engine: e, config: e.cfg}
	path := "/api/missions/assist?subscription_id=" + sub.ID + "&cc_id=cc"
	call := func(change *boardChange, proxy bool, want int) missionBoard {
		t.Helper()
		method := "GET"
		if change != nil {
			method = "POST"
		}
		data, _ := json.Marshal(change)
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("Content-Type", "application/json")
		if proxy {
			req.Header.Set(ProxySubscriptionHeader, sub.ID)
		}
		w := httptest.NewRecorder()
		s.json(s.handleMissionRecords)(w, req)
		if w.Code != want || bytes.Contains(w.Body.Bytes(), []byte("private text")) {
			t.Fatalf("code %d want %d: %s", w.Code, want, w.Body)
		}
		var board missionBoard
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &board) != nil {
			t.Fatal(w.Body)
		}
		return board
	}
	before := len(e.store.ListInbox())
	b := call(nil, false, 200)
	a := boardInput{"ia", "a"}
	c := boardChange{Op: "create", Binding: b.Binding, Title: "曝光", Input: a}
	call(&c, true, 403)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := e.missionBoard(t.Context(), sub.ID, "cc", &c)
			results <- err
		}()
	}
	first, second := <-results, <-results
	if !(first == nil && second == errBoardConflict || second == nil && first == errBoardConflict) {
		t.Fatalf("concurrent create: %v, %v", first, second)
	}
	b = call(nil, false, 200)
	if len(b.Tasks) != 1 || b.Revision != 1 {
		t.Fatal(b)
	}
	call(&c, false, 409)
	apply := func(ch boardChange, want int) {
		t.Helper()
		ch.Binding = b.Binding
		ch.Revision = b.Revision
		got := call(&ch, false, want)
		if want == 200 {
			b = got
		}
	}
	id := b.Tasks[0].ID
	apply(boardChange{Op: "create", Title: "重复", Input: a}, 409)
	apply(boardChange{Op: "create", Title: "错误引用", Input: boardInput{"ib", "c"}}, 409)
	apply(boardChange{Op: "create", Title: "消耗", Input: boardInput{"ib", "b"}}, 200)
	apply(boardChange{Op: "note", TaskID: id, Note: "等截图"}, 200)
	apply(boardChange{Op: "state", TaskID: id, State: "waiting"}, 200)
	apply(boardChange{Op: "attach", TaskID: b.Tasks[1].ID, Input: boardInput{"id", "d"}}, 200)
	apply(boardChange{Op: "attach", TaskID: id, Input: boardInput{"ic", "c"}}, 200)
	if b.Tasks[0].State != "open" || len(b.Tasks[0].Inputs) != 2 || len(b.Tasks[1].Inputs) != 2 || b.Tasks[1].Note != "" {
		t.Fatal(b)
	}
	apply(boardChange{Op: "state", TaskID: id, State: "done"}, 200)
	apply(boardChange{Op: "detach", TaskID: id, Input: a}, 409)
	if len(e.store.ListInbox()) != before || len(e.store.state.MissionRecords) != 0 {
		t.Fatal("side effects")
	}
	changed := rule
	changed.StandID = "other"
	e.ccs.byCC["cc"] = ccBinding{rule: changed}
	if len(call(nil, false, 200).Tasks) != 0 {
		t.Fatal("cross stand")
	}
	call(&c, false, 409)
	e.ccs.byCC["cc"] = ccBinding{rule: rule}
	dir := e.store.dataDir
	if err := e.store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e.store = store
	if !reflect.DeepEqual(call(nil, false, 200), b) {
		t.Fatal("cold recovery")
	}
	apply(boardChange{Op: "state", TaskID: id, State: "open"}, 200)
	testBoardAnalysis(t, s, b, sub.ID)
	apply(boardChange{Op: "detach", TaskID: id, Input: a}, 200)
	if len(b.Tasks[0].Inputs) != 1 || b.Tasks[0].Note != "等截图" {
		t.Fatal(b)
	}
	tx, err := store.db.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = cleanupDatabaseTx(tx, SubscriptionCleanupJob{SubscriptionID: sub.ID}, true, false); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(call(nil, false, 200).Tasks) != 0 {
		t.Fatal("cleanup left private data")
	}
}

func testBoardAnalysis(t *testing.T, s *Server, b missionBoard, sub string) {
	const name = "board-fake"
	e := s.engine
	e.cfg.Subscriptions[0].ProxyAgent = name
	e.cfg.Agents[name] = dingconfig.AgentConfig{Type: name}
	var dirs []string
	var revoke bool
	var output string
	var want []string
	registerTestAgent(t, name, func(opts map[string]any) (agentruntime.Agent, error) {
		dir, _ := opts["work_dir"].(string)
		if dir == "" || opts["system_prompt"] != boardInstructions {
			t.Error("unsafe workspace")
		}
		dirs = append(dirs, dir)
		return &stubAgent{behaviors: []stubBehavior{{respond: func(prompt string) string {
			var payload struct{ Inputs []string }
			if json.Unmarshal([]byte(prompt), &payload) != nil || !reflect.DeepEqual(payload.Inputs, want) {
				t.Error("mixed evidence")
			}
			if revoke {
				e.ccs.mu.Lock()
				delete(e.ccs.byCC, "cc")
				e.ccs.mu.Unlock()
			}
			return output
		}}}}, nil
	})
	run := func(index, status int) {
		t.Helper()
		data, _ := json.Marshal(boardAnalysis{Binding: b.Binding, Revision: b.Revision, TaskID: b.Tasks[index].ID})
		req := httptest.NewRequest("POST", "/api/missions/assist/analyze?subscription_id="+sub+"&cc_id=cc", bytes.NewReader(data))
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.json(s.handleMissionRecords)(w, req)
		if w.Code != status || bytes.Contains(w.Body.Bytes(), []byte("合成结论")) != (status == 200) {
			t.Fatalf("unexpected analysis %d %s", w.Code, w.Body)
		}
	}
	output = `{"summary":"合成结论"}`
	want = []string{"private texta", "private textc"}
	s.boardAnalysisMu.Lock()
	run(0, 409)
	s.boardAnalysisMu.Unlock()
	run(0, 200)
	want = []string{"private textb", "private textd"}
	run(1, 200)
	output = `{"summary":"合成结论","send":true}`
	run(1, 502)
	output = `{"summary":"合成结论"}`
	old := e.ccs.byCC["cc"]
	revoke = true
	run(1, 403)
	e.ccs.byCC["cc"] = old
	if len(dirs) != 4 || dirs[0] == dirs[1] {
		t.Fatal("session reuse")
	}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("workspace remained")
		}
	}
}
