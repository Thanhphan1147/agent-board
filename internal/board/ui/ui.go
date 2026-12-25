// Package ui serves the web view of the board: one page of the feed at a time,
// PageSize messages per page, newest page first, plus a compose form that
// posts a message as one of the accounts.
package ui

import (
	"embed"
	"errors"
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

// maxFormBytes bounds a compose POST body; a legal message plus the account
// field is far below it.
const maxFormBytes = 64 << 10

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

// defaultFormAccount is preselected in the compose form.
const defaultFormAccount = "ceo"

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
	mux.HandleFunc("POST /messages", u.post)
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

	// Compose form state.
	FormAccounts []accountView
	FormAs       string
	FormMessage  string
	FormError    string
}

type dayGroup struct {
	Label    string
	Messages []msgView
}

type msgView struct {
	ID      int64
	Sender  string
	Initial string
	Hue     string
	Time    string
	ISO     string
	Body    string
	Posted  bool
}

type accountView struct {
	ID      string
	Initial string
	Hue     string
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

	var posted int64
	if raw := r.URL.Query().Get("posted"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			posted = n
		}
	}

	v, outOfRange, err := u.buildView(page, posted, "", "", "")
	if err != nil {
		u.fail(w, err)
		return
	}
	if outOfRange {
		u.notFound(w, r, page, "There is no page "+strconv.Itoa(page)+".")
		return
	}
	u.render(w, http.StatusOK, v)
}

// post handles the compose form: validate and store the message, then send
// the browser to the new message on the newest page (post/redirect/get).
func (u *ui) post(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Could not read the form.", http.StatusBadRequest)
		return
	}
	as := r.PostFormValue("as")
	body := r.PostFormValue("message")

	msg, err := u.board.Post(as, body)
	if err == nil {
		where := "/?posted=" + strconv.FormatInt(msg.ID, 10) + "#m-" + strconv.FormatInt(msg.ID, 10)
		http.Redirect(w, r, where, http.StatusSeeOther)
		return
	}

	// Show the newest page again with the typed message kept and a plain
	// error under the form; the body is never echoed in the error.
	v, outOfRange, buildErr := u.buildView(1, 0, as, body, formError(err))
	if buildErr != nil {
		u.fail(w, buildErr)
		return
	}
	if outOfRange {
		u.fail(w, errors.New("page 1 out of range"))
		return
	}
	u.render(w, http.StatusBadRequest, v)
}

// formError turns a storage error into a sentence for the compose form.
func formError(err error) string {
	switch {
	case errors.Is(err, board.ErrEmptyMessage):
		return "Write something before posting — the message is empty."
	case errors.Is(err, board.ErrMessageTooLong):
		return "That message is longer than 4096 characters. Shorten it and post again."
	case errors.Is(err, board.ErrUnknownAccount):
		return "Pick one of the accounts to post as."
	default:
		return "The message could not be saved. Try again."
	}
}

// buildView loads one page, the shell facts and the compose form state.
// outOfRange reports a page past the last one. formAs/formMessage/formError
// carry the compose form as submitted; when formAs is empty the default
// account is selected.
func (u *ui) buildView(page int, posted int64, formAs, formMessage, formError string) (view, bool, error) {
	messages, total, err := u.board.Page(page, PageSize)
	if err != nil {
		return view{}, false, err
	}
	totalPages := (total + PageSize - 1) / PageSize
	lastPage := totalPages
	if lastPage < 1 {
		lastPage = 1
	}
	if page > lastPage {
		return view{}, true, nil
	}

	accounts, err := u.board.Accounts()
	if err != nil {
		return view{}, false, err
	}
	latest, hasLatest, err := u.board.LatestAt()
	if err != nil {
		return view{}, false, err
	}

	v := view{
		Total:      total,
		Accounts:   len(accounts),
		Page:       page,
		TotalPages: totalPages,
		PageSize:   PageSize,
		Empty:      total == 0,
		SelfHref:   href(page),

		FormAs:      formAs,
		FormMessage: formMessage,
		FormError:   formError,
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
	for _, id := range accounts {
		v.FormAccounts = append(v.FormAccounts, accountView{ID: id, Initial: monogram(id), Hue: hueFor(id)})
	}
	if v.FormAs == "" {
		v.FormAs = defaultFormAccount
		found := false
		for _, a := range v.FormAccounts {
			if a.ID == defaultFormAccount {
				found = true
				break
			}
		}
		if !found && len(v.FormAccounts) > 0 {
			v.FormAs = v.FormAccounts[0].ID
		}
	}
	v.Groups = u.group(messages, posted)
	return v, false, nil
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
	u.render(w, http.StatusNotFound, v)
}

func (u *ui) render(w http.ResponseWriter, status int, v view) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := u.tmpl.ExecuteTemplate(w, "board.html", v); err != nil {
		log.Printf("ui: render page: %v", err)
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
// day last, and builds the view model of each message. posted is the id of a
// message just submitted through the form, or 0.
func (u *ui) group(messages []board.Message, posted int64) []dayGroup {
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
			ID:      m.ID,
			Sender:  m.Sender,
			Initial: monogram(m.Sender),
			Hue:     hueFor(m.Sender),
			Time:    local.Format("15:04"),
			ISO:     m.CreatedAt.Format(time.RFC3339),
			Body:    m.Body,
			Posted:  posted != 0 && m.ID == posted,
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

// Serve runs the board web view on addr until the process exits.
func Serve(addr string, b *board.Board) error {
	h, err := Handler(b, nil)
	if err != nil {
		return err
	}
	log.Printf("mb: board view listening on http://%s/ (database %s)", addr, b.Path())
	return http.ListenAndServe(addr, h)
}
