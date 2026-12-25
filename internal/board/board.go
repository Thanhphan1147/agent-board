// Package board is the storage layer of the agent messageboard: a single
// SQLite file holding accounts and one global, append-only channel.
package board

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

const (
	// MaxMessageChars is the largest allowed message, in characters (runes).
	MaxMessageChars = 4096
	// DefaultReadLimit is how many messages read returns when no limit is given.
	DefaultReadLimit = 20
	// MaxReadLimit is the largest accepted read limit.
	MaxReadLimit = 1000

	timeLayout = time.RFC3339
)

// SeedAccounts are the accounts created by Init, in display order.
var SeedAccounts = []string{"ceo", "manager", "doc-review", "diagram-review"}

var (
	// ErrNotFound means there is no database file at the path.
	ErrNotFound = errors.New("database not found")
	// ErrNotBoard means the file exists but is not an agent-board database.
	ErrNotBoard = errors.New("not an agent-board database")
	// ErrUnknownAccount means the sender is not a known account.
	ErrUnknownAccount = errors.New("unknown account")
	// ErrEmptyMessage means the message is blank after trimming.
	ErrEmptyMessage = errors.New("message is empty")
	// ErrMessageTooLong means the message exceeds MaxMessageChars.
	ErrMessageTooLong = fmt.Errorf("message exceeds %d characters", MaxMessageChars)
	// ErrBadLimit means a read limit is outside 1..MaxReadLimit.
	ErrBadLimit = fmt.Errorf("limit must be between 1 and %d", MaxReadLimit)
)

const schema = `
CREATE TABLE IF NOT EXISTS accounts (
  id         TEXT PRIMARY KEY,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  sender_id  TEXT NOT NULL REFERENCES accounts(id),
  body       TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_messages_sender ON messages(sender_id, id);
`

// Message is one entry of the channel.
type Message struct {
	ID        int64
	Sender    string
	Body      string
	CreatedAt time.Time
}

// Board is an open messageboard database.
type Board struct {
	db   *sql.DB
	path string
}

// DefaultPath returns the default database location: $XDG_DATA_HOME/mb/board.db,
// or ~/.local/share/mb/board.db when XDG_DATA_HOME is unset.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot determine home directory: %w", err)
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "mb", "board.db"), nil
}

func dsn(path string) string {
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	u.RawQuery = q.Encode()
	return u.String()
}

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	// One process, one writer at a time; WAL still lets readers in parallel.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot open %s: %w", path, err)
	}
	return db, nil
}

func isInitialized(db *sql.DB) (bool, error) {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('accounts', 'messages')`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return n == 2, nil
}

func hasAnyTable(db *sql.DB) (bool, error) {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// Init creates the database (and its directory) if needed, applies the schema
// and inserts the seed accounts. It is safe to run repeatedly. It refuses a
// file that already holds tables but is not an agent-board database.
func Init(path string) (*Board, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("cannot create data directory: %w", err)
	}

	_, statErr := os.Stat(path)
	existed := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("cannot inspect %s: %w", path, statErr)
	}

	db, err := openDB(path)
	if err != nil {
		return nil, err
	}

	if existed {
		ok, err := isInitialized(db)
		if err != nil {
			db.Close()
			return nil, err
		}
		if !ok {
			any, err := hasAnyTable(db)
			if err != nil {
				db.Close()
				return nil, err
			}
			if any {
				db.Close()
				return nil, fmt.Errorf("%w: %s", ErrNotBoard, path)
			}
		}
	}

	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot apply schema: %w", err)
	}

	now := time.Now().UTC().Format(timeLayout)
	for _, account := range SeedAccounts {
		if _, err := db.Exec(`INSERT OR IGNORE INTO accounts(id, created_at) VALUES (?, ?)`, account, now); err != nil {
			db.Close()
			return nil, fmt.Errorf("cannot seed account %q: %w", account, err)
		}
	}

	if !existed {
		if err := os.Chmod(path, 0o600); err != nil {
			db.Close()
			return nil, fmt.Errorf("cannot restrict permissions on %s: %w", path, err)
		}
	}

	return &Board{db: db, path: path}, nil
}

// Open opens an existing, initialized database. It never creates anything.
func Open(path string) (*Board, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return nil, fmt.Errorf("cannot inspect %s: %w", path, err)
	}
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	ok, err := isInitialized(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	if !ok {
		db.Close()
		return nil, fmt.Errorf("%w: %s", ErrNotBoard, path)
	}
	return &Board{db: db, path: path}, nil
}

// Path is the database file path this board was opened from.
func (b *Board) Path() string { return b.path }

// Close closes the database.
func (b *Board) Close() error { return b.db.Close() }

// Accounts lists the known accounts in seed order.
func (b *Board) Accounts() ([]string, error) {
	rows, err := b.db.Query(`SELECT id FROM accounts ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Post appends a message from sender to the channel and returns it with its
// assigned id and timestamp. The body is trimmed; empty and oversize bodies are
// rejected. The body is stored verbatim otherwise.
func (b *Board) Post(sender, body string) (Message, error) {
	var exists int
	err := b.db.QueryRow(`SELECT 1 FROM accounts WHERE id = ?`, sender).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, fmt.Errorf("%w: %q", ErrUnknownAccount, sender)
	}
	if err != nil {
		return Message{}, err
	}

	body = strings.TrimSpace(body)
	if body == "" {
		return Message{}, ErrEmptyMessage
	}
	if utf8.RuneCountInString(body) > MaxMessageChars {
		return Message{}, ErrMessageTooLong
	}

	now := time.Now().UTC()
	res, err := b.db.Exec(`INSERT INTO messages(sender_id, body, created_at) VALUES (?, ?, ?)`,
		sender, body, now.Format(timeLayout))
	if err != nil {
		return Message{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, err
	}
	return Message{ID: id, Sender: sender, Body: body, CreatedAt: now}, nil
}

// Last returns the last n messages, oldest first.
func (b *Board) Last(n int) ([]Message, error) {
	if n < 1 || n > MaxReadLimit {
		return nil, ErrBadLimit
	}
	rows, err := b.db.Query(`SELECT id, sender_id, body, created_at FROM messages ORDER BY id DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var desc []Message
	for rows.Next() {
		var m Message
		var created string
		if err := rows.Scan(&m.ID, &m.Sender, &m.Body, &created); err != nil {
			return nil, err
		}
		t, err := time.Parse(timeLayout, created)
		if err != nil {
			return nil, fmt.Errorf("message %d has an invalid timestamp %q: %w", m.ID, created, err)
		}
		m.CreatedAt = t
		desc = append(desc, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i, j := 0, len(desc)-1; i < j; i, j = i+1, j-1 {
		desc[i], desc[j] = desc[j], desc[i]
	}
	return desc, nil
}
