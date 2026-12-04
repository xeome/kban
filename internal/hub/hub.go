package hub

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A hub serves every board listed in its registry: one absolute path per
// line, which `kban <file>` appends to.
type hub struct {
	registry string
	user     string // the author of comments posted from the browser

	mu       sync.Mutex // guards everything below and every board's stamp and subs
	boards   map[string]*served
	order    []string
	regStamp string
	lines    map[string][]string
	sent     []listed

	sessions    map[string]*session
	questions   map[string]*asked    // by token
	sessionSubs map[*stream]struct{} // /s/{session} pages' streams
	tail        string               // the tailnet base URL, "" when off the tailnet
	ackWait     time.Duration
	browse      func(url string)
	push        *push
}

type served struct {
	path    string
	project string
	writeMu sync.Mutex // serializes putBoard's writes; update guards against everyone else's
	stamp   string
	subs    map[*stream]struct{}
	gone    chan struct{}
	missing time.Time
}

// A stream's signals are latest-wins: it writes the state as it is when it
// wakes, so a signal that finds one pending loses nothing.
type stream struct{ board, list, sessions chan struct{} }

type listed struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	File    string `json:"file"`
	Version string `json:"version"`
	Gone    bool   `json:"gone,omitempty"`
}

// A board's file stays missing this long before the hub lists it as gone,
// so an editor's save by rename never greys it.
const goneAfter = 5 * time.Second

func newHub(registry, user string) *hub {
	h := &hub{registry: registry, user: user, boards: map[string]*served{},
		sessions: map[string]*session{}, questions: map[string]*asked{}, sessionSubs: map[*stream]struct{}{},
		ackWait: 3 * time.Second, browse: openBrowser, push: newPush()}
	h.reload()
	h.sent = h.list()
	return h
}

func registryPath() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "kban", "boards"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "kban", "boards"), nil
}

func register(registry, path string) error {
	// Checked before the lock too, so a listed board opens in a config folder kban cannot write.
	if _, listed, err := registered(registry, path); listed || err != nil {
		return err
	}
	unlock, err := lockRegistry(registry)
	if err != nil {
		return err
	}
	defer unlock()
	src, listed, err := registered(registry, path)
	if listed || err != nil {
		return err
	}
	if len(src) > 0 && src[len(src)-1] != '\n' { // a hand edit dropped the last newline
		path = "\n" + path
	}
	f, err := os.OpenFile(registry, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(path + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func registered(registry, path string) ([]byte, bool, error) {
	src, err := os.ReadFile(registry)
	if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	return src, slices.Contains(strings.Split(string(src), "\n"), path), nil
}

func (h *hub) reload() {
	// Stamped before the read, so a write between the two is re-read by the next poll.
	st := stamp(h.registry)
	src, _ := os.ReadFile(h.registry) // no registry is no boards
	h.mu.Lock()
	defer h.mu.Unlock()
	h.regStamp = st
	keep := map[string]bool{}
	h.order = nil
	h.lines = map[string][]string{}
	for _, line := range strings.Split(string(src), "\n") {
		if line == "" {
			continue
		}
		id := fileID(line)
		h.lines[id] = append(h.lines[id], line)
		if keep[id] {
			continue
		}
		keep[id] = true
		h.order = append(h.order, id)
		if h.boards[id] == nil {
			h.boards[id] = &served{path: line, project: projectOf(filepath.Dir(line)), stamp: stamp(line), subs: map[*stream]struct{}{}, gone: make(chan struct{})}
		}
	}
	for id, bf := range h.boards {
		if !keep[id] {
			close(bf.gone)
			delete(h.boards, id)
		}
	}
}

// find is the board registered as id, re-reading the registry once on a
// miss so a board `kban <file>` just appended is served.
func (h *hub) find(id string) *served {
	h.mu.Lock()
	bf := h.boards[id]
	h.mu.Unlock()
	if bf != nil {
		return bf
	}
	h.reload()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.boards[id]
}

func (h *hub) first() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.order) == 0 {
		return ""
	}
	return h.order[0]
}

func (h *hub) list() []listed {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listLocked()
}

func (h *hub) listLocked() []listed {
	out := []listed{}
	for _, id := range h.order {
		bf := h.boards[id]
		gone := !bf.missing.IsZero() && time.Since(bf.missing) >= goneAfter
		out = append(out, listed{id, bf.project, filepath.Base(bf.path), bf.stamp, gone})
	}
	return out
}

func (h *hub) subscribe(bf *served) *stream {
	s := &stream{make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)}
	h.mu.Lock()
	bf.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

func (h *hub) unsubscribe(bf *served, s *stream) {
	h.mu.Lock()
	delete(bf.subs, s)
	h.mu.Unlock()
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default: // one is pending already, and it reads the state when it wakes
	}
}

// Our own writes count, which keeps every tab converged.
func (h *hub) poll() {
	h.mu.Lock()
	regChanged := stamp(h.registry) != h.regStamp
	h.mu.Unlock()
	if regChanged {
		h.reload()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, bf := range h.boards {
		// Only not-exist counts: a folder kban cannot read may still hold the board.
		if _, err := os.Stat(bf.path); !missing(err) {
			bf.missing = time.Time{}
		} else if bf.missing.IsZero() {
			bf.missing = time.Now()
		}
		if st := stamp(bf.path); st != bf.stamp {
			bf.stamp = st
			for s := range bf.subs {
				signal(s.board)
			}
		}
	}
	if now := h.listLocked(); !slices.Equal(now, h.sent) {
		h.sent = now
		for _, bf := range h.boards {
			for s := range bf.subs {
				signal(s.list)
			}
		}
		for s := range h.sessionSubs {
			signal(s.list)
		}
	}
}

func (h *hub) watch() {
	for now := range time.Tick(500 * time.Millisecond) {
		h.poll()
		h.push.tick(now)
	}
}

// beforeRename lets a test land a registration between unregister's check and its rename.
var beforeRename = func() {}

// unregister renames over the registry only if it still holds what it read:
// off unix the lock is a no-op, and a hand edit takes no lock.
func unregister(registry string, drop func(line string) bool) error {
	unlock, err := lockRegistry(registry)
	if err != nil {
		return err
	}
	defer unlock()
	// The lock is on the path as given, as register takes it; a symlinked registry stays a link.
	registry, err = filepath.EvalSymlinks(registry)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for range 20 {
		src, err := os.ReadFile(registry)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out := ""
		for _, line := range strings.Split(string(src), "\n") {
			if line != "" && !drop(line) {
				out += line + "\n"
			}
		}
		if out == string(src) {
			return nil
		}
		if ok, err := replaceRegistry(registry, src, out); ok || err != nil {
			return err
		}
	}
	return errors.New("the registry kept changing while kban wrote it; nothing removed")
}

func replaceRegistry(registry string, was []byte, out string) (bool, error) {
	fi, err := os.Stat(registry)
	if err != nil {
		return false, err
	}
	f, err := os.CreateTemp(filepath.Dir(registry), "."+filepath.Base(registry)+".*")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // After the rename the temp name is gone; on an early return a failed remove leaves only a stray dotfile.
	_, err = f.WriteString(out)
	if err == nil {
		err = f.Chmod(fi.Mode().Perm())
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	now, err := os.ReadFile(registry)
	if err != nil || !bytes.Equal(now, was) {
		return false, err
	}
	beforeRename()
	return true, os.Rename(f.Name(), registry)
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func stamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprint(fi.ModTime().UnixNano(), fi.Size())
}
