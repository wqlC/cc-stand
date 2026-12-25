package bridge

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/alibaba/cc-stand/agent/runtime"
)

// Called with the same runtime lifecycle and turn locks as StartSession.
// The source belongs to this CC and passed the normal metadata checks.
func (e *Engine) forkBusyCCSession(ctx context.Context, key string, rt *agentRuntime, source string) (agentruntime.AgentSession, error) {
	forker, ok := rt.agent.(agentruntime.SessionForker)
	if !ok {
		return nil, agentruntime.ErrResumeWriterBusy
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Keep the transport independent of the current turn. Only a confirmed
	// fork can become the writable session. Do not feed provider errors into
	// the missing-session retry path, which would discard the source.
	sess, err := forker.ForkSession(context.Background(), source)
	if err != nil || sess == nil {
		return nil, errors.New("原会话正被其他进程写入，未能创建独立分支，本轮未发送")
	}
	id := strings.TrimSpace(sess.CurrentSessionID())
	if id == "" || id == source || !sess.Alive() {
		_ = sess.Close()
		return nil, errors.New("会话分支不可用，已保留原会话，本轮未发送")
	}
	saved, err := e.storeRuntimeSessionContext(ctx, key, rt, id)
	if err != nil || !saved {
		_ = sess.Close()
		return nil, errors.New("未能保存独立会话绑定，本轮未发送")
	}
	slog.Info("CC proxy resumed on independent branch", "reason", "active_writer")
	return sess, nil
}
