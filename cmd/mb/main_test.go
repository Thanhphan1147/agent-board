package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func execMB(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code = run(args, &out, &errBuf)
	return out.String(), errBuf.String(), code
}

func initBoard(t *testing.T) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "board.db")
	_, stderr, code := execMB(t, "init", "--db", db)
	if code != 0 {
		t.Fatalf("init failed (%d): %s", code, stderr)
	}
	return db
}

func TestInitPrintsPathAndAccounts(t *testing.T) {
	db := filepath.Join(t.TempDir(), "board.db")
	out, stderr, code := execMB(t, "init", "--db", db)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(out, "database: "+db) {
		t.Fatalf("stdout = %q, want database path", out)
	}
	if !strings.Contains(out, "accounts: ceo, manager, doc-review, diagram-review") {
		t.Fatalf("stdout = %q, want accounts line", out)
	}
	// Idempotent.
	out2, stderr, code := execMB(t, "init", "--db", db)
	if code != 0 || out2 != out {
		t.Fatalf("second init exit %d out %q stderr %q, want same output", code, out2, stderr)
	}
}

func TestAccounts(t *testing.T) {
	db := initBoard(t)
	out, stderr, code := execMB(t, "accounts", "--db", db)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if out != "ceo\nmanager\ndoc-review\ndiagram-review\n" {
		t.Fatalf("accounts = %q", out)
	}
}

func TestWriteThenRead(t *testing.T) {
	db := initBoard(t)
	out, stderr, code := execMB(t, "write", "--db", db, "--as", "ceo", "hello", "world")
	if code != 0 {
		t.Fatalf("write exit %d: %s", code, stderr)
	}
	if out != "#1\n" {
		t.Fatalf("write output = %q, want #1", out)
	}
	_, stderr, code = execMB(t, "write", "--db", db, "--as", "doc-review", "reviewed 2 docs")
	if code != 0 {
		t.Fatalf("write exit %d: %s", code, stderr)
	}

	out, stderr, code = execMB(t, "read", "--db", db)
	if code != 0 {
		t.Fatalf("read exit %d: %s", code, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("read lines = %q", lines)
	}
	re := regexp.MustCompile(`^\[\d+\] \d{4}-\d{2}-\d{2} \d{2}:\d{2} (ceo|doc-review): .*$`)
	for _, l := range lines {
		if !re.MatchString(l) {
			t.Fatalf("line %q does not match expected format", l)
		}
	}
	if !strings.HasPrefix(lines[0], "[1] ") || !strings.HasSuffix(lines[0], "ceo: hello world") {
		t.Fatalf("line 0 = %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], "doc-review: reviewed 2 docs") {
		t.Fatalf("line 1 = %q", lines[1])
	}
}

func TestReadLimitAndOrder(t *testing.T) {
	db := initBoard(t)
	for _, body := range []string{"one", "two", "three", "four"} {
		if _, stderr, code := execMB(t, "write", "--db", db, "--as", "manager", body); code != 0 {
			t.Fatalf("write %s exit %d: %s", body, code, stderr)
		}
	}
	out, _, code := execMB(t, "read", "--db", db, "-n", "2")
	if code != 0 {
		t.Fatalf("read exit %d", code)
	}
	if !strings.Contains(out, "manager: three") || !strings.Contains(out, "manager: four") {
		t.Fatalf("read -n 2 = %q, want the last two", out)
	}
	if strings.Contains(out, "one") || strings.Contains(out, "two") {
		t.Fatalf("read -n 2 = %q, must not include older messages", out)
	}
	if strings.Index(out, "three") > strings.Index(out, "four") {
		t.Fatalf("read -n 2 not oldest first: %q", out)
	}
}

func TestReadEmptyBoardPrintsNothing(t *testing.T) {
	db := initBoard(t)
	out, stderr, code := execMB(t, "read", "--db", db)
	if code != 0 || out != "" {
		t.Fatalf("read empty = %q (exit %d, stderr %q), want empty and 0", out, code, stderr)
	}
}

func TestWriteDashMessageUsesTerminator(t *testing.T) {
	db := initBoard(t)
	_, stderr, code := execMB(t, "write", "--db", db, "--as", "ceo", "--", "-leading dash")
	if code != 0 {
		t.Fatalf("write exit %d: %s", code, stderr)
	}
	out, _, _ := execMB(t, "read", "--db", db)
	if !strings.HasSuffix(strings.TrimSuffix(out, "\n"), "ceo: -leading dash") {
		t.Fatalf("read = %q", out)
	}
}

func TestErrors(t *testing.T) {
	db := initBoard(t)
	missing := filepath.Join(t.TempDir(), "missing.db")

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{"unknown command", []string{"frobnicate"}, 2, "unknown command"},
		{"no command", nil, 2, "Usage:"},
		{"write without --as", []string{"write", "--db", db, "hi"}, 2, "--as"},
		{"write without message", []string{"write", "--db", db, "--as", "ceo"}, 2, "requires a message"},
		{"write unknown account", []string{"write", "--db", db, "--as", "nobody", "hi"}, 1, `unknown account`},
		{"write blank message", []string{"write", "--db", db, "--as", "ceo", "   "}, 1, "message is empty"},
		{"write too long", []string{"write", "--db", db, "--as", "ceo", strings.Repeat("a", 4097)}, 1, "4096"},
		{"write missing db", []string{"write", "--db", missing, "--as", "ceo", "hi"}, 1, "database not found"},
		{"read missing db", []string{"read", "--db", missing}, 1, "database not found"},
		{"read n zero", []string{"read", "--db", db, "-n", "0"}, 1, "between 1 and 1000"},
		{"read n too big", []string{"read", "--db", db, "-n", "1001"}, 1, "between 1 and 1000"},
		{"read positional", []string{"read", "--db", db, "extra"}, 2, "no positional"},
		{"unknown flag", []string{"read", "--db", db, "--bogus"}, 2, "flag provided but not defined"},
		{"serve missing db", []string{"serve", "--db", missing}, 1, "database not found"},
		{"serve positional", []string{"serve", "--db", db, "extra"}, 2, "no positional"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, code := execMB(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d (stdout %q, stderr %q)", code, tc.wantCode, out, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
			if out != "" {
				t.Fatalf("stdout = %q on error, want empty", out)
			}
		})
	}
}

func TestBodyNotLeakedOnLengthError(t *testing.T) {
	db := initBoard(t)
	secret := strings.Repeat("x", 5000)
	_, stderr, code := execMB(t, "write", "--db", db, "--as", "ceo", secret)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if strings.Contains(stderr, "xxxx") {
		t.Fatalf("stderr leaks the message body: %q", stderr)
	}
}

func TestDBResolutionOrder(t *testing.T) {
	envDB := filepath.Join(t.TempDir(), "env.db")
	flagDB := filepath.Join(t.TempDir(), "flag.db")
	t.Setenv("MB_DB", envDB)

	if _, stderr, code := execMB(t, "init"); code != 0 {
		t.Fatalf("init via MB_DB exit %d: %s", code, stderr)
	}
	if _, err := os.Stat(envDB); err != nil {
		t.Fatalf("MB_DB database was not created: %v", err)
	}

	if _, stderr, code := execMB(t, "init", "--db", flagDB); code != 0 {
		t.Fatalf("init via --db exit %d: %s", code, stderr)
	}
	if _, err := os.Stat(flagDB); err != nil {
		t.Fatalf("--db database was not created: %v", err)
	}
}

func TestHelp(t *testing.T) {
	out, _, code := execMB(t, "help")
	if code != 0 || !strings.Contains(out, "mb read") || !strings.Contains(out, "mb write") || !strings.Contains(out, "mb serve") {
		t.Fatalf("help exit %d out %q", code, out)
	}
}
