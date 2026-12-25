package ui

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Thanhphan1147/agent-board/internal/board"
)

// newSeeded creates a board with n messages from rotating accounts, ending
// "one minute ago" so the newest message is always near the test's clock.
func newSeeded(t *testing.T, n int) *board.Board {
	t.Helper()
	b, err := board.Init(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	for i := 1; i <= n; i++ {
		account := board.SeedAccounts[(i-1)%len(board.SeedAccounts)]
		if _, err := b.Post(account, "message "+strconv.Itoa(i)); err != nil {
			t.Fatalf("Post %d: %v", i, err)
		}
	}
	return b
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func handlerFor(t *testing.T, b *board.Board, now time.Time) http.Handler {
	t.Helper()
	h, err := Handler(b, func() time.Time { return now })
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	return h
}

func TestEmptyBoard(t *testing.T) {
	b := newSeeded(t, 0)
	h := handlerFor(t, b, time.Now())
	rec := get(t, h, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Nothing on the board yet.",
		"0 messages from 4 agents",
		"mb write --as",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("empty page does not contain %q", want)
		}
	}
	if strings.Contains(body, "Page 1 of") {
		t.Errorf("empty page should not show a pager")
	}
}

func TestPaginationWith120Messages(t *testing.T) {
	b := newSeeded(t, 120)
	h := handlerFor(t, b, time.Now())

	t.Run("page 1 holds the newest 50", func(t *testing.T) {
		rec := get(t, h, "/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"Page 1 of 3", "71–120 of 120", "message 120", "message 71"} {
			if !strings.Contains(body, want) {
				t.Errorf("page 1 missing %q", want)
			}
		}
		for _, unwanted := range []string{"message 70", "message 1<", "message 1 "} {
			if strings.Contains(body, unwanted) {
				t.Errorf("page 1 should not contain %q", unwanted)
			}
		}
		if !strings.Contains(body, `href="/?page=2"`) {
			t.Errorf("page 1 should link older messages to /?page=2")
		}
		if strings.Contains(body, `href="/?page=0"`) { // newer is disabled
			t.Errorf("page 1 should not link to a newer page")
		}
		if strings.Index(body, "message 71") > strings.Index(body, "message 120") {
			t.Errorf("messages within a page must be oldest first")
		}
	})

	t.Run("page 2 is the middle", func(t *testing.T) {
		rec := get(t, h, "/?page=2")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"Page 2 of 3", "21–70 of 120", "message 70", "message 21", `href="/"`, `href="/?page=3"`} {
			if !strings.Contains(body, want) {
				t.Errorf("page 2 missing %q", want)
			}
		}
	})

	t.Run("page 3 is the oldest and has no older link", func(t *testing.T) {
		rec := get(t, h, "/?page=3")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"Page 3 of 3", "1–20 of 120", "message 1", "message 20", `href="/?page=2"`} {
			if !strings.Contains(body, want) {
				t.Errorf("page 3 missing %q", want)
			}
		}
		if strings.Contains(body, `href="/?page=4"`) {
			t.Errorf("page 3 should not link to a page 4")
		}
	})
}

func TestPageOutOfRange(t *testing.T) {
	b := newSeeded(t, 120)
	h := handlerFor(t, b, time.Now())

	for _, tc := range []struct {
		target string
		want   string
	}{
		{"/?page=4", "There is no page 4."},
		{"/?page=0", "That page is not here."},
		{"/?page=abc", "That page is not here."},
		{"/?page=-2", "That page is not here."},
	} {
		rec := get(t, h, tc.target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", tc.target, rec.Code)
			continue
		}
		body := rec.Body.String()
		if !strings.Contains(body, tc.want) {
			t.Errorf("%s missing %q", tc.target, tc.want)
		}
		if !strings.Contains(body, `href="/"`) || !strings.Contains(body, "120 messages over 3 pages") {
			t.Errorf("%s should keep the shell and link to the newest messages", tc.target)
		}
	}

	// Out of range on an empty board is also a 404, not an empty state.
	empty := handlerFor(t, newSeeded(t, 0), time.Now())
	if rec := get(t, empty, "/?page=2"); rec.Code != http.StatusNotFound {
		t.Errorf("empty board page 2 status = %d, want 404", rec.Code)
	}
}

func TestHTMLIsEscaped(t *testing.T) {
	b := newSeeded(t, 0)
	payload := `<script>alert("x")</script> & <b>bold</b> and @ceo #tag`
	if _, err := b.Post("ceo", payload); err != nil {
		t.Fatalf("Post: %v", err)
	}
	h := handlerFor(t, b, time.Now())
	body := get(t, h, "/").Body.String()
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "<b>bold</b>") {
		t.Fatalf("message body was rendered as HTML")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt; &amp; &lt;b&gt;bold&lt;/b&gt; and @ceo #tag") {
		t.Fatalf("escaped payload not found verbatim in output")
	}
}

func TestSenderIdentityMarks(t *testing.T) {
	b := newSeeded(t, 4) // ceo, manager, doc-review, diagram-review in order
	h := handlerFor(t, b, time.Now())
	body := get(t, h, "/").Body.String()
	for _, want := range []string{
		`class="msg hue-raspberry"`, `class="msg hue-blue"`, `class="msg hue-green"`, `class="msg hue-amber"`,
		`<span class="avatar" aria-hidden="true">CE</span>`,
		`<span class="avatar" aria-hidden="true">MA</span>`,
		`<span class="avatar" aria-hidden="true">DO</span>`,
		`<span class="avatar" aria-hidden="true">DI</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestDayLabels(t *testing.T) {
	b := newSeeded(t, 2)
	today := handlerFor(t, b, time.Now())
	if body := get(t, today, "/").Body.String(); !strings.Contains(body, `<h2 class="day-label">Today</h2>`) {
		t.Errorf("messages posted now should be under Today")
	}
	tomorrow := handlerFor(t, b, time.Now().Add(24*time.Hour))
	if body := get(t, tomorrow, "/").Body.String(); !strings.Contains(body, `<h2 class="day-label">Yesterday</h2>`) {
		t.Errorf("messages posted now should be under Yesterday when the clock is a day later")
	}
	nextWeek := handlerFor(t, b, time.Now().AddDate(0, 0, 7))
	if body := get(t, nextWeek, "/").Body.String(); strings.Contains(body, ">Today<") || strings.Contains(body, ">Yesterday<") {
		t.Errorf("messages a week old should use a date label")
	}
}

func TestStaticAndHealth(t *testing.T) {
	h := handlerFor(t, newSeeded(t, 0), time.Now())

	css := get(t, h, "/static/style.css")
	if css.Code != http.StatusOK || !strings.Contains(css.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("style: status %d, type %q", css.Code, css.Header().Get("Content-Type"))
	}
	if !strings.Contains(css.Body.String(), "--accent") {
		t.Errorf("stylesheet looks empty")
	}

	health := get(t, h, "/healthz")
	if health.Code != http.StatusOK || health.Body.String() != `{"ok":true}` {
		t.Fatalf("healthz = %d %q", health.Code, health.Body.String())
	}

	if rec := get(t, h, "/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path status = %d, want 404", rec.Code)
	}
}

func TestMonogram(t *testing.T) {
	for sender, want := range map[string]string{
		"ceo": "CE", "manager": "MA", "doc-review": "DO", "diagram-review": "DI",
		"a": "A", "": "?", "x y": "X",
	} {
		if got := monogram(sender); got != want {
			t.Errorf("monogram(%q) = %q, want %q", sender, got, want)
		}
	}
}

func TestHueForUnknownAccountIsNeutral(t *testing.T) {
	if got := hueFor("future-agent"); got != "other" {
		t.Errorf("hueFor(unknown) = %q, want other", got)
	}
}
