package hub

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/xeome/kban/internal/board"
)

//go:embed ui
var ui embed.FS
var uiFS, _ = fs.Sub(ui, "ui")

// uiTags is each embedded file's ETag. Embedded files have no modification
// time, so without one the browser downloads mermaid.js (5 MB) on every load.
var uiTags = func() map[string]string {
	tags := map[string]string{}
	fs.WalkDir(uiFS, ".", func(p string, d fs.DirEntry, err error) error { //nolint:errcheck // ETags are optional; keep any tags collected before a walk error.
		if err == nil && !d.IsDir() {
			b, _ := fs.ReadFile(uiFS, p)
			sum := sha256.Sum256(b)
			tags[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		}
		return err
	})
	return tags
}()

// serveUI serves an embedded file, revalidated by its ETag on every load.
func serveUI(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Set("ETag", uiTags[name])
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, uiFS, name)
}

type state struct {
	Board *board.Board `json:"board,omitempty"`
	Error string       `json:"error,omitempty"`
}

func currentUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "me"
}

// fileID names a board's file the same way across kban restarts, however
// its path was spelled. A hash, because JSON mangles a path that is not
// UTF-8, and the URL names the board by it.
func fileID(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:8])
}

// handler serves the 127.0.0.1 listener; tailnet serves the tailnet
// address, where a phone answers questions but asks, acks and reports none.
func (h *hub) handler() http.Handler { return h.mux(true) }
func (h *hub) tailnet() http.Handler { return h.mux(false) }

func (h *hub) mux(local bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.root)
	mux.HandleFunc("GET /b/{id}", h.on(func(w http.ResponseWriter, r *http.Request, _ *served) { serveUI(w, r, "index.html") }))
	mux.HandleFunc("GET /api/b/{id}/board", h.on(h.getBoard))
	mux.HandleFunc("PUT /api/b/{id}/board", h.on(h.putBoard))
	mux.HandleFunc("GET /api/b/{id}/events", h.on(h.events))
	mux.HandleFunc("GET /api/boards", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, h.list()) })
	mux.HandleFunc("POST /api/ids", newIDs)
	mux.HandleFunc("POST /api/remove", h.remove)
	mux.HandleFunc("GET /s/{session}", func(w http.ResponseWriter, r *http.Request) { serveUI(w, r, "index.html") })
	mux.HandleFunc("GET /api/s/{session}/events", h.sessionEvents)
	mux.HandleFunc("POST /api/q/{token}/answer", h.answer)
	mux.HandleFunc("GET /api/q/{token}/file/{path}", h.image)
	mux.HandleFunc("POST /api/seen", func(w http.ResponseWriter, r *http.Request) { h.seen(w, r, local) })
	ask, ack, report := h.ask, h.ack, h.report
	if !local {
		ask, ack, report = http.NotFound, http.NotFound, http.NotFound
	}
	mux.HandleFunc("POST /api/ask", ask)
	mux.HandleFunc("POST /api/report", report)
	mux.HandleFunc("POST /api/q/{token}/ack", ack)
	files := http.FileServerFS(uiFS)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if tag := uiTags[strings.TrimPrefix(r.URL.Path, "/")]; tag != "" {
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
	return localOnly(mux)
}

// localOnly answers 403 to a Host other than this listener's own address
// or localhost, with its port: on a fixed port, DNS rebinding would let any
// web page read and write the boards.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		_, port, _ := net.SplitHostPort(addr.String())
		if r.Host != addr.String() && r.Host != "127.0.0.1:"+port && r.Host != "localhost:"+port {
			http.Error(w, "kban answers only to 127.0.0.1, localhost and its tailnet address", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *hub) root(w http.ResponseWriter, r *http.Request) {
	id := h.first()
	if id == "" {
		http.Error(w, "no boards yet: run kban <file>", http.StatusNotFound)
		return
	}
	http.Redirect(w, r, "/b/"+id, http.StatusFound)
}

func (h *hub) on(f func(http.ResponseWriter, *http.Request, *served)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		bf := h.find(r.PathValue("id"))
		if bf == nil {
			http.Error(w, "no board "+r.PathValue("id")+" in "+h.registry, http.StatusNotFound)
			return
		}
		f(w, r, bf)
	}
}

func (h *hub) getBoard(w http.ResponseWriter, r *http.Request, bf *served) {
	st := bf.state()
	writeJSON(w, map[string]any{"file": filepath.Base(bf.path), "project": bf.project, "user": h.user, "board": st.Board, "error": st.Error})
}

// putBoard takes the board the client last saw and the board it has now,
// and merges against whatever is on disk. A file that does not parse is
// left alone: overwriting it would replace what the agent wrote with the
// tab's older view. X-Kban-Version is the file's version after the write, as
// /api/boards will list it, so the tab marks its own save as seen.
func (h *hub) putBoard(w http.ResponseWriter, r *http.Request, bf *served) {
	var req struct{ Base, Board board.Board }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	for _, b := range []board.Board{req.Base, req.Board} {
		if _, err := board.CheckIDs(b); err != nil {
			http.Error(w, err.Error()+": reload this page", 400)
			return
		}
	}
	bf.writeMu.Lock()
	defer bf.writeMu.Unlock()
	out, err := board.Update(bf.path, func(disk *board.Board) error {
		*disk = board.Merge(req.Base, req.Board, *disk)
		return nil
	})
	if errors.As(err, new(board.Unreadable)) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Kban-Version", stamp(bf.path))
	io.WriteString(w, out) //nolint:errcheck // The board is already saved; failure to write the response cannot undo it.
}

func (h *hub) events(w http.ResponseWriter, r *http.Request, bf *served) {
	s := h.subscribe(bf)
	defer h.unsubscribe(bf, s)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	// Firefox fires open on the first body bytes, not the headers, and the
	// page reloads the board on open.
	io.WriteString(w, ":\n\n") //nolint:errcheck // The stream exits on request cancellation if the client disconnects.
	signal(s.list)
	signal(s.sessions)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-bf.gone:
			return
		case <-s.board:
			data, _ := json.Marshal(bf.state())
			fmt.Fprintf(w, "data: %s\n\n", data) //nolint:errcheck // The stream exits on request cancellation if the client disconnects.
		case <-s.list:
			data, _ := json.Marshal(h.list())
			fmt.Fprintf(w, "event: boards\ndata: %s\n\n", data) //nolint:errcheck // The stream exits on request cancellation if the client disconnects.
		case <-s.sessions:
			h.mu.Lock()
			data := h.sessionsEventLocked("")
			h.mu.Unlock()
			fmt.Fprintf(w, "event: sessions\ndata: %s\n\n", data) //nolint:errcheck // The stream exits on request cancellation if the client disconnects.
		}
		w.(http.Flusher).Flush()
	}
}

func (bf *served) load() (board.Board, error) {
	src, err := os.ReadFile(bf.path)
	if err != nil {
		return board.Board{}, err
	}
	return board.Parse(string(src))
}

func (bf *served) state() state {
	b, err := bf.load()
	if err != nil {
		return state{Error: err.Error()}
	}
	return state{Board: &b}
}

// seen is a tab saying what it shows the owner, so no push repeats it.
func (h *hub) seen(w http.ResponseWriter, r *http.Request, local bool) {
	if !jsonOnly(r) { // as ask: a cross-site page cannot send JSON without asking first
		http.Error(w, "Content-Type: application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct{ Tokens []string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	h.push.seen(req.Tokens, local)
	w.WriteHeader(http.StatusNoContent)
}

// A board whose file may still exist is removed only on a request that
// confirms it, so the first answers 409 with every selected board's name.
func (h *hub) remove(w http.ResponseWriter, r *http.Request) {
	if !jsonOnly(r) { // as ask: a cross-site page cannot send JSON without asking first
		http.Error(w, "Content-Type: application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		IDs     []string
		Confirm bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ids, lines, names, live := map[string]bool{}, map[string]bool{}, []string{}, false
	found := make([]*served, len(req.IDs))
	for i, id := range req.IDs {
		ids[id] = true
		found[i] = h.find(id) // reloads on a miss, so a board registered a moment ago asks
	}
	gone := map[string]bool{}
	for _, b := range h.list() {
		gone[b.ID] = b.Gone
	}
	h.mu.Lock()
	for i, id := range req.IDs {
		bf := found[i]
		if bf == nil {
			continue
		}
		for _, line := range h.lines[id] {
			lines[line] = true
		}
		names = append(names, filepath.Base(filepath.Dir(bf.path))+"/"+filepath.Base(bf.path))
		if _, err := os.Stat(bf.path); !gone[id] || !missing(err) {
			live = true
		}
	}
	h.mu.Unlock()
	if live && !req.Confirm {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(names) //nolint:errcheck // There is no alternate response if writing fails.
		return
	}
	// A line that names a board through a symlink in a deleted folder no
	// longer hashes to its id, so the lines from the last reload count too.
	if err := unregister(h.registry, func(line string) bool { return lines[line] || ids[fileID(line)] }); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	h.reload()
	w.WriteHeader(http.StatusNoContent)
}

// newIDs hands the browser ids for the cards it creates, so kban is the
// only thing that makes ids.
func newIDs(w http.ResponseWriter, r *http.Request) {
	ids := make([]string, 16)
	for i := range ids {
		ids[i] = board.NewID()
	}
	writeJSON(w, ids)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v) //nolint:errcheck // There is no alternate response if JSON encoding or writing fails.
}

func jsonOnly(r *http.Request) bool {
	t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && t == "application/json"
}
