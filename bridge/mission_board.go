package bridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Private to the owner. Never use these notes as cross-Stand MissionRecord
// context or as a request to execute a turn.
type missionBoard struct {
	Binding  string           `json:"binding"`
	Revision int64            `json:"revision"`
	Tasks    []boardTask      `json:"tasks"`
	Auto     *boardAutomation `json:"auto,omitempty"`
	Worker   *boardWorker     `json:"worker,omitempty"`
	Skills   []boardSkill     `json:"skills,omitempty"` // owner projection only
}

type boardTask struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	State   string       `json:"state"`
	Note    string       `json:"note"`
	Inputs  []boardInput `json:"inputs"`
	Run     *taskRun     `json:"run,omitempty"`
	History []taskReport `json:"history,omitempty"`
}

// Owner-only snapshots. Never include a sendable reply or a live run token.
type taskReport struct {
	At      int64  `json:"at_ms,omitempty"` // Completion time, unknown for legacy reports.
	Skill   string `json:"skill"`
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
}

type boardInput struct {
	ItemID    string `json:"item_id"`
	MessageID string `json:"message_id"`
}

type boardChange struct {
	Binding  string     `json:"binding"`
	Revision int64      `json:"revision"`
	Op       string     `json:"op"`
	TaskID   string     `json:"task_id"`
	Title    string     `json:"title"`
	Note     string     `json:"note"`
	State    string     `json:"state"`
	Input    boardInput `json:"input"`
	Mode     string     `json:"mode,omitempty"`
	job      *boardJob
	work     *taskWork
	Skill    string `json:"skill,omitempty"`
	Follow   bool   `json:"follow,omitempty"`
	Takeover bool   `json:"takeover,omitempty"`
}

var errBoardConflict = errors.New("mission_board_conflict")

func (e *Engine) missionBoard(ctx context.Context, subID, ccID string, change *boardChange) (*missionBoard, error) {
	return e.accessBoard(ctx, subID, ccID, change, nil)
}

func (e *Engine) accessBoard(ctx context.Context, subID, ccID string, change *boardChange, analysis *boardAnalysis) (*missionBoard, error) {
	e.pollMu.RLock()
	defer e.pollMu.RUnlock()
	sub, ok := e.rawSubscriptionLocked(subID)
	e.ccs.mu.RLock()
	defer e.ccs.mu.RUnlock()
	b, found := e.ccs.byCC[ccID]
	rule := b.rule
	if !ok || sub.ID != subID || !sub.IsEnabled() || sub.Source.Type != "group" || !found || b.broken != "" || rule.ID != ccID || rule.State != CCStateActive || rule.Source != (CCSource{Kind: CCSourceConversation, Ref: subID}) {
		return nil, errors.New("mission_access_denied")
	}
	binding := missionDigest("board-v1", subID, missionEndpointRef(sub), sub.Source.ConversationID, ccVersion(rule))
	s := e.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, errors.New("store closed")
	}
	tx, err := s.db.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	board, err := readBoard(ctx, tx, subID, binding)
	if err != nil {
		return nil, err
	}
	if analysis != nil {
		if analysis.Binding != binding || board.Revision != analysis.Revision {
			return nil, errBoardConflict
		}
		samples, err := s.boardInputsLocked(ctx, tx, sub, rule, board)
		if err != nil {
			return nil, err
		}
		analysis.profile, err = agentConfigFrom(e.cfg, deriveCCSub(sub, b), "proxy", e.agents())
		if err != nil {
			return nil, err
		}
		return board, analysis.collect(board, samples)
	}
	if change == nil {
		return board, nil
	}
	if change.work != nil {
		if change.Binding != binding || ctx.Err() != nil {
			return nil, errBoardConflict
		}
		return e.workBoardLocked(ctx, tx, board, sub, b, change.work)
	}
	// A classifier can span an unrelated execution. Only worker writes can
	// advance the board without invalidating the original reservation.
	expected := board.Revision
	if change.job != nil && change.job.finish && board.Worker != nil && board.Worker.LastEdit > 0 {
		expected = board.Worker.LastEdit
	}
	if change.Binding != binding || (change.job == nil || change.job.finish) && expected != change.Revision {
		return nil, errBoardConflict
	}
	if change.job != nil {
		job := change.job
		if board.Auto == nil || board.Auto.CCID != ccID || !board.Auto.enabled() || ctx.Err() != nil {
			return nil, errBoardConflict
		}
		samples, err := s.boardInputsLocked(ctx, tx, sub, rule, board)
		if err != nil {
			return nil, err
		}
		profile, profileErr := agentConfigFrom(e.cfg, deriveCCSub(sub, b), "proxy", e.agents())
		changed, err := job.step(board, samples, profile, profileErr, time.Now())
		if err != nil || !changed {
			return board, err
		}
		return saveBoard(ctx, tx, subID, board)
	}
	if change.Op == "worker" {
		if err := board.configureWorker(s.dataDir, rule, *change); err != nil {
			return nil, err
		}
		return saveBoard(ctx, tx, subID, board)
	}
	if change.Op == "automation" {
		if change.Mode == "off" && board.takesOver() {
			return nil, errBoardConflict
		}
		if !slices.Contains([]string{"off", "quote", "semantic"}, change.Mode) {
			return nil, errBoardConflict
		}
		if board.Auto == nil {
			board.Auto = &boardAutomation{CCID: ccID}
		}
		if board.Auto.Mode == change.Mode {
			return board, nil
		}
		board.Auto.Mode = change.Mode
		board.Auto.WaitUntil = 0
		board.Auto.Since = time.Now().UnixMilli()
		return saveBoard(ctx, tx, subID, board)
	}
	if change.Op == "create" || change.Op == "attach" {
		samples, err := s.boardInputsLocked(ctx, tx, sub, rule, board)
		if err != nil {
			return nil, err
		}
		matches := 0
		for _, sample := range samples {
			if sample.ID == change.Input.MessageID {
				if sample.itemID != change.Input.ItemID {
					return nil, errBoardConflict
				}
				matches++
			}
		}
		if matches != 1 {
			return nil, errBoardConflict
		}
	}
	if err := board.apply(*change); err != nil {
		return nil, err
	}
	if board.Auto != nil {
		board.Auto.manual(board, *change)
	}
	return saveBoard(ctx, tx, subID, board)
}

func saveBoard(ctx context.Context, tx *sql.Tx, subID string, board *missionBoard) (*missionBoard, error) {
	if board.Worker != nil {
		board.Worker.LastEdit = board.Revision + 1
	}
	return persistBoard(ctx, tx, subID, board)
}

func persistBoard(ctx context.Context, tx *sql.Tx, subID string, board *missionBoard) (*missionBoard, error) {
	binding := board.Binding
	board.Revision++
	raw, err := json.Marshal(board)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS mission_boards (
 sub_id TEXT NOT NULL, binding TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(sub_id,binding))`); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO mission_boards(sub_id,binding,data) VALUES(?,?,?)
 ON CONFLICT(sub_id,binding) DO UPDATE SET data=excluded.data`, subID, binding, raw); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return board, nil
}

func readBoard(ctx context.Context, tx *sql.Tx, subID, binding string) (*missionBoard, error) {
	empty := &missionBoard{Binding: binding, Tasks: []boardTask{}}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='mission_boards')").Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return empty, nil
	}
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT data FROM mission_boards WHERE sub_id=? AND binding=?", subID, binding).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, nil
	}
	if err != nil {
		return nil, err
	}
	var board missionBoard
	if err = json.Unmarshal(raw, &board); err != nil {
		return nil, err
	}
	if board.Binding != binding || board.Revision < 1 || board.Tasks == nil {
		return nil, errBoardConflict
	}
	for i := range board.Tasks {
		t := &board.Tasks[i]
		if r := t.Run; len(t.History) == 0 && r != nil && r.Summary != "" {
			// Old runs could carry a previous summary while retrying.
			t.History = []taskReport{{Skill: r.Skill, Status: "legacy", Summary: r.Summary}}
		}
	}
	return &board, nil
}

func (b *missionBoard) apply(c boardChange) error {
	var target *boardTask
	if c.Op == "attach" || c.Op == "create" {
		for _, task := range b.Tasks {
			for _, in := range task.Inputs {
				if in.MessageID == c.Input.MessageID {
					return errBoardConflict
				}
			}
		}
	}
	if c.Op == "create" {
		title := strings.TrimSpace(c.Title)
		if title == "" || utf8.RuneCountInString(title) > 80 || c.TaskID != "" {
			return errBoardConflict
		}
		b.Tasks = append(b.Tasks, boardTask{ID: fmt.Sprintf("T%03d", b.Revision+1), Title: title, State: "open", Inputs: []boardInput{c.Input}})
		b.enqueueTask(&b.Tasks[len(b.Tasks)-1])
		return nil
	}
	for i := range b.Tasks {
		if b.Tasks[i].ID == c.TaskID {
			target = &b.Tasks[i]
			break
		}
	}
	if target == nil {
		return errBoardConflict
	}
	closed := target.State == "done" || target.State == "stopped"
	if closed && !(c.Op == "state" && c.State == "open") {
		return errBoardConflict
	}
	switch c.Op {
	case "run":
		if b.Worker == nil || b.Worker.Skill == "" || len(target.Inputs) == 0 || target.Run.busy() {
			return errBoardConflict
		}
		b.enqueueTask(target)
	case "cancel":
		if !target.Run.busy() {
			return errBoardConflict
		}
		target.Run.Status = "cancelled"
	case "attach":
		target.Inputs = append(target.Inputs, c.Input)
		target.State = "open"
		b.enqueueTask(target)
	case "detach":
		idx := slices.Index(target.Inputs, c.Input)
		if idx < 0 {
			return errBoardConflict
		}
		target.Inputs = slices.Delete(target.Inputs, idx, idx+1)
		target.Run = nil
	case "note":
		if utf8.RuneCountInString(c.Note) > 1000 {
			return errBoardConflict
		}
		target.Note = strings.TrimSpace(c.Note)
		target.Run = nil
	case "state":
		if !slices.Contains([]string{"open", "waiting", "done", "stopped"}, c.State) || target.State == c.State {
			return errBoardConflict
		}
		target.State = c.State
		if target.Run.busy() {
			target.Run.Status = "cancelled"
		}
	default:
		return errBoardConflict
	}
	return nil
}
