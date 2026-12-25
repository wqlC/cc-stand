package codex

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/alibaba/cc-stand/agent/runtime"
)

func TestWriterBusyRequiresExactResumeRejection(t *testing.T) {
	const msg = "thread source already has an active writer"
	for _, tc := range []struct {
		method, id, message string
		code                int
		want                bool
	}{
		{"thread/resume", "source", msg, -32600, true},
		{"turn/start", "source", msg, -32600, false},
		{"thread/fork", "source", msg, -32600, false},
		{"thread/resume", "other", msg, -32600, false},
		{"thread/resume", "source", msg, -32000, false},
		{"thread/resume", "source", "unexpected: " + msg, -32600, false},
	} {
		r := rpcError{Code: tc.code, Message: tc.message}
		err := r.requestError(tc.method, map[string]any{"threadId": tc.id})
		if errors.Is(err, agentruntime.ErrResumeWriterBusy) != tc.want {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}

// No turn/start or provider request. Both local processes use a throwaway home.
func TestWriterBusyRealAppServer(t *testing.T) {
	if os.Getenv("CC_STAND_WRITER_REPLAY") != "1" {
		t.Skip("requires local Codex CLI")
	}
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", dir)
	raw, err := New(map[string]any{"cli_path": bin, "work_dir": dir, "codex_home": dir})
	if err != nil {
		t.Fatal(err)
	}
	a := raw.(*Agent)
	ctx := t.Context()
	first, err := a.StartSession(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	src := first.CurrentSessionID()
	const marker = "synthetic-writer-replay"
	items := []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]string{"type": "input_text", "text": marker}}}}
	if err := first.(*appServerSession).request("thread/inject_items", map[string]any{"threadId": src, "items": items}, nil); err != nil {
		t.Fatal(err)
	}
	if other, err := a.StartSession(ctx, src); !errors.Is(err, agentruntime.ErrResumeWriterBusy) {
		if other != nil {
			_ = other.Close()
		}
		t.Fatalf("missing writer conflict: %v", err)
	}
	fork, err := a.ForkSession(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer fork.Close()
	id := fork.CurrentSessionID()
	if id == "" || id == src || !first.Alive() {
		t.Fatal("source or branch lost")
	}
	var result json.RawMessage
	if err := fork.(*appServerSession).request("thread/read", map[string]any{"threadId": id, "includeTurns": true}, &result); err != nil || !strings.Contains(string(result), marker) {
		t.Fatalf("missing branch history: %v", err)
	}
	t.Log("resume refused, source alive, independent branch includes synthetic history")
}
