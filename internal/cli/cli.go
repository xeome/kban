package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/xeome/kban/internal/board"
)

var commands = map[string]string{
	"show":    "[ID]",
	"add":     "COLUMN TITLE",
	"move":    "ID COLUMN",
	"set":     "ID title|notes|meta.KEY TEXT",
	"comment": "ID TEXT",
	"init":    "COLUMN...",
	"save":    "< {\"base\": BOARD, \"board\": BOARD}",
}

func IsCommand(name string) bool { return commands[name] != "" }

// Agents change the board only through these, so every card keeps its id,
// and a browser save landing during a command keeps both changes; save does the same for another program's edit. Exit 1 is a usage or lookup error,
// or show output that could not be written; 2 a file kban cannot read; neither writes the file.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	name, args := args[0], args[1:]
	fl := flag.NewFlagSet("kban "+name, flag.ContinueOnError)
	fl.SetOutput(stderr)
	file := fl.String("f", "TODO.json", "the board file")
	author := "agent"
	if name == "comment" {
		fl.StringVar(&author, "a", author, "the comment's author")
	}
	instructions := ""
	if name == "init" {
		fl.StringVar(&instructions, "i", "", "the board's instructions, which agents read first")
	}
	fl.Usage = func() {
		fmt.Fprintf(stderr, "usage: kban %s [flags] %s\nTEXT - reads stdin.\n", name, commands[name]) //nolint:errcheck // Failure to print usage must not change the flag parser exit status.
		fl.PrintDefaults()
	}
	if fl.Parse(args) != nil {
		return 1
	}
	a := fl.Args()
	want := len(strings.Fields(commands[name]))
	if name == "save" {
		want = 0 // its usage text names stdin, not arguments
	}
	if n := len(a); n != want && (name != "show" || n != 0) && (name != "init" || n <= 0) {
		fl.Usage()
		return 1
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "kban:", err) //nolint:errcheck // Preserve the command error and its exit status even if stderr fails.
		if errors.As(err, new(board.Unreadable)) {
			return 2
		}
		return 1
	}
	if name == "init" {
		b := board.Board{Instructions: instructions}
		for _, title := range a {
			b.Columns = append(b.Columns, board.Column{Title: title})
		}
		if err := board.Create(*file, b); errors.Is(err, fs.ErrExist) {
			return fail(fmt.Errorf("%s exists: init only creates a board", *file))
		} else if err != nil {
			return fail(err)
		}
		return 0
	}
	if name == "save" {
		return save(*file, stdin, stdout, fail)
	}
	text := ""
	if name != "show" && name != "move" {
		text = a[len(a)-1]
		if text == "-" {
			in, err := io.ReadAll(stdin)
			if err != nil {
				return fail(err)
			}
			text = strings.TrimSuffix(string(in), "\n") // the one echo and heredocs add
		}
	}
	if name == "comment" {
		text = strings.TrimSpace(text) // as the browser posts it
	}
	key, meta := "", false
	if name == "set" {
		key, meta = strings.CutPrefix(a[1], "meta.")
		if !meta && a[1] != "title" && a[1] != "notes" {
			return fail(fmt.Errorf("a card has no field %q: set title, notes or meta.KEY", a[1]))
		}
		if meta && key == "" {
			return fail(errors.New("meta. names no key: set meta.KEY TEXT"))
		}
	}
	if strings.TrimSpace(text) == "" && (name == "add" || name == "comment" || name == "set" && a[1] == "title") {
		return fail(errors.New("TEXT is empty"))
	}

	// show changes nothing, so update reads the board and writes nothing.
	var shown board.Board
	id := board.NewID()
	_, err := board.Update(*file, func(b *board.Board) error {
		if name == "show" {
			shown = *b
			return nil
		}
		if name == "add" {
			to, err := column(b, a[0])
			if err != nil {
				return err
			}
			b.Columns[to].Cards = append(b.Columns[to].Cards, board.Card{ID: id, Title: text})
			return nil
		}
		c, i, err := find(b, a[0])
		if err != nil {
			return err
		}
		card := &b.Columns[c].Cards[i]
		switch name {
		case "move":
			to, err := column(b, a[1])
			if err != nil {
				return err
			}
			moved := *card
			b.Columns[c].Cards = slices.Delete(b.Columns[c].Cards, i, i+1)
			b.Columns[to].Cards = append(b.Columns[to].Cards, moved)
		case "set":
			switch {
			case meta:
				if card.Meta == nil {
					card.Meta = map[string]string{}
				}
				card.Meta[key] = text // Write drops it when empty
			case a[1] == "title":
				card.Title = text
			default:
				card.Notes = text
			}
		case "comment":
			card.Comments = append(card.Comments, board.Comment{Author: author, Time: time.Now().Format("2006-01-02T15:04:05-07:00"), Text: text})
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}
	switch {
	case name == "add":
		fmt.Fprintln(stdout, id) //nolint:errcheck // The card is already in the file; a nonzero exit would invite a retry that adds a second card.
	case name == "show" && len(a) == 0:
		if _, err := io.WriteString(stdout, board.Write(shown)); err != nil {
			return fail(err)
		}
	case name == "show":
		c, i, err := find(&shown, a[0])
		if err != nil {
			return fail(err)
		}
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			Column string `json:"column"`
			board.Card
		}{shown.Columns[c].Title, shown.Columns[c].Cards[i]}); err != nil {
			return fail(err)
		}
	}
	return 0
}

// save is the hub's PUT for a program that serves a board itself: base is the
// board that program last read, board what it has now, merged against the file.
// A null or missing board would decode as an empty one, and the merge would
// then delete every card in base from the file; so would a board with no
// columns. An unknown field is refused, as Parse does, never dropped.
func save(file string, stdin io.Reader, stdout io.Writer, fail func(error) int) int {
	var req struct{ Base, Board *board.Board }
	dec := json.NewDecoder(stdin)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return fail(fmt.Errorf("stdin: %w", err))
	}
	if req.Base == nil || req.Board == nil {
		return fail(errors.New("stdin must hold {\"base\": BOARD, \"board\": BOARD}"))
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail(errors.New("stdin holds more than one JSON object"))
	}
	for _, b := range []board.Board{*req.Base, *req.Board} {
		if _, err := board.CheckIDs(b); err != nil {
			return fail(err)
		}
	}
	if len(req.Board.Columns) == 0 && slices.ContainsFunc(req.Base.Columns, func(c board.Column) bool { return len(c.Cards) > 0 }) {
		return fail(errors.New("board has no columns, which would delete every card in base"))
	}
	// Update returns a file it left alone as it is on disk, which need not be the canonical form.
	var out string
	if _, err := board.Update(file, func(disk *board.Board) error {
		*disk = board.Merge(*req.Base, *req.Board, *disk)
		out = board.Write(*disk)
		return nil
	}); err != nil {
		return fail(err)
	}
	io.WriteString(stdout, out) //nolint:errcheck // The board is already saved; failure to print it cannot undo that.
	return 0
}

func find(b *board.Board, id string) (int, int, error) {
	for c, col := range b.Columns {
		for i, card := range col.Cards {
			if card.ID == id {
				return c, i, nil
			}
		}
	}
	return 0, 0, fmt.Errorf("no card has the id %q: kban show prints each card's id", id)
}

func column(b *board.Board, title string) (int, error) {
	var titles []string
	for c, col := range b.Columns {
		if col.Title == title {
			return c, nil
		}
		titles = append(titles, col.Title)
	}
	return 0, fmt.Errorf("no column %q; columns: %s", title, strings.Join(titles, ", "))
}
