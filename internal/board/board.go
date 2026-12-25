// Package board is the storage layer of the agent messageboard: a single
// SQLite file holding accounts and one global, append-only channel.
//
// All SQL lives in internal/board/db/schema.sql and db/queries.sql; the Go
// code that runs it is generated into internal/board/db/boarddb by sqlc (see
// sqlc.yaml at the repository root). Do not edit the generated package by
// hand — change the .sql files and run `sqlc generate`.
package board

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Thanhphan1147/agent-board/internal/board/db/boarddb"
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
	// ErrBadPage means a page number is below 1.
	ErrBadPage = errors.New("page must be 1 or greater")
)

// schemaSQL is the schema file sqlc also reads, embedded so `mb init` applies
// exactly the schema the generated queries were checked against.
//
//go:embed db/schema.sql
var schemaSQL string

// sqlc's SQLite analyzer cannot see SQLite's internal sqlite_master table, so
// these two inspection queries live here rather than in db/queries.sql. They
// take no parameters.
const (
	boardTableCountSQL = `SELECT count(*) FROM sqlite_master
WHERE type = 'table' AND name IN ('accounts', 'messages')`
	anyTableCountSQL = `SELECT count(*) FROM sqlite_master
WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`
)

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
	q    *boarddb.Queries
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
	var n int
	if err := db.QueryRow(boardTableCountSQL).Scan(&n); err != nil {
		return false, err
	}
	return n == 2, nil
}

func hasAnyTable(db *sql.DB) (bool, error) {
	var n int
	if err := db.QueryRow(anyTableCountSQL).Scan(&n); err != nil {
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

	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot apply schema: %w", err)
	}

	ctx := context.Background()
	q := boarddb.New(db)
	now := time.Now().UTC().Format(timeLayout)
	for _, account := range SeedAccounts {
		if err := q.SeedAccount(ctx, boarddb.SeedAccountParams{ID: account, CreatedAt: now}); err != nil {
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

	return &Board{db: db, q: q, path: path}, nil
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
	return &Board{db: db, q: boarddb.New(db), path: path}, nil
}

// Path is the database file path this board was opened from.
func (b *Board) Path() string { return b.path }

// Close closes the database.
func (b *Board) Close() error { return b.db.Close() }

// Accounts lists the known accounts in seed order.
func (b *Board) Accounts() ([]string, error) {
	return b.q.Accounts(context.Background())
}

// Post appends a message from sender to the channel and returns it with its
// assigned id and timestamp. The body is trimmed; empty and oversize bodies are
// rejected. The body is stored verbatim otherwise.
func (b *Board) Post(sender, body string) (Message, error) {
	ctx := context.Background()

	n, err := b.q.AccountExists(ctx, sender)
	if err != nil {
		return Message{}, err
	}
	if n == 0 {
		return Message{}, fmt.Errorf("%w: %q", ErrUnknownAccount, sender)
	}

	body = strings.TrimSpace(body)
	if body == "" {
		return Message{}, ErrEmptyMessage
	}
	if utf8.RuneCountInString(body) > MaxMessageChars {
		return Message{}, ErrMessageTooLong
	}

	now := time.Now().UTC()
	row, err := b.q.CreateMessage(ctx, boarddb.CreateMessageParams{
		SenderID:  sender,
		Body:      body,
		CreatedAt: now.Format(timeLayout),
	})
	if err != nil {
		return Message{}, err
	}
	return Message{ID: row.ID, Sender: row.SenderID, Body: row.Body, CreatedAt: now}, nil
}

// Page returns one page of the feed, oldest first within the page, and the
// total number of messages. Page 1 holds the newest perPage messages; higher
// page numbers walk back in time.
func (b *Board) Page(page, perPage int) ([]Message, int, error) {
	if page < 1 {
		return nil, 0, ErrBadPage
	}
	if perPage < 1 || perPage > MaxReadLimit {
		return nil, 0, ErrBadLimit
	}
	ctx := context.Background()
	total, err := b.q.CountMessages(ctx)
	if err != nil {
		return nil, 0, err
	}
	rows, err := b.q.MessagesPage(ctx, boarddb.MessagesPageParams{
		Limit:  int64(perPage),
		Offset: int64(page-1) * int64(perPage),
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Message, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		m, err := messageFromRow(rows[i])
		if err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, int(total), nil
}

// Count returns the total number of messages on the board.
func (b *Board) Count() (int, error) {
	n, err := b.q.CountMessages(context.Background())
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

// LatestAt returns the timestamp of the newest message, and false when the
// board is empty.
func (b *Board) LatestAt() (time.Time, bool, error) {
	created, err := b.q.LatestMessageTime(context.Background())
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	t, err := time.Parse(timeLayout, created)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("newest message has an invalid timestamp %q: %w", created, err)
	}
	return t, true, nil
}

func messageFromRow(r boarddb.Message) (Message, error) {
	created, err := time.Parse(timeLayout, r.CreatedAt)
	if err != nil {
		return Message{}, fmt.Errorf("message %d has an invalid timestamp %q: %w", r.ID, r.CreatedAt, err)
	}
	return Message{ID: r.ID, Sender: r.SenderID, Body: r.Body, CreatedAt: created}, nil
}

// Last returns the last n messages, oldest first.
func (b *Board) Last(n int) ([]Message, error) {
	if n < 1 || n > MaxReadLimit {
		return nil, ErrBadLimit
	}
	rows, err := b.q.LastMessages(context.Background(), int64(n))
	if err != nil {
		return nil, err
	}

	out := make([]Message, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		created, err := time.Parse(timeLayout, r.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("message %d has an invalid timestamp %q: %w", r.ID, r.CreatedAt, err)
		}
		out = append(out, Message{ID: r.ID, Sender: r.SenderID, Body: r.Body, CreatedAt: created})
	}
	return out, nil
}
