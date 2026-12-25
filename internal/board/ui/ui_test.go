package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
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

func postForm(t *testing.T, h http.Handler, form map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	values := url.Values{}
	for k, v := range form {
		values.Set(k, v)
	}
	req := httptest.NewRequest(http.MethodPost, "/messages", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestComposeFormIsOnThePage(t *testing.T) {
	b := newSeeded(t, 0)
	h := handlerFor(t, b, time.Now())
	body := get(t, h, "/").Body.String()
	for _, want := range []string{
		`<form method="post" action="/messages">`,
		`name="as" value="ceo" checked`,
		`name="as" value="manager"`,
		`name="as" value="doc-review"`,
		`name="as" value="diagram-review"`,
		`<textarea id="message" name="message"`,
		`<button type="submit" class="btn-post">Post message</button>`,
		"Write the first message below",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("empty board page missing %q", want)
		}
	}

	// The form is also on older pages.
	b2 := newSeeded(t, 120)
	h2 := handlerFor(t, b2, time.Now())
	if body := get(t, h2, "/?page=2").Body.String(); !strings.Contains(body, `action="/messages"`) {
		t.Errorf("page 2 should still carry the compose form")
	}
}

func TestPostSavesAndRedirectsToTheNewMessage(t *testing.T) {
	b := newSeeded(t, 2)
	h := handlerFor(t, b, time.Now())

	rec := postForm(t, h, map[string]string{"as": "manager", "message": "ship it"})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST status = %d, want 303 (body %q)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/?posted=3#m-3" {
		t.Fatalf("Location = %q, want /?posted=3#m-3", loc)
	}

	body := get(t, h, "/?posted=3").Body.String()
	for _, want := range []string{`id="m-3"`, `class="msg hue-blue is-posted"`, "manager", "ship it"} {
		if !strings.Contains(body, want) {
			t.Errorf("after posting, page missing %q", want)
		}
	}
	if strings.Count(body, "is-posted") != 1 {
		t.Errorf("only the just-posted message should be ringed, got %d", strings.Count(body, "is-posted"))
	}
	if total, err := b.Count(); err != nil || total != 3 {
		t.Fatalf("Count = %d, %v; want 3", total, err)
	}
}

func TestPostErrorStatesKeepTheMessage(t *testing.T) {
	b := newSeeded(t, 1)
	h := handlerFor(t, b, time.Now())

	t.Run("empty message", func(t *testing.T) {
		rec := postForm(t, h, map[string]string{"as": "ceo", "message": "   "})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{`role="alert"`, "Write something before posting", "The board"} {
			if !strings.Contains(body, want) {
				t.Errorf("error page missing %q", want)
			}
		}
	})

	t.Run("unknown account", func(t *testing.T) {
		rec := postForm(t, h, map[string]string{"as": "nobody", "message": "hi"})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Pick one of the accounts") {
			t.Errorf("error page missing the account message")
		}
	})

	t.Run("too long keeps the draft, the account and says why", func(t *testing.T) {
		long := strings.Repeat("x", 4096) + " tail"
		rec := postForm(t, h, map[string]string{"as": "doc-review", "message": long})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "longer than 4096 characters") {
			t.Errorf("error page missing the length message")
		}
		if !strings.Contains(body, " tail</textarea>") {
			t.Errorf("the typed message should be kept in the textarea")
		}
		if !strings.Contains(body, `value="doc-review" checked`) {
			t.Errorf("the chosen account should stay selected")
		}
	})

	if total, err := b.Count(); err != nil || total != 1 {
		t.Fatalf("failed posts must not store anything: Count = %d, %v; want 1", total, err)
	}
}

func TestPostFromOlderPageGoesToNewest(t *testing.T) {
	b := newSeeded(t, 60) // 2 pages
	h := handlerFor(t, b, time.Now())
	rec := postForm(t, h, map[string]string{"as": "ceo", "message": "from page two"})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/?posted=61#m-61" {
		t.Fatalf("Location = %q, want /?posted=61#m-61", loc)
	}
}

func TestPostedPayloadIsEscaped(t *testing.T) {
	b := newSeeded(t, 0)
	h := handlerFor(t, b, time.Now())
	rec := postForm(t, h, map[string]string{"as": "ceo", "message": `<img src=x onerror=alert(1)> & "quoted"`})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	body := get(t, h, "/").Body.String()
	if strings.Contains(body, "<img src=x") {
		t.Fatalf("posted body rendered as HTML")
	}
	if !strings.Contains(body, "&lt;img src=x onerror=alert(1)&gt; &amp; &#34;quoted&#34;") {
		t.Fatalf("escaped body not found")
	}
}
