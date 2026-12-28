package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	agentruntime "github.com/alibaba/cc-stand/agent/runtime"
	"github.com/alibaba/cc-stand/bridge/tree"
	"github.com/alibaba/cc-stand/dingconfig"
	platformapi "github.com/alibaba/cc-stand/platform"
)

const createAuto = `{"action":"create","ref":"","title":"计划 71001 无曝光","reason":"新问题"}`
const attachAuto = `{"action":"attach","ref":"C1","title":"","reason":"同一问题的进展"}`

func TestMissionBoardLongTaskKeepsFirstAndRecent(t *testing.T) {
	task := boardTask{ID: "T1", State: "open"}
	var samples []MissionSample
	for i := 1; i <= 32; i++ {
		id := fmt.Sprint(i)
		task.Inputs = append(task.Inputs, boardInput{id, id})
		if i == 1 || i >= 4 {
			samples = append(samples, MissionSample{ID: id, itemID: id, Text: id})
		}
	}
	b := &missionBoard{Tasks: []boardTask{task}}
	a := boardAnalysis{TaskID: task.ID}
	if err := a.collect(b, samples); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Inputs  []string
		Omitted bool `json:"earlier_updates_omitted"`
	}
	if json.Unmarshal(a.payload, &got) != nil || !got.Omitted || len(got.Inputs) != 30 ||
		got.Inputs[0] != "1" || got.Inputs[1] != "4" || got.Inputs[29] != "32" || len(b.Tasks[0].Inputs) != 32 {
		t.Fatal("expected first and latest updates without changing task history")
	}
	if a.collect(b, samples[1:]) == nil {
		t.Fatal("missing first message must block analysis")
	}
}

func TestMissionBoardAutomaticLifecycle(t *testing.T) {
	e, sub, _, _, _ := newMissionFlowTestEngine(t)
	ctx := t.Context()
	sub.Source = dingconfig.SourceConfig{Type: "group", Target: "g", Profile: "p"}
	sub.ProxyAgent = "fake-auto"
	e.cfg.Subscriptions[0] = sub
	e.cfg.Agents[sub.ProxyAgent] = dingconfig.AgentConfig{Type: sub.ProxyAgent}
	rule := CCRule{ID: "cc", State: CCStateActive, StandID: "worker", Source: CCSource{Kind: CCSourceConversation, Ref: sub.ID}}
	rule.Prompt = "仅处理本组交办"
	e.ccs.byCC = map[string]ccBinding{"cc": {
		rule: rule, stand: tree.Stand{Name: "项目助手"}, workDir: "secret",
		agents: []tree.Doc{{Path: "secret", Content: "团队约定"}, {Content: "本助手职责"}},
	}}
	read := func() *missionBoard {
		b, err := e.missionBoard(ctx, sub.ID, "cc", nil)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	edit := func(c boardChange) {
		b := read()
		c.Binding = b.Binding
		c.Revision = b.Revision
		if _, err := e.missionBoard(ctx, sub.ID, "cc", &c); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() {
		if err := e.scanBoards(ctx); err != nil {
			t.Fatal(err)
		}
	}
	put := func(id, text, quote string) {
		m := platformapi.Message{ID: id, OpenMessageID: "open" + id, Profile: "p", ConversationID: "g", Content: text, CreateTimeUnixMilli: time.Now().UnixMilli()}
		if quote != "" {
			m.QuotedMessage = &platformapi.QuotedMessage{ID: quote}
		}
		item := &InboxItem{ID: "i" + id, SubscriptionID: sub.ID, CCID: rule.ID, StandID: rule.StandID, CCStacked: true, CCVersion: ccVersion(rule), TriggeredMessageIDs: []string{id}, Message: m}
		if err := e.store.UpsertItem(item); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	registerTestAgent(t, sub.ProxyAgent, func(opts map[string]any) (agentruntime.Agent, error) {
		if opts["system_prompt"] != autoInstructions {
			t.Error("wrong instructions")
		}
		calls++
		reply := attachAuto
		if calls == 4 {
			reply = `{"action":"review","ref":"","title":"","reason":"对象变化"}`
		}
		if calls == 1 {
			reply = createAuto
		}
		return &stubAgent{behaviors: []stubBehavior{{respond: func(prompt string) string {
			for _, part := range []string{"项目助手", "仅处理本组交办", `"responsibilities":["团队约定","本助手职责"]`} {
				if strings.Contains(prompt, part) {
					t.Errorf("business context leaked: %q", part)
				}
			}
			if strings.Contains(prompt, "secret") || strings.Contains(prompt, sub.ID) {
				t.Error("private context escaped")
			}
			return reply
		}}}}, nil
	})
	put("old", "历史 secret", "")
	scan()
	if read().Revision != 0 || calls != 0 {
		t.Fatal("default on")
	}
	edit(boardChange{Op: "automation", Mode: "semantic"})
	time.Sleep(3 * time.Millisecond)
	put("a", "计划 71001 没曝光", "")
	scan()
	b := read()
	if calls != 1 || len(b.Tasks) != 1 || len(b.Auto.Decisions) != 1 || b.Tasks[0].Inputs[0].MessageID != "a" {
		t.Fatalf("create: %+v calls %d", b, calls)
	}
	id := b.Tasks[0].ID
	edit(boardChange{Op: "note", TaskID: id, Note: "secret"})
	edit(boardChange{Op: "state", TaskID: id, State: "waiting"})
	put("b", "从九点开始", "opena")
	scan()
	if calls != 2 || read().Tasks[0].State != "open" {
		t.Fatal("trusted quote")
	}
	put("c", "计划 71001 到现在都没量", "")
	scan()
	put("d", "计划 82002 消耗异常", "a")
	scan()
	scan()
	b = read()
	if calls != 4 || len(b.Tasks[0].Inputs) != 3 || len(b.Auto.Decisions) != 4 || b.Auto.Decisions[3].Task != "" {
		t.Fatalf("routing: %+v calls %d", b.Auto, calls)
	}
	edit(boardChange{Op: "detach", TaskID: id, Input: boardInput{"ic", "c"}})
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
	scan()
	if calls != 4 || len(read().Tasks[0].Inputs) != 2 || read().Auto.Decisions[2].Original != id {
		t.Fatal("correction lost")
	}
	// Finish a worker attempt during a pending semantic classification.
	edit(boardChange{Op: "worker", Skill: reviewKey})
	edit(boardChange{Op: "run", TaskID: id})
	put("during", "计划 71001 还是无曝光", "")
	pending := &boardJob{}
	req := boardChange{Binding: b.Binding, job: pending}
	reserved, err := e.missionBoard(ctx, sub.ID, "cc", &req)
	if err != nil || pending.payload == nil {
		t.Fatal("missing concurrent reservation", err)
	}
	w := &taskWork{now: time.Now()}
	sc := boardScope{sub.ID, "cc", b.Binding}
	if err := e.taskStep(ctx, sc, w); err != nil || w.runID == "" {
		t.Fatal("missing concurrent execution", err)
	}
	w.finish = true
	w.result = taskResult{Status: "waiting", Summary: "initial"}
	if err := e.taskStep(ctx, sc, w); err != nil {
		t.Fatal(err)
	}
	pending.finish, pending.answer, req.Revision = true, attachAuto, reserved.Revision
	updated, err := e.missionBoard(ctx, sub.ID, "cc", &req)
	if err != nil || len(updated.Tasks[0].Inputs) != 3 || updated.Tasks[0].Run.Status != "queued" || updated.Tasks[0].Run.Summary != "initial" {
		t.Fatal("worker completion lost the new supplement", err)
	}
	edit(boardChange{Op: "detach", TaskID: id, Input: boardInput{"iduring", "during"}})
	put("e", "计划 71001 补充", "")
	job := &boardJob{}
	request := boardChange{Binding: b.Binding, job: job}
	claimed, err := e.missionBoard(ctx, sub.ID, "cc", &request)
	if err != nil || job.payload == nil {
		t.Fatal("reservation", err)
	}
	scan()
	if calls != 4 {
		t.Fatal("reservation repeated")
	}
	job.finish = true
	job.answer = attachAuto
	request.Revision = claimed.Revision
	edit(boardChange{Op: "automation", Mode: "off"})
	if _, err = e.missionBoard(ctx, sub.ID, "cc", &request); err != errBoardConflict {
		t.Fatal("late result accepted")
	}
	put("f", "继续", "a")
	scan()
	if len(read().Tasks[0].Inputs) != 2 || calls != 4 {
		t.Fatal("off")
	}
	stop := e.startBoardAutomation(context.Background())
	stop()
}

func TestMissionBoardBatchStopsAtReservation(t *testing.T) {
	b := &missionBoard{Auto: &boardAutomation{Mode: "semantic", Since: 10}, Tasks: []boardTask{
		{ID: "T1", Title: "计划 71001", State: "waiting", Inputs: []boardInput{{"ia", "a"}}},
	}}
	samples := []MissionSample{
		{ID: "a", itemID: "ia", Text: "计划 71001 没曝光", AtMS: 1},
		{ID: "d", itemID: "id", Text: "核对过了", QuoteID: "c", AtMS: 40},
		{ID: "c", itemID: "ic", Text: "计划 71001 补充", AtMS: 30},
		{ID: "b", itemID: "ib", Text: "早上开始", QuoteID: "a", AtMS: 20},
	}
	advance := func(job *boardJob) {
		t.Helper()
		changed, err := job.step(b, samples, dingconfig.AgentConfig{}, nil, time.Now())
		if err != nil || !changed {
			t.Fatal("no progress", err)
		}
	}
	first := &boardJob{}
	advance(first)
	if first.input.MessageID != "b" || !strings.Contains(string(first.payload), `"quote_ref":"C1"`) {
		t.Fatal("missing quote context")
	}
	first.finish, first.answer = true, attachAuto
	advance(first)
	j := &boardJob{}
	advance(j)
	if j.payload == nil || j.input.MessageID != "c" || len(b.Auto.Decisions) != 2 || len(b.Tasks[0].Inputs) != 2 {
		t.Fatal("batch crossed model reservation")
	}
	j.finish, j.answer = true, attachAuto
	advance(j)
	if len(b.Auto.Decisions) != 2 || len(b.Tasks[0].Inputs) != 3 {
		t.Fatal("model return processed another message")
	}
	last := &boardJob{}
	advance(last)
	last.finish, last.answer = true, attachAuto
	advance(last)
	if b.Auto.Decisions[2].Task != "T1" || len(b.Tasks[0].Inputs) != 4 {
		t.Fatal("follow-up lost its anchor")
	}
}

func TestMissionBoardAutoGuards(t *testing.T) {
	base := MissionSample{ID: "a", itemID: "ia", OpenID: "open", Text: "支付网关超时", AtMS: 3}
	input := MissionSample{ID: "b", itemID: "ib", Text: "支付网关刚恢复", AtMS: 4}
	task := boardTask{ID: "T", Title: "支付网关", State: "waiting", Inputs: []boardInput{{"ia", "a"}}}
	route := func(mode string, tasks []boardTask, samples ...MissionSample) boardRoute {
		return prepareBoardRoute(&missionBoard{Auto: &boardAutomation{Mode: mode}, Tasks: tasks}, samples, boardInput{"ib", "b"})
	}
	tasks := []boardTask{task}
	if r := route("quote", tasks, base, input); r.payload != nil || r.task != "" {
		t.Fatal("quote-only mode admitted semantic inference")
	}
	r := route("semantic", tasks, base, input)
	if r.payload == nil {
		t.Fatal("missing named component")
	}
	r.classify(attachAuto)
	if r.task != "T" {
		t.Fatal("named component not matched")
	}

	input.QuoteID = "open"
	duplicate := MissionSample{ID: "open", itemID: "other"}
	if r := route("semantic", tasks, base, input, duplicate); !strings.Contains(string(r.payload), `"quote_missing":true`) || strings.Contains(string(r.payload), `"quote":`) {
		t.Fatal("non-unique alias accepted")
	}
	if r := route("quote", tasks, base, input); r.task != "T" || r.payload != nil {
		t.Fatal("verified quote failed")
	}
	tasks[0].State = "stopped"
	if r := route("semantic", tasks, base, input); len(r.candidates) != 0 || r.task != "" {
		t.Fatal("stopped task resumed")
	}
}

func TestMissionBoardRouteSafety(t *testing.T) {
	b := &missionBoard{Auto: &boardAutomation{Mode: "semantic", Since: 1}, Tasks: []boardTask{{ID: "a", Title: "计划 71001", State: "open", Inputs: []boardInput{{"ia", "a"}}}}}
	for _, tc := range []struct{ text, quote, raw, want string }{
		{"计划 71001 还没恢复", "", attachAuto, "a"},
		{"计划 71001 还没恢复", "", strings.Replace(createAuto, `"ref":""`, `"ref":"C1"`, 1), ""},
		{"计划 71001 还没恢复", "", strings.Replace(attachAuto, "attach", "other", 1), ""},
		{"计划 71001 还没恢复", "", strings.Replace(attachAuto, "C1", "C2", 1), ""},
		{"计划 71001 还没恢复", "", strings.Replace(attachAuto, `"title":""`, `"title":null`, 1), ""},
		{"计划 71001 还没恢复", "", strings.Replace(attachAuto, "{", `{"send":true,`, 1), ""},
		{"计划 71001 消耗上涨", "a", "", ""},
		{"计划 71001 与计划 82002", "a", "", ""},
		{"不是这个问题", "a", "", ""},
		{"九点开始", "a", attachAuto, "a"},
		{"九点开始", "missing", "", ""},
		{"还是不行", "", `{"action":"review","ref":"","title":"","reason":"指代不明"}`, ""},
	} {
		samples := []MissionSample{{ID: "a", itemID: "ia", Text: "计划 71001 无曝光"}, {ID: "x", itemID: "ix", Text: tc.text, QuoteID: tc.quote}}
		route := prepareBoardRoute(b, samples, boardInput{"ix", "x"})
		if route.payload != nil {
			route.classify(tc.raw)
		}
		if route.task != tc.want || route.title != "" {
			t.Errorf("unexpected decision for %q: %q %q", tc.text, route.task, route.title)
		}
	}
	now := time.Now()
	for i := 0; i < 12; i++ {
		b.Auto.Decisions = append(b.Auto.Decisions, boardDecision{Input: boardInput{MessageID: fmt.Sprint(i)}, Called: now.UnixMilli()})
	}
	job := &boardJob{}
	changed, err := job.step(b, []MissionSample{{ID: "a", itemID: "ia", Text: "计划 71001 无曝光"}, {ID: "x", itemID: "ix", AtMS: 2, Text: "计划 71001 补充"}}, dingconfig.AgentConfig{}, nil, now)
	if err != nil || !changed || job.payload != nil || len(b.Auto.Decisions) != 12 || b.Auto.WaitUntil != now.Add(time.Hour).UnixMilli() {
		t.Fatal("budget not enforced")
	}
	job = &boardJob{}
	changed, err = job.step(b, []MissionSample{{ID: "a", itemID: "ia", Text: "计划 71001 无曝光"}, {ID: "x", itemID: "ix", AtMS: 2, Text: "计划 71001 补充"}}, dingconfig.AgentConfig{}, nil, now.Add(time.Hour))
	if err != nil || !changed || job.payload == nil || job.input.MessageID != "x" || b.Auto.WaitUntil != 0 {
		t.Fatal("waiting input lost")
	}
}

func TestMissionBoardSemanticContext(t *testing.T) {
	b := &missionBoard{Auto: &boardAutomation{Mode: "semantic"}}
	msg := strings.Repeat("规则 178945，任务 123456，2026年曝光和消耗变化。", 100)
	samples := []MissionSample{{ID: "x", itemID: "ix", Text: msg}}
	for i := range 5 {
		id := fmt.Sprint(i)
		b.Tasks = append(b.Tasks, boardTask{ID: "private" + id, State: "open", Title: "报警" + id,
			Note: "private note", Run: &taskRun{Summary: "private report"},
			Inputs: []boardInput{{"i" + id, id}, {"ij" + id, "j" + id}}})
		samples = append(samples, MissionSample{ID: id, itemID: "i" + id, Text: "首条" + id},
			MissionSample{ID: "j" + id, itemID: "ij" + id, Text: "最近补充" + id})
	}
	b.Tasks[4].State = "stopped"
	r := prepareBoardRoute(b, samples, boardInput{"ix", "x"})
	var data struct {
		Message    string
		Candidates []autoCandidate
	}
	if json.Unmarshal(r.payload, &data) != nil || data.Message != msg || len(data.Candidates) != 4 ||
		data.Candidates[3].Latest != "最近补充3" || strings.Contains(string(r.payload), "private") {
		t.Fatal("incorrect message, candidates or privacy boundary")
	}
	r.classify(strings.Replace(attachAuto, "C1", "C4", 1))
	if r.task != "private3" {
		t.Fatal("fourth candidate unavailable")
	}
	for _, text := range []string{"嗯", "这个还是一样", "昨晚开始告警，服务不可用"} {
		samples[0].Text = text
		if prepareBoardRoute(b, samples, boardInput{"ix", "x"}).payload == nil {
			t.Fatal("text blocked before classification")
		}
	}
}

func TestMissionBoardNoBusinessFilter(t *testing.T) {
	if strings.Contains(autoSchema, `"ignore"`) {
		t.Fatal("classifier cannot discard CC input")
	}
	r := boardRoute{}
	r.classify(`{"action":"ignore","ref":"","title":"","reason":"outside scope"}`)
	b, d := &missionBoard{}, &boardDecision{}
	r.commit(b, d)
	if d.Passive || d.Task != "" || d.Reason == "" || len(b.Tasks) != 0 {
		t.Fatal("unsupported action must remain unresolved")
	}
}

func TestMissionBoardProgressDoesNotRestart(t *testing.T) {
	run := &taskRun{ID: "running", Status: "running"}
	b := &missionBoard{Auto: &boardAutomation{Mode: "semantic", Since: 1}, Worker: &boardWorker{Skill: reviewKey}, Tasks: []boardTask{
		{ID: "stale", State: "waiting", Inputs: []boardInput{{"old", "old"}}},
		{ID: "live", State: "open", Inputs: []boardInput{{"a", "a"}}, Run: run},
	}}
	rows := []MissionSample{{ID: "a", itemID: "a", Text: "首报", AtMS: 1}, {ID: "b", itemID: "b", Text: "排查结论", AtMS: 2}}
	d := boardDecision{Input: boardInput{"b", "b"}}
	r := prepareBoardRoute(b, rows, d.Input)
	if len(r.candidates) != 1 || r.candidates[0].task != "live" {
		t.Fatal("stale candidate blocks new input")
	}
	r.classify(strings.Replace(attachAuto, "attach", "record", 1))
	r.commit(b, &d)
	b.Auto.Decisions = append(b.Auto.Decisions, d)
	if !d.Passive || d.Task != "live" || b.Tasks[1].Run != run || len(b.Tasks[1].Inputs) != 1 {
		t.Fatal("receipt changed execution")
	}
	rows = append(rows, MissionSample{ID: "c", itemID: "c", Text: "请复查", QuoteID: "b", AtMS: 3})
	r = prepareBoardRoute(b, rows, boardInput{"c", "c"})
	if !strings.Contains(string(r.payload), `"quote_ref":"C1"`) {
		t.Fatal("lost progress quote")
	}
	r.classify(attachAuto)
	r.commit(b, &boardDecision{Input: boardInput{"c", "c"}})
	if len(b.Tasks[1].Inputs) != 2 || b.Tasks[1].Run.Status != "queued" {
		t.Fatal("explicit recheck not queued")
	}
	rows = append(rows, MissionSample{ID: "d", itemID: "d", Text: "这个", QuoteID: "old", AtMS: 4})
	if r := prepareBoardRoute(b, rows, boardInput{"d", "d"}); r.payload != nil {
		t.Fatal("missing quoted task must stay uncertain")
	}
}

func TestMissionBoardHistoryKeepsProcessing(t *testing.T) {
	b := &missionBoard{Auto: &boardAutomation{Mode: "semantic", Since: 1}}
	rows := []MissionSample{}
	for i := 0; i < 1001; i++ {
		id := fmt.Sprint(i)
		c := boardChange{Op: "create", Title: "t", Input: boardInput{id, id}}
		if err := b.apply(c); err != nil {
			t.Fatal(i, err)
		}
		b.Auto.manual(b, c)
		b.Revision++
		if i < 900 {
			b.Tasks[i].State = "done"
		}
		rows = append(rows, MissionSample{ID: id, itemID: id, Text: "告警", AtMS: 2})
	}
	rows = append(rows, MissionSample{ID: "next", itemID: "next", Text: "收到", AtMS: 3, QuoteID: "900"})
	j := boardJob{}
	now := time.Now()
	advance := func() {
		t.Helper()
		ok, err := j.stepOne(b, rows, dingconfig.AgentConfig{}, nil, now)
		if err != nil || !ok {
			t.Fatal(err)
		}
	}
	advance()
	if j.input.MessageID != "next" || !strings.Contains(string(j.payload), `"quote_ref":"C1"`) || !strings.Contains(string(j.payload), `"earlier_tasks_omitted"`) {
		t.Fatal("history stopped progress or lost quote")
	}
	j.answer = `{"action":"record","ref":"C1","title":"","reason":"收到回执"}`
	j.finish = true
	advance()
	if !b.Auto.Decisions[1001].Passive {
		t.Fatal("ack needs review")
	}
	j = boardJob{}
	if ok, err := j.stepOne(b, rows, dingconfig.AgentConfig{}, nil, now); err != nil || ok {
		t.Fatal("duplicate after history limit")
	}
}
