package hub

import (
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/xeome/kban/internal/mcp"
	"github.com/xeome/kban/internal/testrelay"
)

func TestMain(m *testing.M) {
	testrelay.RunChild(mcp.Run)
	os.Exit(m.Run())
}

func portOf(ts *httptest.Server) string {
	_, p, _ := net.SplitHostPort(ts.Listener.Addr().String())
	return p
}

func TestRelayListsAskAndReport(t *testing.T) {
	r := testrelay.Start(t, "1", "s", t.TempDir())
	res := r.Result(r.Call("tools/list", map[string]any{}), 5*time.Second)
	tools := res["result"].(map[string]any)["tools"].([]any)
	names := []any{}
	for _, tool := range tools {
		names = append(names, tool.(map[string]any)["name"])
	}
	if fmt.Sprint(names) != "[ask report]" {
		t.Fatalf("tools = %v, want ask and report", names)
	}
	if props, _ := tools[1].(map[string]any)["inputSchema"].(map[string]any)["properties"].(map[string]any); props["text"] == nil {
		t.Errorf("report's schema = %v, want a text property", tools[1])
	}
	props := tools[0].(map[string]any)["inputSchema"].(map[string]any)["properties"].(map[string]any)
	for _, f := range questionFields {
		if props[f] == nil {
			t.Errorf("the schema has no %s; the hub checks it", f)
		}
	}
	if m := r.Result(r.Call("ping", map[string]any{}), 5*time.Second); m["result"] == nil {
		t.Errorf("ping: %v", m)
	}
	r.Write([]byte("not json\n"))
	if m := r.Result(r.Call("nope", map[string]any{}), 5*time.Second); m["error"] == nil {
		t.Errorf("an unknown method: %v, want an error, and a bad line before it must not end the relay", m)
	}
}

const hubDown = "kban hub not reachable: start it with `systemctl --user start desk-kban`, or `kban -d -no-open`, then try again"

func TestRelayWhenTheHubDiesMidQuestion(t *testing.T) {
	g := startSessions(t)
	r := g.relay("s")
	id := r.Ask(testrelay.Question())
	g.token("s", "D7")
	g.ts.CloseClientConnections()
	if text, isErr := r.Tool(id); !isErr || text != hubDown {
		t.Errorf("hub gone mid-question: %q (error %v), want %q", text, isErr, hubDown)
	}
}
