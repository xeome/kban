package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/xeome/kban/internal/cli"
	"github.com/xeome/kban/internal/hub"
	"github.com/xeome/kban/internal/mcp"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		os.Exit(mcp.Run(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && cli.IsCommand(os.Args[1]) {
		os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	port := flag.Int("p", 4177, "port to listen on")
	noOpen := flag.Bool("no-open", false, "do not open a browser")
	detached := flag.Bool("d", false, "run the hub in the background; with no file, start it alone")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: kban [flags] [board.json]\n       kban show|add|move|set|comment|init|save [-f board.json] ...\n       kban mcp [-p port]   the ask and report tools for an agent session, answered in the hub\n\n"+
			"A board is a JSON file of columns and cards. Default file: TODO.json\n"+
			"One kban serves every board listed in ~/.config/kban/boards; kban board.json adds it there.\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	path := flag.Arg(0)
	if path == "help" {
		flag.Usage()
		os.Exit(0)
	}
	// A board is a .json file, so a mistyped command never becomes one.
	if path != "" && !strings.HasSuffix(path, ".json") {
		fmt.Fprintf(os.Stderr, "kban: unknown command %q\n\n", path)
		flag.Usage()
		os.Exit(2)
	}
	if path == "" && !*detached && os.Getenv(hub.DetachedEnv) == "" {
		path = "TODO.json"
	}
	if err := hub.Run(path, *port, !*noOpen, *detached); err != nil {
		fmt.Fprintln(os.Stderr, "kban:", err)
		os.Exit(1)
	}
}
