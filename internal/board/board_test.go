package board

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func newBoard(t *testing.T) *Board {
	t.Helper()
	b, err := Init(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestInitSeedsAccountsAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "board.db")
	b, err := Init(path)
	if err != nil {
		t.Fatalf("first Init: %v", err)
	}
	got, err := b.Accounts()
	if err != nil {
		t.Fatalf("Accounts: %v", err)
	}
	if strings.Join(got, ",") != "ceo,manager,doc-review,diagram-review" {
		t.Fatalf("accounts = %v, want seed order", got)
	}
	b.Close()

	b, err = Init(path)
	if err != nil {
		t.Fatalf("second Init: %v", err)
	}
	defer b.Close()
	got, _ = b.Accounts()
	if len(got) != len(SeedAccounts) {
		t.Fatalf("accounts after second Init = %v, want %d", got, len(SeedAccounts))
	}
}

func TestInitFilePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.db")
	b, err := Init(path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	b.Close()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", fi.Mode().Perm())
	}
}

func TestInitRefusesNonBoardFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.db")
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE notes(id INTEGER PRIMARY KEY, text TEXT)`); err != nil {
		t.Fatalf("seed foreign table: %v", err)
	}
	db.Close()

	if _, err := Init(path); !errors.Is(err, ErrNotBoard) {
		t.Fatalf("Init on foreign db = %v, want ErrNotBoard", err)
	}
}

func TestOpenMissing(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "nope.db")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open missing = %v, want ErrNotFound", err)
	}
}

func TestPostAndLast(t *testing.T) {
	b := newBoard(t)
	if got, err := b.Last(10); err != nil || len(got) != 0 {
		t.Fatalf("Last on empty = %v, %v; want empty, nil", got, err)
	}

	for i, want := range []struct{ sender, body string }{
		{"ceo", "hello"},
		{"manager", "second"},
		{"doc-review", "third"},
	} {
		m, err := b.Post(want.sender, want.body)
		if err != nil {
			t.Fatalf("Post %d: %v", i, err)
		}
		if m.ID != int64(i+1) {
			t.Fatalf("Post %d id = %d, want %d", i, m.ID, i+1)
		}
		if m.CreatedAt.IsZero() {
			t.Fatalf("Post %d has zero timestamp", i)
		}
	}

	all, err := b.Last(10)
	if err != nil {
		t.Fatalf("Last: %v", err)
	}
	if len(all) != 3 || all[0].Body != "hello" || all[2].Body != "third" {
		t.Fatalf("Last order/content = %+v", all)
	}

	tail, err := b.Last(2)
	if err != nil {
		t.Fatalf("Last(2): %v", err)
	}
	if len(tail) != 2 || tail[0].Sender != "manager" || tail[1].Sender != "doc-review" {
		t.Fatalf("Last(2) = %+v, want manager then doc-review", tail)
	}
}

func TestPostStoresVerbatimExceptTrimming(t *testing.T) {
	b := newBoard(t)
	body := "  line one\n@ceo #tag line two  "
	m, err := b.Post("ceo", body)
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if m.Body != "line one\n@ceo #tag line two" {
		t.Fatalf("body = %q", m.Body)
	}
	got, _ := b.Last(1)
	if got[0].Body != m.Body {
		t.Fatalf("stored body = %q, want %q", got[0].Body, m.Body)
	}
}

func TestPostStoresSQLPayloadAsText(t *testing.T) {
	b := newBoard(t)
	payload := `'); DROP TABLE messages; --`
	m, err := b.Post("ceo", payload)
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	got, err := b.Last(1)
	if err != nil {
		t.Fatalf("Last: %v", err)
	}
	if len(got) != 1 || got[0].Body != payload || got[0].ID != m.ID {
		t.Fatalf("Last = %+v, want the payload stored verbatim", got)
	}
	// The table still exists and still holds the message.
	if _, err := b.Post("ceo", "still works"); err != nil {
		t.Fatalf("Post after payload: %v", err)
	}
}

func TestPostRejectsBadInput(t *testing.T) {
	b := newBoard(t)

	if _, err := b.Post("nobody", "hi"); !errors.Is(err, ErrUnknownAccount) {
		t.Fatalf("unknown sender = %v, want ErrUnknownAccount", err)
	}
	for _, body := range []string{"", "   ", "\n\t"} {
		if _, err := b.Post("ceo", body); !errors.Is(err, ErrEmptyMessage) {
			t.Fatalf("Post(%q) = %v, want ErrEmptyMessage", body, err)
		}
	}
	exact := strings.Repeat("a", MaxMessageChars)
	if _, err := b.Post("ceo", exact); err != nil {
		t.Fatalf("Post at limit: %v", err)
	}
	over := strings.Repeat("é", MaxMessageChars+1)
	if utf8.RuneCountInString(over) != MaxMessageChars+1 {
		t.Fatal("test setup: expected rune count")
	}
	if _, err := b.Post("ceo", over); !errors.Is(err, ErrMessageTooLong) {
		t.Fatalf("Post over limit (runes) = %v, want ErrMessageTooLong", err)
	}
}

func TestLastRejectsBadLimit(t *testing.T) {
	b := newBoard(t)
	for _, n := range []int{0, -1, MaxReadLimit + 1} {
		if _, err := b.Last(n); !errors.Is(err, ErrBadLimit) {
			t.Fatalf("Last(%d) = %v, want ErrBadLimit", n, err)
		}
	}
}

func TestConcurrentWritesGetUniqueIDs(t *testing.T) {
	b := newBoard(t)
	const n = 20
	var wg sync.WaitGroup
	ids := make(chan int64, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := b.Post("manager", "concurrent")
			if err != nil {
				errs <- err
				return
			}
			ids <- m.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatalf("Post: %v", err)
	}
	seen := map[int64]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %d", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("got %d ids, want %d", len(seen), n)
	}
}

func TestSeparateOpenSeesExistingMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.db")
	first, err := Init(path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if _, err := first.Post("ceo", "from first handle"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	first.Close()

	second, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer second.Close()
	got, err := second.Last(5)
	if err != nil {
		t.Fatalf("Last: %v", err)
	}
	if len(got) != 1 || got[0].Body != "from first handle" {
		t.Fatalf("Last = %+v", got)
	}
}

func TestDefaultPathRespectsXDG(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg-test")
	got, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath: %v", err)
	}
	if got != "/tmp/xdg-test/mb/board.db" {
		t.Fatalf("DefaultPath = %q", got)
	}
}

func TestPageWalksBackFromNewest(t *testing.T) {
	b := newBoard(t)
	for i := 1; i <= 7; i++ {
		if _, err := b.Post("manager", "m"+string(rune('0'+i))); err != nil {
			t.Fatalf("Post: %v", err)
		}
	}

	got, total, err := b.Page(1, 3)
	if err != nil || total != 7 || len(got) != 3 {
		t.Fatalf("Page(1,3) = %d msgs, total %d, err %v; want 3, 7, nil", len(got), total, err)
	}
	if got[0].Body != "m5" || got[2].Body != "m7" {
		t.Fatalf("page 1 = %s..%s, want m5..m7 oldest first", got[0].Body, got[2].Body)
	}

	got, total, err = b.Page(2, 3)
	if err != nil || total != 7 || len(got) != 3 || got[0].Body != "m2" || got[2].Body != "m4" {
		t.Fatalf("page 2 = %+v, total %d, err %v; want m2..m4", got, total, err)
	}

	got, total, err = b.Page(3, 3)
	if err != nil || total != 7 || len(got) != 1 || got[0].Body != "m1" {
		t.Fatalf("page 3 = %+v, total %d, err %v; want just m1", got, total, err)
	}

	got, total, err = b.Page(4, 3)
	if err != nil || total != 7 || len(got) != 0 {
		t.Fatalf("page 4 = %+v, total %d, err %v; want empty, 7, nil", got, total, err)
	}

	if _, _, err := b.Page(0, 3); !errors.Is(err, ErrBadPage) {
		t.Fatalf("Page(0,3) err = %v, want ErrBadPage", err)
	}
	for _, per := range []int{0, MaxReadLimit + 1} {
		if _, _, err := b.Page(1, per); !errors.Is(err, ErrBadLimit) {
			t.Fatalf("Page(1,%d) err = %v, want ErrBadLimit", per, err)
		}
	}
}

func TestCountAndLatestAt(t *testing.T) {
	b := newBoard(t)
	n, err := b.Count()
	if err != nil || n != 0 {
		t.Fatalf("Count on empty = %d, %v; want 0", n, err)
	}
	if _, ok, err := b.LatestAt(); err != nil || ok {
		t.Fatalf("LatestAt on empty = ok %v, err %v; want false, nil", ok, err)
	}
	if _, err := b.Post("ceo", "one"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if _, err := b.Post("ceo", "two"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	n, err = b.Count()
	if err != nil || n != 2 {
		t.Fatalf("Count = %d, %v; want 2", n, err)
	}
	latest, ok, err := b.LatestAt()
	if err != nil || !ok || time.Since(latest) > time.Minute {
		t.Fatalf("LatestAt = %v, %v, %v; want a recent time", latest, ok, err)
	}
}
