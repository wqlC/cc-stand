package bridge

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/alibaba/cc-stand/dingconfig"
)

type boardAutomation struct {
	CCID      string          `json:"cc_id"`
	Mode      string          `json:"mode"`
	Since     int64           `json:"since_ms"`
	Decisions []boardDecision `json:"decisions,omitempty"`
	WaitUntil int64           `json:"wait_until_ms,omitempty"`
}

type boardDecision struct {
	Input    boardInput `json:"input"`
	Task     string     `json:"task,omitempty"`
	Reason   string     `json:"reason"`
	Called   int64      `json:"called_ms,omitempty"`
	Original string     `json:"original,omitempty"`
	Passive  bool       `json:"passive,omitempty"` // acknowledged without another execution
}

func (a *boardAutomation) enabled() bool {
	return a.Since > 0 && (a.Mode == "quote" || a.Mode == "semantic")
}

func (a *boardAutomation) manual(b *missionBoard, c boardChange) {
	task := c.TaskID
	switch c.Op {
	case "create":
		task = b.Tasks[len(b.Tasks)-1].ID
	case "attach":
	case "detach":
		task = ""
	default:
		return
	}
	for i, d := range a.Decisions {
		if d.Input.MessageID == c.Input.MessageID {
			a.Decisions[i].Task = task
			a.Decisions[i].Reason = "人工调整"
			a.Decisions[i].Passive = false
			return
		}
	}
	a.Decisions = append(a.Decisions, boardDecision{Input: c.Input, Task: task, Reason: "人工调整"})
}

type boardScope struct{ sub, cc, binding string }

// Read keys only. Stale rows are never authority for model access.
func (s *Store) autoScopes(ctx context.Context) ([]boardScope, error) {
	return s.boardScopes(ctx, false)
}

func (s *Store) boardScopes(ctx context.Context, worker bool) ([]boardScope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, nil
	}
	var exists bool
	if err := s.db.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='mission_boards')").Scan(&exists); err != nil || !exists {
		return nil, err
	}
	query := `SELECT sub_id,json_extract(CAST(data AS TEXT),'$.auto.cc_id'),binding FROM mission_boards
 WHERE json_extract(CAST(data AS TEXT),'$.auto.mode') IN ('quote','semantic') ORDER BY sub_id,binding`
	if worker {
		query = `SELECT sub_id,json_extract(CAST(data AS TEXT),'$.worker.cc_id'),binding FROM mission_boards
 WHERE json_extract(CAST(data AS TEXT),'$.worker.skill') <> '' ORDER BY sub_id,binding`
	}
	rows, err := s.db.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scopes []boardScope
	for rows.Next() {
		var sc boardScope
		if err := rows.Scan(&sc.sub, &sc.cc, &sc.binding); err != nil {
			return nil, err
		}
		scopes = append(scopes, sc)
	}
	return scopes, rows.Err()
}

// One worker per daemon generation. No link to the inbox dispatch queue.
func (e *Engine) startBoardAutomation(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := e.scanBoards(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("任务自动归单扫描未完成")
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (e *Engine) scanBoards(ctx context.Context) error {
	scopes, err := e.store.autoScopes(ctx)
	if err != nil {
		return err
	}
	var last error
	for _, sc := range scopes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := e.routeBoard(ctx, sc); err != nil && !errors.Is(err, errBoardConflict) && err.Error() != "mission_access_denied" {
			last = err
		}
	}
	return last
}

type boardJob struct {
	cc      ccBinding
	finish  bool
	input   boardInput
	profile dingconfig.AgentConfig
	payload []byte
	answer  string
}

func (e *Engine) routeBoard(ctx context.Context, sc boardScope) error {
	job := &boardJob{}
	change := boardChange{Binding: sc.binding, job: job}
	board, err := e.missionBoard(ctx, sc.sub, sc.cc, &change)
	if err != nil || job.payload == nil {
		return err
	}
	// Reservation committed before launching. Neither cancellation nor a lost
	// response should cause another model call on restart.
	call, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, err := e.runToolless(call, job.profile, autoInstructions, autoSchema, job.payload)
	if err == nil && call.Err() == nil {
		job.answer = raw
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	job.finish = true
	change.Revision = board.Revision
	_, err = e.missionBoard(ctx, sc.sub, sc.cc, &change)
	return err
}

func (j *boardJob) step(b *missionBoard, samples []MissionSample, profile dingconfig.AgentConfig, profileErr error, now time.Time) (bool, error) {
	// Amortize the board read and commit for a burst of cheap decisions.
	// Stop before another iteration if the Store lock has been held too long.
	deadline := time.Now().Add(25 * time.Millisecond)
	changed := false
	for range 10 {
		moved, err := j.stepOne(b, samples, profile, profileErr, now)
		if err != nil {
			return false, err
		}
		if !moved {
			break
		}
		changed = true
		if j.finish || j.payload != nil || time.Now().After(deadline) {
			break
		}
	}
	return changed, nil
}

func (j *boardJob) stepOne(b *missionBoard, samples []MissionSample, profile dingconfig.AgentConfig, profileErr error, now time.Time) (bool, error) {
	a := b.Auto
	if j.finish {
		if len(a.Decisions) == 0 || profileErr != nil || routingFingerprint(profile) != routingFingerprint(j.profile) {
			return false, errBoardConflict
		}
		d := &a.Decisions[len(a.Decisions)-1]
		if d.Input != j.input || d.Called == 0 || d.Task != "" {
			return false, errBoardConflict
		}
		route := prepareBoardRoute(j.cc, b, samples, d.Input)
		if !bytes.Equal(route.payload, j.payload) {
			return false, errBoardConflict
		}
		route.classify(j.answer)
		route.commit(b, d)
		return true, nil
	}
	if a.Mode == "semantic" && a.WaitUntil > now.UnixMilli() {
		return false, nil
	}
	wasWaiting := a.WaitUntil != 0
	a.WaitUntil = 0
	seen := map[string]bool{}
	calls := 0
	var oldest int64
	for _, d := range a.Decisions {
		seen[d.Input.MessageID] = true
		if d.Called > now.Add(-time.Hour).UnixMilli() {
			calls++
			if oldest == 0 || d.Called < oldest {
				oldest = d.Called
			}
		}
	}
	for _, t := range b.Tasks {
		for _, i := range t.Inputs {
			seen[i.MessageID] = true
		}
	}
	var next *MissionSample
	for i := range samples {
		m := &samples[i]
		if b.takesOver() {
			if m.owner != b.Worker.Owner {
				continue
			}
		} else if m.owner != "" || m.AtMS <= a.Since || m.AtMS > now.UnixMilli() {
			continue
		}
		if seen[m.ID] {
			continue
		}
		if next == nil || m.AtMS < next.AtMS || m.AtMS == next.AtMS && m.ID < next.ID {
			next = m
		}
	}
	if next == nil {
		return wasWaiting, nil
	}
	j.input = boardInput{next.itemID, next.ID}
	d := boardDecision{Input: j.input}
	route := prepareBoardRoute(j.cc, b, samples, j.input)
	switch {
	case route.payload == nil:
		route.commit(b, &d)
	case a.Mode != "semantic":
		d.Reason = "无可信引用"
	case profileErr != nil:
		d.Reason = "模型不可用"
	case calls >= 12:
		// Do not consume the message. The next scan picks the oldest unseen input.
		a.WaitUntil = oldest + time.Hour.Milliseconds()
		return true, nil
	default:
		d.Called = now.UnixMilli()
		d.Reason = "判断中或结果未提交"
		j.payload = route.payload
		j.profile = profile
	}
	a.Decisions = append(a.Decisions, d)
	return true, nil
}
