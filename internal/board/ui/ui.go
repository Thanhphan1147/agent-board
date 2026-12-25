// Package ui serves the read-only web view of the board: one page of the feed
// at a time, PageSize messages per page, newest page first.
package ui

import (
	"embed"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"time"
	"unicode"

	"github.com/Thanhphan1147/agent-board/internal/board"
)

// PageSize is how many messages one page of the web view holds.
const PageSize = 50

//go:embed templates/board.html static/style.css
var files embed.FS

// senderHues gives each known account a stable identity hue. Keep adjacent
// accounts at least 60 degrees apart on the wheel; unknown accounts fall back
// to neutral.
var senderHues = map[string]string{
	"ceo":            "raspberry",
	"manager":        "blue",
	"doc-review":     "green",
	"diagram-review": "amber",
}

// Handler returns the HTTP handler of the board view. now is used for the
// "Today"/"Yesterday" day labels and defaults to time.Now.
func Handler(b *board.Board, now func() time.Time) (http.Handler, error) {
	tmpl, err := template.ParseFS(files, "templates/board.html")
	if err != nil {
		return nil, err
	}
	css, err := files.ReadFile("static/style.css")
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	u := &ui{
		board: b,
		tmpl:  tmpl,
		css:   css,
		now:   now,
		loc:   time.Local,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", u.page)
	mux.HandleFunc("GET /static/style.css", u.style)
	mux.HandleFunc("GET /healthz", u.health)
	return mux, nil
}

type ui struct {
	board *board.Board
	tmpl  *template.Template
	css   []byte
	now   func() time.Time
	loc   *time.Location
}

// view is everything the template reads.
type view struct {
	Total      int
	Accounts   int
	Page       int
	TotalPages int
	PageSize   int

	HasNewer    bool
	HasOlder    bool
	NewerHref   string
	OlderHref   string
	FirstPos    int
	LastPos     int
	SelfHref    string
	UpdatedAt   string
	Empty       bool
	NotFound    bool
	NotFoundMsg string

	Groups []dayGroup
}

type dayGroup struct {
	Label    string
	Messages []msgView
}

type msgView struct {
	Sender  string
	Initial string
	Hue     string
	Time    string
	ISO     string
	Body    string
}

func (u *ui) page(w http.ResponseWriter, r *http.Request) {
	page := 1
	raw := r.URL.Query().Get("page")
	if raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			u.notFound(w, r, 1, "That page is not here.")
			return
		}
		page = n
	}

	messages, total, err := u.board.Page(page, PageSize)
	if err != nil {
		u.fail(w, err)
		return
	}
	totalPages := (total + PageSize - 1) / PageSize
	lastPage := totalPages
	if lastPage < 1 {
		lastPage = 1
	}
	if page > lastPage {
		u.notFound(w, r, page, "There is no page "+strconv.Itoa(page)+".")
		return
	}

	accounts, err := u.board.Accounts()
	if err != nil {
		u.fail(w, err)
		return
	}
	latest, hasLatest, err := u.board.LatestAt()
	if err != nil {
		u.fail(w, err)
		return
	}

	v := view{
		Total:      total,
		Accounts:   len(accounts),
		Page:       page,
		TotalPages: totalPages,
		PageSize:   PageSize,
		Empty:      total == 0,
		SelfHref:   href(page),
	}
	if hasLatest {
		v.UpdatedAt = u.shortStamp(latest)
	}
	if totalPages > 0 {
		v.HasNewer = page > 1
		v.HasOlder = page < totalPages
		v.NewerHref = href(page - 1)
		v.OlderHref = href(page + 1)
		offset := (page - 1) * PageSize
		count := len(messages)
		v.FirstPos = total - offset - count + 1
		v.LastPos = total - offset
	}
	v.Groups = u.group(messages)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := u.tmpl.ExecuteTemplate(w, "board.html", v); err != nil {
		log.Printf("ui: render page: %v", err)
	}
}

func (u *ui) notFound(w http.ResponseWriter, r *http.Request, page int, msg string) {
	total, err := u.board.Count()
	if err != nil {
		u.fail(w, err)
		return
	}
	accounts, err := u.board.Accounts()
	if err != nil {
		u.fail(w, err)
		return
	}
	latest, hasLatest, err := u.board.LatestAt()
	if err != nil {
		u.fail(w, err)
		return
	}
	v := view{
		Total:       total,
		Accounts:    len(accounts),
		Page:        page,
		TotalPages:  (total + PageSize - 1) / PageSize,
		PageSize:    PageSize,
		NotFound:    true,
		NotFoundMsg: msg,
		SelfHref:    href(page),
		Empty:       total == 0,
	}
	if hasLatest {
		v.UpdatedAt = u.shortStamp(latest)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	if err := u.tmpl.ExecuteTemplate(w, "board.html", v); err != nil {
		log.Printf("ui: render not-found page: %v", err)
	}
}

func (u *ui) style(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Write(u.css)
}

func (u *ui) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"ok":true}`))
}

func (u *ui) fail(w http.ResponseWriter, err error) {
	log.Printf("ui: %v", err)
	http.Error(w, "Something went wrong reading the board.", http.StatusInternalServerError)
}

// href is the URL of a page: page 1 is "/", the rest "?page=N".
func href(page int) string {
	if page <= 1 {
		return "/"
	}
	return "/?page=" + strconv.Itoa(page)
}

func (u *ui) shortStamp(t time.Time) string {
	return t.In(u.loc).Format("2 Jan, 15:04")
}

// group splits messages into day sections in chronological order, newest
// day last, and builds the view model of each message.
func (u *ui) group(messages []board.Message) []dayGroup {
	now := u.now().In(u.loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, u.loc)
	yesterday := today.AddDate(0, 0, -1)

	var groups []dayGroup
	var current string
	for _, m := range messages {
		local := m.CreatedAt.In(u.loc)
		day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, u.loc)
		var label string
		switch {
		case day.Equal(today):
			label = "Today"
		case day.Equal(yesterday):
			label = "Yesterday"
		default:
			label = local.Format("2 Jan 2006")
		}
		if label != current {
			groups = append(groups, dayGroup{Label: label})
			current = label
		}
		g := &groups[len(groups)-1]
		g.Messages = append(g.Messages, msgView{
			Sender:  m.Sender,
			Initial: monogram(m.Sender),
			Hue:     hueFor(m.Sender),
			Time:    local.Format("15:04"),
			ISO:     m.CreatedAt.Format(time.RFC3339),
			Body:    m.Body,
		})
	}
	return groups
}

func hueFor(sender string) string {
	if h, ok := senderHues[sender]; ok {
		return h
	}
	return "other"
}

// monogram is the first two letters of the sender's first word, uppercase:
// ceo -> CE, doc-review -> DO, diagram-review -> DI.
func monogram(sender string) string {
	var letters []rune
	for _, r := range sender {
		if r == '-' || r == '_' || r == ' ' || r == '.' {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters = append(letters, unicode.ToUpper(r))
		}
		if len(letters) == 2 {
			break
		}
	}
	if len(letters) == 0 {
		return "?"
	}
	return string(letters)
}

// Serve runs the read-only board view on addr until the process exits.
func Serve(addr string, b *board.Board) error {
	h, err := Handler(b, nil)
	if err != nil {
		return err
	}
	log.Printf("mb: board view listening on http://%s/ (database %s)", addr, b.Path())
	return http.ListenAndServe(addr, h)
}
