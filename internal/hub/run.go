package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/xeome/kban/internal/board"
)

// Agents read a board's instructions first, so what they must know goes there.
func starter(name string) board.Board {
	return board.Board{
		Instructions: "This board is shared: the author uses it in a browser, agents use the kban commands. " +
			"Agents: take cards from Todo, move them between columns as you work, and expect new ones to appear. " +
			"Change the board only with these commands, never by editing this file: " +
			"kban show -f " + name + " [ID] prints the board, or one card, with each card's id; " +
			"kban add -f " + name + " COLUMN TITLE prints the new card's id; " +
			"kban move -f " + name + " ID COLUMN; " +
			"kban set -f " + name + " ID title|notes TEXT; " +
			"kban comment -f " + name + " -a <your name> ID TEXT reports on a card. " +
			"A card is named by its id, never its title. TEXT - reads stdin.",
		Columns: []board.Column{
			{Title: "Todo", Cards: []board.Card{{
				ID:    board.NewID(),
				Title: "Welcome",
				Notes: "Click a card or press Enter to open it. Arrows select, n adds a card, u undoes.\n" +
					"Every change is written back to this file, and edits to the file show up here.",
				Comments: []board.Comment{{Author: "kban", Time: time.Now().Format(time.RFC3339),
					Text: "Agents and you talk here. Ctrl+Enter posts a comment."}},
			}}},
			{Title: "Doing"},
			{Title: "Done"},
		},
	}
}

// DetachedEnv marks the detached kban that -d starts. It only suppresses the
// default file, since its parent already registered the one named.
const DetachedEnv = "KBAN_DETACHED"

func Run(path string, port int, browse, detached bool) error {
	registry, err := registryPath()
	if err != nil {
		return err
	}
	if path != "" {
		if path, err = filepath.Abs(path); err != nil {
			return err
		}
		if err := board.Create(path, starter(filepath.Base(path))); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := register(registry, path); err != nil {
			return err
		}
	}
	ln, url, err := claim(port, path)
	if err != nil {
		return err
	}
	fmt.Println(url)
	if ln != nil && detached {
		ln.Close() //nolint:errcheck // The probe listener is released before the detached child binds the port.
		pid, err := detach(port, browse)
		if err != nil {
			return err
		}
		fmt.Println("kban runs in the background, pid", pid)
		ln = nil
	}
	if browse && path != "" {
		openBrowser(url)
	}
	if ln == nil { // a hub serves this port: one already running, or the one just detached
		return nil
	}
	return serve(ln, registry, browse)
}

func claim(port int, path string) (net.Listener, string, error) {
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	url := base + "/"
	if path != "" {
		url = base + "/b/" + fileID(path)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err == nil {
		return ln, url, nil
	}
	if hubAt(base) {
		return nil, url, nil
	}
	return nil, "", fmt.Errorf("port %d is taken by something other than a kban hub", port)
}

func hubAt(base string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(base + "/api/boards")
	if err != nil {
		return false
	}
	defer r.Body.Close() //nolint:errcheck // Only the response status and body decide whether the port serves a hub.
	var list []json.RawMessage
	return r.StatusCode == 200 && json.NewDecoder(r.Body).Decode(&list) == nil
}

// detach starts the hub with every hub flag this kban was given.
func detach(port int, browse bool) (int, error) {
	args := []string{"-p", fmt.Sprint(port)}
	if !browse {
		args = append(args, "-no-open")
	}
	p, err := startDetached(args)
	if err != nil {
		return 0, err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if hubAt(base) {
			return p.Pid, nil
		}
	}
	// Stop the child so it cannot come up after the caller reports failure.
	p.Kill() //nolint:errcheck // Wait and return the startup timeout even if the process already exited.
	p.Wait() //nolint:errcheck // Reap the child and keep the startup timeout as the reported failure.
	return 0, fmt.Errorf("the background kban did not answer on port %d within 2s, so it was stopped", port)
}

func serve(ln net.Listener, registry string, browse bool) error {
	h := newHub(registry, currentUser())
	if !browse {
		h.browse = func(string) {}
	}
	go h.watch()
	// The tailnet address too, so the boards open from the owner's other
	// devices. Never 0.0.0.0.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "tailscale", "ip", "-4").Output()
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if ip := net.ParseIP(first); ip.To4() != nil {
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		if tln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), port)); err != nil {
			fmt.Fprintln(os.Stderr, "kban: not on the tailnet:", err)
		} else {
			h.mu.Lock()
			h.tail = "http://" + tln.Addr().String()
			h.mu.Unlock()
			go http.Serve(tln, h.tailnet()) //nolint:errcheck // The optional tailnet listener does not stop the local hub.
		}
	}
	return http.Serve(ln, h.handler())
}

func openBrowser(url string) {
	args := []string{"xdg-open", url}
	switch runtime.GOOS {
	case "darwin":
		args = []string{"open", url}
	case "windows":
		args = []string{"rundll32", "url.dll,FileProtocolHandler", url}
	}
	cmd := exec.Command(args[0], args[1:]...)
	if cmd.Start() == nil { // best effort; the URL is printed anyway
		go cmd.Wait() //nolint:errcheck // Reap the browser child; its exit status is not part of hub startup.
	}
}
