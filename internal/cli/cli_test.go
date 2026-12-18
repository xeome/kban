package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/xeome/kban/internal/board"
)

func kban(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errw bytes.Buffer
	code = Run(args, strings.NewReader(stdin), &out, &errw)
	return code, out.String(), errw.String()
}

func readBoard(t *testing.T, path string) board.Board {
	t.Helper()
	src, _ := os.ReadFile(path)
	b, err := board.Parse(string(src))
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	return b
}

func TestCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	os.WriteFile(path, []byte(board.Write(board.Board{Columns: []board.Column{{Title: "Todo", Cards: []board.Card{{ID: "a", Title: "a"}}}, {Title: "Doing", Cards: []board.Card{}}}})), 0o644) //nolint:errcheck // The command and board assertions detect a missing fixture.

	code, id, stderr := kban(t, "", "add", "-f", path, "Doing", "New thing")
	id = strings.TrimSpace(id)
	if code != 0 {
		t.Fatalf("add exited %d: %s", code, stderr)
	}
	if c := readBoard(t, path).Columns[1].Cards; len(c) != 1 || c[0].ID != id || c[0].Title != "New thing" {
		t.Fatalf("Doing = %+v, want the new card with id %q", c, id)
	}
	if code, _, stderr := kban(t, "", "move", "-f", path, id, "Todo"); code != 0 {
		t.Fatalf("move exited %d: %s", code, stderr)
	}
	if c := readBoard(t, path).Columns[0].Cards; len(c) != 2 || c[0].ID != "a" || c[1].ID != id {
		t.Fatalf("Todo = %+v, want the moved card after a", c)
	}

	steps := [][]string{
		{"move", "-f", path, id, "Doing"},
		{"set", "-f", path, id, "title", "Renamed"},
		{"set", "-f", path, id, "notes", "-"}, // as given, but for the newline stdin ends with
		{"comment", "-f", path, "-a", "claude", id, "-"},
	}
	for _, args := range steps {
		if code, _, stderr := kban(t, "  line 1\nline 2\n", args...); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, stderr)
		}
	}
	b := readBoard(t, path)
	c := b.Columns[1].Cards
	if len(b.Columns[0].Cards) != 1 || len(c) != 1 || c[0].ID != id || c[0].Title != "Renamed" || c[0].Notes != "  line 1\nline 2" {
		t.Fatalf("board = %+v, want the card moved to Doing, renamed, with the notes from stdin", b)
	}
	m := c[0].Comments
	if _, err := time.Parse(time.RFC3339, m[0].Time); len(m) != 1 || m[0].Author != "claude" || m[0].Text != "line 1\nline 2" || err != nil {
		t.Fatalf("comments = %+v, want claude's from stdin, trimmed as the browser posts it, with an RFC 3339 time", m)
	}

	code, stdout, _ := kban(t, "", "show", "-f", path, id)
	var shown struct {
		Column string
		board.Card
	}
	if json.Unmarshal([]byte(stdout), &shown); code != 0 || shown.Column != "Doing" || shown.ID != id || shown.Title != "Renamed" { //nolint:errcheck // The assertion checks the fields decoded from show output.
		t.Fatalf("show %s = %d %s", id, code, stdout)
	}
	code, stdout, _ = kban(t, "", "show", "-f", path)
	if src, _ := os.ReadFile(path); code != 0 || stdout != string(src) {
		t.Fatalf("show = %d\n%s\nwant the file", code, stdout)
	}

	was, _ := os.ReadFile(path)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"move", "-f", path, "Renamed", "Todo"}, // a title where an id belongs
		{"move", "-f", path, id, "Nowhere"},
		{"set", "-f", path, id, "title", ""},
		{"set", "-f", path, id, "colour", "red"},
		{"comment", "-f", path, id, " "},
		{"move", "-x", "-f", path, id, "Todo"},
		{"move", "-f", path, id},
	} {
		if code, _, stderr := kban(t, "", args...); code != 1 || stderr == "" {
			t.Errorf("%v exited %d, want 1 with a message", args, code)
		}
	}
	kban(t, "", "show", "-f", path)
	if got, _ := os.ReadFile(path); !bytes.Equal(got, was) {
		t.Errorf("a refused command changed the file:\n%s", got)
	}
	if fi, _ := os.Stat(path); !fi.ModTime().Equal(old) {
		t.Errorf("a refused command or show rewrote the file: mtime %v, want %v", fi.ModTime(), old)
	}
}

func TestCLIUnreadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	src := "{\n  \"columns\": [\n    {\"title\": \"T\", \"cards\": [\n      {\"id\": \"x\", \"title\": \"a\"},\n      {\"title\": \"b\"}\n    ]}\n  ]\n}\n"
	os.WriteFile(path, []byte(src), 0o644) //nolint:errcheck // The exit status and unchanged-file assertions cover this fixture.
	for _, args := range [][]string{{"move", "-f", path, "x", "T"}, {"show", "-f", path}, {"save", "-f", path}} {
		code, _, stderr := kban(t, "{\"base\":{\"columns\":[]},\"board\":{\"columns\":[]}}", args...)
		if code != 2 || !strings.Contains(stderr, "line 5") {
			t.Errorf("%v = %d %q, want 2 and the line", args, code, stderr)
		}
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Errorf("file was rewritten:\n%s", got)
	}
}

func saveBody(t *testing.T, base, edited board.Board) string {
	t.Helper()
	body, err := json.Marshal(map[string]board.Board{"base": base, "board": edited})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestCLISave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "board.json")
	// The meta holds what encoding/json would escape and Write does not, in an order Write sorts.
	titled := func(b string) board.Board {
		return board.Board{Columns: []board.Column{
			{Title: "Todo", Cards: []board.Card{{ID: "a", Title: "a"}, {ID: "b", Title: b, Meta: map[string]string{"z": "<1> & 2", "a": "x\u2028y"}}}},
			{Title: "Done", Cards: []board.Card{}},
		}}
	}
	base := titled("b")
	os.WriteFile(path, []byte(board.Write(base)), 0o644) //nolint:errcheck // The command and board assertions detect a missing fixture.
	if code, _, stderr := kban(t, "", "move", "-f", path, "a", "Done"); code != 0 {
		t.Fatalf("move exited %d: %s", code, stderr)
	}
	want := board.Write(board.Merge(base, titled("renamed"), readBoard(t, path)))

	code, stdout, stderr := kban(t, saveBody(t, base, titled("renamed")), "save", "-f", path)
	if code != 0 {
		t.Fatalf("save exited %d: %s", code, stderr)
	}
	src, _ := os.ReadFile(path)
	if string(src) != want {
		t.Errorf("file:\n%s\nwant the merged board as Write prints it:\n%s", src, want)
	}
	if _, shown, _ := kban(t, "", "show", "-f", path); stdout != shown {
		t.Errorf("save printed:\n%s\nwant what show prints:\n%s", stdout, shown)
	}
	if b := readBoard(t, path).Columns; len(b[0].Cards) != 1 || b[0].Cards[0].Title != "renamed" || len(b[1].Cards) != 1 || b[1].Cards[0].ID != "a" {
		t.Errorf("columns = %+v, want b renamed in Todo and a moved to Done", b)
	}

	was, _ := os.ReadFile(path)
	now := readBoard(t, path)
	one, _ := json.Marshal(now)
	again, _ := json.Marshal(titled("again"))
	body := saveBody(t, now, titled("again"))
	extra := func(obj string) string { return "{\"extra\":1," + obj[1:] }
	twice := titled("again")
	twice.Columns[0].Cards[1].ID = "a"
	none := filepath.Join(dir, "none.json")
	for name, c := range map[string]struct {
		stdin string
		args  []string
	}{
		"an argument":                    {body, []string{"save", "-f", path, "x"}},
		"no stdin":                       {"", []string{"save", "-f", path}},
		"an array":                       {"[" + body + "]", []string{"save", "-f", path}},
		"no board key":                   {"{\"base\":" + string(one) + "}", []string{"save", "-f", path}},
		"no base key":                    {"{\"board\":" + string(one) + "}", []string{"save", "-f", path}},
		"a null board":                   {"{\"base\":" + string(one) + ",\"board\":null}", []string{"save", "-f", path}},
		"a null base":                    {"{\"base\":null,\"board\":" + string(again) + "}", []string{"save", "-f", path}},
		"an unknown field in base":       {"{\"base\":" + extra(string(one)) + ",\"board\":" + string(again) + "}", []string{"save", "-f", path}},
		"an unknown field in board":      {"{\"base\":" + string(one) + ",\"board\":" + extra(string(again)) + "}", []string{"save", "-f", path}},
		"an unknown field beside them":   {extra(body), []string{"save", "-f", path}},
		"no columns for a base of cards": {saveBody(t, now, board.Board{}), []string{"save", "-f", path}},
		"text after the object":          {body + " {}", []string{"save", "-f", path}},
		"an id used twice":               {saveBody(t, now, twice), []string{"save", "-f", path}},
		"a missing file":                 {body, []string{"save", "-f", none}},
	} {
		os.WriteFile(path, was, 0o644) //nolint:errcheck // The unchanged-file assertion below detects a missing fixture.
		if code, stdout, stderr := kban(t, c.stdin, c.args...); code != 1 || stderr == "" || stdout != "" {
			t.Errorf("save with %s = %d, stdout %q, stderr %q, want 1 with only a message", name, code, stdout, stderr)
		}
		if got, _ := os.ReadFile(path); !bytes.Equal(got, was) {
			t.Errorf("save with %s changed the file:\n%s", name, got)
		}
	}
	if _, err := os.Stat(none); err == nil {
		t.Errorf("save created a board: only init does")
	}

	// A base with no card has nothing for an empty board to delete, so a board's last columns can go.
	empty := board.Board{Columns: []board.Column{{Title: "Todo"}, {Title: "Done"}}}
	os.WriteFile(path, []byte(board.Write(empty)), 0o644) //nolint:errcheck // The exit status and board assertions detect a missing fixture.
	if code, _, stderr := kban(t, saveBody(t, empty, board.Board{}), "save", "-f", path); code != 0 {
		t.Errorf("save with no columns for a base of empty columns exited %d: %s", code, stderr)
	}
	if cols := readBoard(t, path).Columns; len(cols) != 0 {
		t.Errorf("columns = %+v, want none", cols)
	}
}

func TestCLISaveUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	b := board.Board{Columns: []board.Column{{Title: "Todo", Cards: []board.Card{{ID: "a", Title: "a"}}}}}
	raw, err := json.Marshal(b) // one line, which Parse reads and Write never prints
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, raw, 0o644) //nolint:errcheck // The exit status and unchanged-file assertions detect a missing fixture.
	code, stdout, stderr := kban(t, saveBody(t, b, b), "save", "-f", path)
	if code != 0 {
		t.Fatalf("save exited %d: %s", code, stderr)
	}
	if _, shown, _ := kban(t, "", "show", "-f", path); stdout != shown || stdout != board.Write(b) {
		t.Errorf("save printed:\n%s\nwant what show prints:\n%s", stdout, shown)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, raw) {
		t.Errorf("a save that changed nothing rewrote the file:\n%s", got)
	}
}

func TestCLIInit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "board.json")
	code, _, stderr := kban(t, "", "init", "-f", path, "-i", "Conducted", "Todo", "Ready", "Done")
	want := board.Board{Instructions: "Conducted", Columns: []board.Column{{Title: "Todo"}, {Title: "Ready"}, {Title: "Done"}}}
	if src, _ := os.ReadFile(path); code != 0 || string(src) != board.Write(want) {
		t.Fatalf("init = %d %q, file:\n%s\nwant:\n%s", code, stderr, src, board.Write(want))
	}
	if code, _, stderr := kban(t, "", "add", "-f", path, "Ready", "First"); code != 0 {
		t.Fatalf("add on the new board exited %d: %s", code, stderr)
	}

	was, _ := os.ReadFile(path)
	if code, _, stderr := kban(t, "", "init", "-f", path, "Todo"); code != 1 || !strings.Contains(stderr, "exists") {
		t.Errorf("init on an existing board = %d %q, want 1 naming it", code, stderr)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, was) {
		t.Errorf("init overwrote a board:\n%s", got)
	}
	none := filepath.Join(dir, "none.json")
	if code, _, _ := kban(t, "", "init", "-f", none); code != 1 {
		t.Errorf("init with no column exited %d, want 1", code)
	}
	if _, err := os.Stat(none); err == nil {
		t.Errorf("init with no column created the file")
	}
}

func TestCLIMeta(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	os.WriteFile(path, []byte(board.Write(board.Board{Columns: []board.Column{{Title: "Todo", Cards: []board.Card{{ID: "a", Title: "a"}}}}})), 0o644) //nolint:errcheck // The command and metadata assertions detect a missing fixture.
	for _, args := range [][]string{
		{"set", "-f", path, "a", "meta.tier", "2"},
		{"set", "-f", path, "a", "meta.ask", "-"},
		{"set", "-f", path, "a", "meta.a.b", "dotted"},
	} {
		if code, _, stderr := kban(t, "approve plan\n", args...); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, stderr)
		}
	}
	want := map[string]string{"tier": "2", "ask": "approve plan", "a.b": "dotted"}
	if got := readBoard(t, path).Columns[0].Cards[0].Meta; !reflect.DeepEqual(got, want) {
		t.Fatalf("meta = %v, want %v", got, want)
	}
	code, stdout, _ := kban(t, "", "show", "-f", path, "a")
	var shown struct{ Meta map[string]string }
	if json.Unmarshal([]byte(stdout), &shown); code != 0 || !reflect.DeepEqual(shown.Meta, want) { //nolint:errcheck // The assertion checks the fields decoded from show output.
		t.Fatalf("show a = %d %s, want its meta", code, stdout)
	}
	for _, k := range []string{"meta.tier", "meta.ask", "meta.a.b"} {
		if code, _, stderr := kban(t, "", "set", "-f", path, "a", k, ""); code != 0 {
			t.Fatalf("removing %s exited %d: %s", k, code, stderr)
		}
	}
	if src, _ := os.ReadFile(path); strings.Contains(string(src), `"meta"`) {
		t.Fatalf("the last removal must drop meta from the card:\n%s", src)
	}
	was, _ := os.ReadFile(path)
	for _, args := range [][]string{
		{"set", "-f", path, "a", "meta.", "x"},
		{"set", "-f", path, "a", "meta", "x"},
	} {
		if code, _, stderr := kban(t, "", args...); code != 1 || stderr == "" {
			t.Errorf("%v exited %d, want 1 with a message", args, code)
		}
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, was) {
		t.Errorf("a refused set changed the file:\n%s", got)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// show exists to print, so output that never arrives is a failure, as > /dev/full is.
func TestCLIShowFailedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	if code, _, stderr := kban(t, "", "init", "-f", path, "Todo"); code != 0 {
		t.Fatalf("init exited %d: %s", code, stderr)
	}
	code, id, stderr := kban(t, "", "add", "-f", path, "Todo", "a")
	if code != 0 || strings.TrimSpace(id) == "" {
		t.Fatalf("add exited %d with id %q: %s", code, id, stderr)
	}
	for _, args := range [][]string{{"show", "-f", path}, {"show", "-f", path, strings.TrimSpace(id)}} {
		var errw bytes.Buffer
		if code := Run(args, strings.NewReader(""), brokenWriter{}, &errw); code != 1 || errw.Len() == 0 {
			t.Errorf("%v to a failing stdout = %d %q, want 1 with a message", args, code, errw.String())
		}
	}
	// add's card is in the file before it prints, so a nonzero exit would invite a retry that adds it twice.
	if code := Run([]string{"add", "-f", path, "Todo", "b"}, strings.NewReader(""), brokenWriter{}, io.Discard); code != 0 {
		t.Errorf("add to a failing stdout exited %d, want 0", code)
	}
	if cards := readBoard(t, path).Columns[0].Cards; len(cards) != 2 || cards[1].Title != "b" {
		t.Errorf("after add to a failing stdout, Todo holds %+v, want a then b", cards)
	}
}
