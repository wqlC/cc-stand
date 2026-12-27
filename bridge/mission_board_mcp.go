package bridge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"
)

// Stateless MCP JSON responses. Each task gets its own loopback listener,
// bearer and snapshot. Close drains in-flight reads before removing files.
func (r *skillRun) serve(parent context.Context) (string, string, func(), error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	token := rand.Text()
	var mu sync.Mutex
	calls := 0
	type obj = map[string]any
	tools := []obj{}
	add := func(name, description string) {
		tools = append(tools, obj{
			"name": name, "description": description,
			"inputSchema": obj{
				"type": "object", "properties": obj{"value": obj{"type": "string"}},
				"required": []string{"value"}, "additionalProperties": false,
			},
			"annotations": obj{"readOnlyHint": true},
		})
	}
	add("read_skill", "读取原 Skill 的手册。value 是相对于 SKILL.md 的文件路径。")
	for name, t := range r.skill.Tools {
		add(name, t.Description)
	}
	handler := func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "POST" || req.URL.Path != "/mcp" || req.Header.Get("Authorization") != "Bearer "+token || req.Header.Get("Origin") != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct {
				ProtocolVersion, Name string
				Arguments             struct{ Value string }
			}
		}
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 16384)).Decode(&msg) != nil {
			w.WriteHeader(400)
			return
		}
		if len(msg.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		resp := obj{"jsonrpc": "2.0", "id": msg.ID}
		switch msg.Method {
		case "initialize":
			resp["result"] = obj{"protocolVersion": msg.Params.ProtocolVersion, "capabilities": obj{"tools": obj{}}, "serverInfo": obj{"name": "task", "version": "1"}}
		case "ping":
			resp["result"] = obj{}
		case "tools/list":
			resp["result"] = obj{"tools": tools}
		case "tools/call":
			mu.Lock()
			defer mu.Unlock()
			calls++
			text, err := "", errBoardConflict
			if calls <= 32 && ctx.Err() == nil {
				call, stop := context.WithCancel(ctx)
				detach := context.AfterFunc(req.Context(), stop)
				text, err = r.call(call, msg.Params.Name, msg.Params.Arguments.Value)
				detach()
				stop()
			}
			if err != nil {
				text = "只读工具不可用，请核对目标、前置步骤或权限，不要推测结果。"
			}
			resp["result"] = obj{"content": []obj{{"type": "text", "text": text}}, "isError": err != nil}
		default:
			resp["error"] = obj{"code": -32601, "message": "Method not found"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
	srv := &http.Server{Handler: http.HandlerFunc(handler), ReadTimeout: 5 * time.Second, WriteTimeout: 95 * time.Second, IdleTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String() + "/mcp", token, func() {
		cancel()
		_ = srv.Close()
		mu.Lock()
		mu.Unlock()
	}, nil
}
