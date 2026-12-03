package mcp

import (
	"net"
	"os"
	"testing"

	"github.com/xeome/kban/internal/testrelay"
)

func TestMain(m *testing.M) {
	testrelay.RunChild(Run)
	os.Exit(m.Run())
}

func TestRelayWithoutAHub(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close() //nolint:errcheck // Release the probe socket to make this a port with no hub.
	r := testrelay.Start(t, port, "s", t.TempDir())
	if text, isErr := r.Tool(r.Ask(testrelay.Question())); !isErr || text != hubDown {
		t.Errorf("no hub: %q (error %v), want %q", text, isErr, hubDown)
	}
	if text, isErr := r.Tool(r.Report("done")); !isErr || text != hubDown {
		t.Errorf("a report with no hub: %q (error %v), want %q", text, isErr, hubDown)
	}
}
