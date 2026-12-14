package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
)

//go:embed ask.json
var askSchema json.RawMessage

const askDescription = "Put one grill-me decision to the user in the session's browser tab and wait for the answer. Returns JSON {id, kind, option, label, words}: kind is option, defer, text (an answer in the user's own words, no option picked) or ask (the user wants more before deciding: re-ask the same id with this tool; option and label, when set, are a lean, not a decision). Calls longer than 2 minutes move to a background task: end your turn, the answer arrives as a task notification."

var reportSchema = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"The report, in Markdown. A mermaid fence draws as a diagram."}},"required":["text"]}`)

const reportDescription = "Show a report to the user on this session's page in the kban hub, rendered as Markdown with ```mermaid fences drawn as diagrams. Returns the page's URL at once."

const hubDown = "kban hub not reachable: start it with `systemctl --user start desk-kban`, or `kban -d -no-open`, then try again"

// relay is one agent session's MCP server: newline-delimited JSON-RPC on
// stdio. Each ask is one request to the hub, held until the question is
// answered; the relay keeps no sitting of its own. A report is one request
// the hub answers at once.
type relay struct {
	id, session, cwd, url string
	out                   io.Writer
	outMu                 sync.Mutex
	mu                    sync.Mutex
	calls                 map[string]context.CancelFunc // by JSON-RPC id
}

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("kban mcp", flag.ContinueOnError)
	fl.SetOutput(stderr)
	port := fl.Int("p", 4177, "the hub's port")
	if fl.Parse(args) != nil {
		return 1
	}
	r := &relay{id: rand.Text()[:16], session: os.Getenv("CLAUDE_CODE_SESSION_ID"), url: fmt.Sprintf("http://127.0.0.1:%d/api/", *port),
		out: stdout, calls: map[string]context.CancelFunc{}}
	if r.session == "" {
		r.session = r.id
	}
	r.cwd, _ = os.Getwd()
	in := bufio.NewReader(stdin)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			r.handle(line, stderr)
		}
		if err != nil {
			return 0
		}
	}
}

type rpc struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// A line that is not JSON is logged and skipped: ending the relay would cost the session its tool.
func (r *relay) handle(line []byte, stderr io.Writer) {
	var msg rpc
	if err := json.Unmarshal(line, &msg); err != nil {
		fmt.Fprintln(stderr, "kban mcp:", err) //nolint:errcheck // A failed diagnostic write must not end the relay on a malformed line.
		return
	}
	reply := func(result any) { r.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}) }
	switch msg.Method {
	case "initialize":
		var p struct{ ProtocolVersion string }
		json.Unmarshal(msg.Params, &p) //nolint:errcheck // Missing or malformed params answer with an empty protocolVersion, which the client rejects as a version mismatch.
		reply(map[string]any{"protocolVersion": p.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "kban", "version": "kban"}})
	case "tools/list":
		reply(map[string]any{"tools": []any{map[string]any{"name": "ask", "description": askDescription, "inputSchema": askSchema},
			map[string]any{"name": "report", "description": reportDescription, "inputSchema": reportSchema}}})
	case "tools/call":
		var p struct {
			Name      string
			Arguments json.RawMessage
		}
		json.Unmarshal(msg.Params, &p) //nolint:errcheck // Dispatch goes by whatever Name decoded; an empty or unknown name is answered with isError set.
		body := map[string]any{"relay": r.id, "session": r.session, "cwd": r.cwd}
		switch p.Name {
		case "ask":
			body["args"] = p.Arguments
		case "report":
			var a struct{ Text string }
			json.Unmarshal(p.Arguments, &a) //nolint:errcheck // The hub decides how to report invalid report arguments.
			body["text"] = a.Text
		default:
			r.result(msg.ID, "unknown tool "+p.Name, true)
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		r.mu.Lock()
		r.calls[string(msg.ID)] = cancel
		r.mu.Unlock()
		go r.post(ctx, msg.ID, p.Name, body)
	case "notifications/cancelled":
		var p struct{ RequestID json.RawMessage }
		json.Unmarshal(msg.Params, &p) //nolint:errcheck // A malformed cancel leaves RequestID empty, which matches only a call sent without an id; a notification gets no reply.
		r.mu.Lock()
		if cancel := r.calls[string(p.RequestID)]; cancel != nil {
			cancel()
		}
		r.mu.Unlock()
	case "ping":
		reply(map[string]any{})
	default:
		if msg.ID != nil {
			r.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "method not found: " + msg.Method}})
		}
	}
}

// A cancelled call gets no result.
func (r *relay) post(ctx context.Context, id json.RawMessage, tool string, payload map[string]any) {
	defer func() {
		r.mu.Lock()
		r.calls[string(id)]()
		delete(r.calls, string(id))
		r.mu.Unlock()
	}()
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequestWithContext(ctx, "POST", r.url+tool, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	var text []byte
	if err == nil {
		text, err = io.ReadAll(resp.Body)
		resp.Body.Close() //nolint:errcheck // The hub already sent its result; closing the body does not change it.
	}
	switch {
	case ctx.Err() != nil:
	case err != nil:
		r.result(id, hubDown, true)
	default:
		r.result(id, strings.TrimSpace(string(text)), resp.StatusCode != 200)
	}
}

func (r *relay) result(id json.RawMessage, text string, isError bool) {
	r.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}})
}

func (r *relay) send(msg any) {
	data, _ := json.Marshal(msg)
	r.outMu.Lock()
	defer r.outMu.Unlock()
	r.out.Write(append(data, '\n')) //nolint:errcheck // A failed stdout write means the client is gone; there is no other channel to report it on.
}
