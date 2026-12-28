package bridge

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alibaba/cc-stand/dingconfig"
)

type boardWorker struct {
	Owner    string  `json:"owner,omitempty"` // nonempty only while task takeover is enabled
	CCID     string  `json:"cc_id"`
	Skill    string  `json:"skill"`
	Follow   bool    `json:"follow"`
	Calls    []int64 `json:"calls,omitempty"`
	LastEdit int64   `json:"last_edit,omitempty"` // latest revision not written by this worker
}

type taskRun struct {
	ID      string `json:"id"`
	Skill   string `json:"skill"`
	Status  string `json:"status"`
	Attempt int    `json:"attempt"`
	Due     int64  `json:"due_ms,omitempty"`
	Summary string `json:"summary,omitempty"`
	Reply   string `json:"reply,omitempty"`
}

func (r *taskRun) busy() bool {
	return r != nil && (r.Status == "queued" || r.Status == "running" || r.Status == "scheduled")
}

func (b *missionBoard) configureWorker(dir string, rule CCRule, c boardChange) error {
	if c.Takeover && (c.Skill == "" || b.Auto == nil || !b.Auto.enabled() || b.Auto.CCID != rule.ID) {
		return errBoardConflict
	}
	if c.Skill != "" {
		if sk, ok := getBoardSkill(dir, rule.StandID, c.Skill); !ok || sk.manual != "" && !c.Takeover {
			return errBoardConflict
		}
	}
	if b.Worker == nil {
		b.Worker = &boardWorker{CCID: rule.ID}
	}
	if b.Worker.Skill != c.Skill || b.takesOver() != c.Takeover {
		b.Worker.Owner = ""
		if c.Takeover {
			b.Worker.Owner = programNotifyToken()
		}
	} else if b.Worker.Follow == c.Follow {
		return nil
	}
	for i := range b.Tasks {
		if r := b.Tasks[i].Run; r.busy() {
			r.Status = "cancelled"
		}
	}
	b.Worker.Skill = c.Skill
	b.Worker.Follow = c.Follow
	return nil
}

func (b *missionBoard) enqueueTask(t *boardTask) {
	if b.Worker == nil || b.Worker.Skill == "" {
		t.Run = nil
		return
	}
	r := &taskRun{ID: programNotifyToken(), Status: "queued", Skill: b.Worker.Skill, Due: time.Now().UnixMilli()}
	if t.Run != nil && t.Run.Skill == r.Skill {
		r.Summary = t.Run.Summary
	}
	t.Run = r
	t.State = "open"
}

type taskWork struct {
	instructions string
	valid        func() bool
	checkOnly    bool
	active       map[string]bool
	now          time.Time
	runID        string
	attempt      int
	previous     string
	analysis     boardAnalysis
	skill        boardSkill
	finish       bool
	result       taskResult
}

func (e *Engine) workBoardLocked(ctx context.Context, tx *sql.Tx, b *missionBoard, sub dingconfig.SubscriptionConfig, cc ccBinding, w *taskWork) (*missionBoard, error) {
	cfg := b.Worker
	if cfg == nil || cfg.Skill == "" || cfg.CCID != cc.rule.ID {
		return nil, errBoardConflict
	}
	now := w.now.UnixMilli()
	changed := false
	cfg.Calls = slices.DeleteFunc(cfg.Calls, func(t int64) bool { return t <= w.now.Add(-time.Hour).UnixMilli() })
	var task *boardTask
	for i := range b.Tasks {
		t := &b.Tasks[i]
		r := t.Run
		if !r.busy() {
			continue
		}
		if w.finish {
			if r.ID == w.runID && r.Status == "running" && r.Attempt == w.attempt && t.ID == w.analysis.TaskID {
				task = t
				break
			}
			continue
		}
		if r.Status == "running" {
			if !w.active[r.ID] {
				r.Status = "interrupted"
				changed = true
			}
			continue
		}
		if r.Due <= now && len(cfg.Calls) < 12 && (task == nil || task.Run.Due > r.Due) {
			task = t
		}
	}
	if task == nil {
		if w.finish {
			return nil, errBoardConflict
		}
		if changed {
			return persistBoard(ctx, tx, sub.ID, b)
		}
		return b, nil
	}
	r := task.Run
	sk := w.skill
	var ok bool
	if w.checkOnly && sk.direct != nil {
		ok = sk.Key == cfg.Skill && sk.authorized(e.store.dataDir, cc.rule.StandID)
	} else {
		sk, ok = getBoardSkill(e.store.dataDir, cc.rule.StandID, cfg.Skill)
	}
	if !ok || r.Skill != cfg.Skill || task.State == "done" || task.State == "stopped" {
		if w.checkOnly {
			return nil, errBoardConflict
		}
		r.Status = "blocked"
		return persistBoard(ctx, tx, sub.ID, b)
	}
	samples, err := e.store.boardInputsLocked(ctx, tx, sub, cc.rule, b)
	if err != nil {
		return nil, err
	}
	a := boardAnalysis{TaskID: task.ID}
	var instructions string
	if sk.manual != "" {
		if !b.takesOver() {
			return nil, errBoardConflict
		}
		rules := []string{cc.stand.Name}
		for _, doc := range cc.agents {
			rules = append(rules, doc.Content)
		}
		instructions = strings.Join(append(rules, e.cfg.GlobalExecutionRules, sub.ExecutionRules, cc.rule.Prompt, sk.manual), "\n")
	}
	if sk.direct != nil {
		a.profile, err = agentConfigFrom(e.cfg, deriveCCSub(sub, cc), "execution", e.agents())
		if a.profile.Type != "codex" {
			err = errBoardConflict
		}
	} else if sk.Key == reviewKey || sk.manual != "" {
		a.profile, err = agentConfigFrom(e.cfg, deriveCCSub(sub, cc), "proxy", e.agents())
	}
	if err != nil || !b.ownsLatest(task, samples) || a.collect(b, samples) != nil {
		if w.checkOnly {
			return nil, errBoardConflict
		}
		r.Status = "blocked"
		return persistBoard(ctx, tx, sub.ID, b)
	}
	if w.finish {
		if instructions != w.instructions || !bytes.Equal(a.payload, w.analysis.payload) || routingFingerprint(a.profile) != routingFingerprint(w.analysis.profile) || sk.Key != w.skill.Key {
			if w.checkOnly {
				return nil, errBoardConflict
			}
			r.Status = "blocked"
		} else if w.checkOnly {
			return b, nil
		} else if w.result.Status == "" {
			r.Status = "failed"
			task.History = append(task.History, taskReport{At: now, Skill: r.Skill, Status: r.Status})
		} else {
			r.Summary = w.result.Summary
			r.Reply = w.result.Reply
			r.Status = w.result.Status
			r.Due = 0
			if r.Status == "followup" {
				if cfg.Follow && r.Attempt < 3 {
					r.Status = "scheduled"
					r.Due = w.now.Add(15 * time.Minute).UnixMilli()
				} else {
					r.Status = "waiting"
				}
			}
			if r.Status == "waiting" {
				task.State = "waiting"
			}
			task.History = append(task.History, taskReport{At: now, Skill: r.Skill, Status: r.Status, Summary: r.Summary})
		}
	} else {
		cfg.Calls = append(cfg.Calls, now)
		r.Attempt++
		r.Status = "running"
		r.Reply = ""
		r.Due = 0
		w.instructions = instructions
		w.skill, w.analysis, w.attempt, w.runID, w.previous = sk, a, r.Attempt, r.ID, r.Summary
	}
	return persistBoard(ctx, tx, sub.ID, b)
}

func (e *Engine) taskStep(ctx context.Context, sc boardScope, w *taskWork) error {
	_, err := e.missionBoard(ctx, sc.sub, sc.cc, &boardChange{Binding: sc.binding, work: w})
	return err
}

// All active tokens belong to one daemon generation. The loop alone owns
// the map; goroutines signal completion after the final commit.
func (e *Engine) startTaskWorkers(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		defer wg.Wait()
		finished := make(chan string, 2)
		active := map[string]bool{}
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		cursor := 0
		for {
			select {
			case <-ctx.Done():
				return
			case id := <-finished:
				delete(active, id)
			case <-ticker.C:
				if len(active) >= 2 {
					continue
				}
				scopes, err := e.store.boardScopes(ctx, true)
				if err != nil {
					if ctx.Err() == nil {
						slog.Warn("任务执行队列暂不可读")
					}
					continue
				}
				for i := 0; i < len(scopes) && len(active) < 2; i++ {
					sc := scopes[cursor%len(scopes)]
					cursor++
					w := &taskWork{active: active, now: time.Now()}
					if err := e.taskStep(ctx, sc, w); err != nil || w.runID == "" {
						continue
					}
					active[w.runID] = true
					wg.Add(1)
					go func() {
						defer wg.Done()
						defer func() {
							select {
							case finished <- w.runID:
							case <-ctx.Done():
							}
						}()
						e.runTaskWork(ctx, sc, w)
					}()
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (e *Engine) runTaskWork(parent context.Context, sc boardScope, w *taskWork) {
	timeout := 90 * time.Second
	if w.skill.direct != nil {
		timeout = 4 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// Editing the task or disabling the binding revokes a running attempt.
	valid := func() bool {
		b, err := e.missionBoard(ctx, sc.sub, sc.cc, nil)
		if err != nil || b.Binding != sc.binding || b.Worker == nil || b.Worker.Skill != w.skill.Key {
			return false
		}
		for _, t := range b.Tasks {
			if t.ID == w.analysis.TaskID && t.Run != nil && t.Run.ID == w.runID && t.Run.Status == "running" && t.Run.Attempt == w.attempt {
				return true
			}
		}
		return false
	}
	if !valid() {
		return
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !valid() {
					cancel()
					return
				}
			}
		}
	}()
	w.valid = func() bool {
		// Recheck the pinned program and current task after model latency.
		check := *w
		check.finish, check.checkOnly = true, true
		return e.taskStep(ctx, sc, &check) == nil
	}
	result, err := e.executeWork(ctx, w)
	if err == nil && ctx.Err() == nil {
		w.result = result
	}
	cancel()
	<-exited
	if parent.Err() != nil {
		return
	}
	w.finish = true
	w.now = time.Now()
	if err := e.taskStep(parent, sc, w); err != nil && err != errBoardConflict {
		slog.Warn("任务回传已失效或保存失败")
	}
}
