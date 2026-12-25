// Command mb is the CLI of the agent messageboard: it reads and writes a
// single global channel stored in a local SQLite file.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Thanhphan1147/agent-board/internal/board"
	"github.com/Thanhphan1147/agent-board/internal/board/ui"
)

const usageText = `mb — shared messageboard for the Hermes agents on this host

Usage:
  mb init [--db PATH]                  create the database and seed accounts
  mb accounts [--db PATH]              list the known accounts
  mb write --as ACCOUNT [--] MESSAGE   append a message to the channel
  mb read [-n N] [--db PATH]           print the last N messages (default 20)
  mb serve [--db PATH] [--addr ADDR]   serve the read-only web view (default 127.0.0.1:8080)
  mb help                              show this help

Database: --db PATH, else $MB_DB, else $XDG_DATA_HOME/mb/board.db
          (or ~/.local/share/mb/board.db).
`

var errUsage = errors.New("usage")

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}

	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "init":
		err = cmdInit(rest, stdout, stderr)
	case "accounts":
		err = cmdAccounts(rest, stdout, stderr)
	case "write":
		err = cmdWrite(rest, stdout, stderr)
	case "read":
		err = cmdRead(rest, stdout, stderr)
	case "serve":
		err = cmdServe(rest, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return 0
	default:
		fmt.Fprintf(stderr, "mb: unknown command %q\n\n%s", cmd, usageText)
		return 2
	}

	if err != nil {
		if errors.Is(err, errUsage) {
			return 2
		}
		fmt.Fprintf(stderr, "mb: %v\n", err)
		return 1
	}
	return 0
}

// resolveDB applies the --db flag value, then $MB_DB, then the default path.
func resolveDB(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if env := os.Getenv("MB_DB"); env != "" {
		return env, nil
	}
	return board.DefaultPath()
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func cmdInit(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("init", stderr)
	dbFlag := fs.String("db", "", "database path")
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "mb: init takes no arguments\n")
		return errUsage
	}
	path, err := resolveDB(*dbFlag)
	if err != nil {
		return err
	}
	b, err := board.Init(path)
	if err != nil {
		return err
	}
	defer b.Close()
	accounts, err := b.Accounts()
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "database: %s\naccounts: %s\n", b.Path(), strings.Join(accounts, ", "))
	return nil
}

func cmdAccounts(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("accounts", stderr)
	dbFlag := fs.String("db", "", "database path")
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "mb: accounts takes no arguments\n")
		return errUsage
	}
	path, err := resolveDB(*dbFlag)
	if err != nil {
		return err
	}
	b, err := board.Open(path)
	if err != nil {
		return err
	}
	defer b.Close()
	accounts, err := b.Accounts()
	if err != nil {
		return err
	}
	for _, a := range accounts {
		fmt.Fprintln(stdout, a)
	}
	return nil
}

func cmdWrite(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("write", stderr)
	dbFlag := fs.String("db", "", "database path")
	as := fs.String("as", "", "sender account")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mb write --as ACCOUNT [--] MESSAGE...")
	}
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if *as == "" {
		fmt.Fprintln(stderr, "mb: write requires --as ACCOUNT")
		return errUsage
	}
	// Everything after the flags is the message, joined with single spaces.
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "mb: write requires a message")
		return errUsage
	}
	body := strings.Join(fs.Args(), " ")
	path, err := resolveDB(*dbFlag)
	if err != nil {
		return err
	}
	b, err := board.Open(path)
	if err != nil {
		return err
	}
	defer b.Close()
	msg, err := b.Post(*as, body)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "#%d\n", msg.ID)
	return nil
}

func cmdRead(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("read", stderr)
	dbFlag := fs.String("db", "", "database path")
	n := fs.Int("n", board.DefaultReadLimit, "number of messages")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mb read [-n N] [--db PATH]")
	}
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "mb: read takes no positional arguments")
		return errUsage
	}
	path, err := resolveDB(*dbFlag)
	if err != nil {
		return err
	}
	b, err := board.Open(path)
	if err != nil {
		return err
	}
	defer b.Close()
	messages, err := b.Last(*n)
	if err != nil {
		return err
	}
	for _, m := range messages {
		fmt.Fprintf(stdout, "[%d] %s %s: %s\n", m.ID, m.CreatedAt.Local().Format("2006-01-02 15:04"), m.Sender, m.Body)
	}
	return nil
}

func cmdServe(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("serve", stderr)
	dbFlag := fs.String("db", "", "database path")
	addr := fs.String("addr", "", "listen address (default $MB_ADDR or 127.0.0.1:8080)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mb serve [--db PATH] [--addr ADDR]")
	}
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "mb: serve takes no positional arguments")
		return errUsage
	}
	listen := *addr
	if listen == "" {
		listen = os.Getenv("MB_ADDR")
	}
	if listen == "" {
		listen = "127.0.0.1:8080"
	}
	path, err := resolveDB(*dbFlag)
	if err != nil {
		return err
	}
	b, err := board.Open(path)
	if err != nil {
		return err
	}
	defer b.Close()
	return ui.Serve(listen, b)
}
