package testrelay

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// RunChild lets a test binary re-exec as the stdio relay.
func RunChild(run func([]string, io.Reader, io.Writer, io.Writer) int) {
	if os.Getenv("KBAN_TEST_MAIN") != "" {
		os.Exit(run(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
}

type Proc struct {
	t    *testing.T
	cmd  *exec.Cmd
	in   io.WriteCloser
	mu   sync.Mutex
	got  map[int]map[string]any
	next int
}

func Start(t *testing.T, port, session, dir string) *Proc {
	t.Helper()
	cmd := exec.Command(os.Args[0], "mcp", "-p", port)
	cmd.Env = append(os.Environ(), "KBAN_TEST_MAIN=1", "CLAUDE_CODE_SESSION_ID="+session)
	cmd.Dir = dir
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := &Proc{t: t, cmd: cmd, in: in, got: map[int]map[string]any{}}
	t.Cleanup(r.Kill)
	go func() {
		for sc := bufio.NewScanner(out); sc.Scan(); {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("relay wrote %q: %v", sc.Text(), err)
				continue
			}
			if id, ok := m["id"].(float64); ok {
				r.mu.Lock()
				r.got[int(id)] = m
				r.mu.Unlock()
			}
		}
	}()
	if res := r.Result(r.Call("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "0"}}), 5*time.Second); res["result"] == nil {
		t.Fatalf("initialize: %v", res)
	}
	r.notify("notifications/initialized", map[string]any{})
	return r
}

func (r *Proc) Write(line []byte) {
	r.in.Write(line) //nolint:errcheck // Tests assert on the actual reply rather than the stdin write result.
}

func (r *Proc) write(msg map[string]any) {
	data, _ := json.Marshal(msg)
	r.Write(append(data, '\n'))
}

func (r *Proc) Call(method string, params any) int {
	r.next++
	r.write(map[string]any{"jsonrpc": "2.0", "id": r.next, "method": method, "params": params})
	return r.next
}

func (r *Proc) notify(method string, params any) {
	r.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (r *Proc) Ask(q map[string]any) int {
	return r.Call("tools/call", map[string]any{"name": "ask", "arguments": q})
}

func (r *Proc) Report(text string) int {
	return r.Call("tools/call", map[string]any{"name": "report", "arguments": map[string]any{"text": text}})
}

func (r *Proc) Cancel(id int) {
	r.notify("notifications/cancelled", map[string]any{"requestId": id, "reason": "test"})
}

func (r *Proc) Response(id int, d time.Duration) map[string]any {
	for end := time.Now().Add(d); ; time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		m := r.got[id]
		r.mu.Unlock()
		if m != nil || time.Now().After(end) {
			return m
		}
	}
}

func (r *Proc) Result(id int, d time.Duration) map[string]any {
	r.t.Helper()
	m := r.Response(id, d)
	if m == nil {
		r.t.Fatalf("call %d: no result within %s, so the hub holds it as an open question", id, d)
	}
	return m
}

func (r *Proc) Tool(id int) (string, bool) {
	r.t.Helper()
	res, _ := r.Result(id, 5*time.Second)["result"].(map[string]any)
	content, _ := res["content"].([]any)
	if len(content) != 1 {
		r.t.Fatalf("call %d: result %v, want one content item", id, res)
	}
	return content[0].(map[string]any)["text"].(string), res["isError"] == true
}

func (r *Proc) Stop() {
	r.in.Close() //nolint:errcheck // Send EOF even if the relay already closed its stdin.
	r.cmd.Wait() //nolint:errcheck // Reap the relay without making cleanup depend on its exit status.
}

func (r *Proc) Kill() {
	r.cmd.Process.Kill() //nolint:errcheck // The relay may already have exited when cleanup runs.
	r.cmd.Wait()         //nolint:errcheck // Reap the relay; a nonzero exit is expected after killing it.
}

func Question(over ...any) map[string]any {
	q := map[string]any{
		"id": "D7", "task": "session store", "question": "Which store holds sessions?", "say_ok": "keep sessions in Postgres",
		"hard_to_undo": false, "today": "Sessions live in memory.", "problem": "A restart logs everyone out.",
		"options": []any{
			map[string]any{"label": "Postgres", "get": "Survives restarts.", "cost": "One table.", "undo": "Drop the table."},
			map[string]any{"label": "Redis", "get": "Faster reads.", "cost": "A new service to run.", "undo": "Remove the service."},
			map[string]any{"label": "Memory", "get": "Nothing new.", "cost": "Logout on every deploy.", "undo": "None needed."},
		},
	}
	for i := 0; i+1 < len(over); i += 2 {
		if over[i+1] == nil {
			delete(q, over[i].(string))
		} else {
			q[over[i].(string)] = over[i+1]
		}
	}
	return q
}
