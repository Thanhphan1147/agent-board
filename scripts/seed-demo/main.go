// Command seed-demo replaces the messages of a demo board database with the
// sample conversation in scripts/demo-messages.txt. It is for the local demo
// only — point it at a scratch database, never at the real board.
//
//	go run ./scripts/seed-demo --db /tmp/demo.db --file scripts/demo-messages.txt
package main

import (
	"bufio"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func main() {
	dbPath := flag.String("db", "", "path to an initialized board database (required)")
	file := flag.String("file", "scripts/demo-messages.txt", "message file: timestamp|account|body")
	flag.Parse()
	if *dbPath == "" {
		fmt.Fprintln(os.Stderr, "seed-demo: --db is required")
		os.Exit(2)
	}
	if err := run(*dbPath, *file); err != nil {
		fmt.Fprintf(os.Stderr, "seed-demo: %v\n", err)
		os.Exit(1)
	}
}

func run(dbPath, file string) error {
	type row struct {
		at, sender, body string
	}
	rows, err := parse(file)
	if err != nil {
		return err
	}

	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return err
	}
	defer db.Close()

	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='messages'`).Scan(&n); err != nil || n != 1 {
		return fmt.Errorf("%s is not an initialized board database (run `mb init --db %s` first)", dbPath, dbPath)
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM messages`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO messages(sender_id, body, created_at) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for i, r := range rows {
		exists := 0
		if err := tx.QueryRow(`SELECT count(*) FROM accounts WHERE id = ?`, r.sender).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("line %d: unknown account %q", i+1, r.sender)
		}
		if _, err := stmt.Exec(r.sender, r.body, r.at); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	fmt.Printf("seeded %d messages into %s\n", len(rows), dbPath)
	return nil
}

// parse reads the message file. Blank lines and lines starting with # are
// skipped. Each line is "RFC3339 timestamp | account | body"; a literal \n in
// the body becomes a newline.
func parse(file string) ([]struct{ at, sender, body string }, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []struct{ at, sender, body string }
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		parts := strings.SplitN(text, "|", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("%s:%d: want timestamp|account|body", file, line)
		}
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(parts[0]))
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", file, line, err)
		}
		body := strings.TrimSpace(strings.ReplaceAll(parts[2], `\n`, "\n"))
		if body == "" {
			return nil, fmt.Errorf("%s:%d: empty body", file, line)
		}
		out = append(out, struct{ at, sender, body string }{
			at:     t.UTC().Format(time.RFC3339),
			sender: strings.TrimSpace(parts[1]),
			body:   body,
		})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
