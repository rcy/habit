package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/auth/oauth"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/gorilla/sessions"
)

//go:embed templates/*.html
var templateFS embed.FS

var tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"perWeekOptions": func() []int { return []int{1, 2, 3, 4, 5, 6} },
}).ParseFS(templateFS, "templates/*.html"))

const cookieName = "habit"

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := flag.String("addr", ":"+port, "listen address (default from $PORT)")
	dbFile := flag.String("db", "data/habit.db", "sqlite file for OAuth sessions")
	flag.Parse()

	// BASE_URL is the public https URL (e.g. https://habit.rcy.sh). Without it we
	// run as an atproto "localhost" OAuth client, which only works on 127.0.0.1.
	baseURL := strings.TrimSuffix(os.Getenv("BASE_URL"), "/")
	scopes := []string{"atproto", "include:" + PermissionSetNSID}
	var config oauth.ClientConfig
	if baseURL == "" {
		baseURL = "http://127.0.0.1:" + strings.TrimPrefix(*addr, ":")
		config = oauth.NewLocalhostConfig(baseURL+"/oauth/callback", scopes)
		log.Printf("dev mode: open %s (not localhost, or the cookie won't stick)", baseURL)
	} else {
		config = oauth.NewPublicConfig(baseURL+"/oauth/client-metadata.json", baseURL+"/oauth/callback", scopes)
	}
	config.UserAgent = "habit (+" + baseURL + ")"

	store, err := newSQLiteAuthStore(*dbFile)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		secret, err = loadOrCreateSecret(filepath.Join(filepath.Dir(*dbFile), "session-secret"))
		if err != nil {
			log.Fatal(err)
		}
	}
	cookies := sessions.NewCookieStore([]byte(secret))
	cookies.Options = &sessions.Options{
		Path:     "/",
		MaxAge:   90 * 24 * 3600,
		HttpOnly: true,
		Secure:   strings.HasPrefix(baseURL, "https://"),
		SameSite: http.SameSiteLaxMode,
	}

	s := &server{oauth: oauth.NewClientApp(&config, store), cookies: cookies, baseURL: baseURL}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /progress", s.progress)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /oauth/client-metadata.json", s.clientMetadata)
	mux.HandleFunc("GET /oauth/callback", s.callback)
	mux.HandleFunc("POST /habits", s.createHabit)
	mux.HandleFunc("GET /habits/{rkey}/edit", s.editHabit)
	mux.HandleFunc("POST /habits/{rkey}", s.updateHabit)
	mux.HandleFunc("POST /habits/{rkey}/complete", s.completeHabit)
	mux.HandleFunc("POST /habits/{rkey}/uncomplete", s.uncompleteHabit)

	log.Printf("listening on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, s.devHostRedirect(mux)))
}

// loadOrCreateSecret keeps the cookie signing key in a file next to the
// database, so restarts (e.g. during development) don't log everyone out.
func loadOrCreateSecret(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	secret := rand.Text()
	if err := os.WriteFile(path, []byte(secret+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("save session secret: %w", err)
	}
	log.Printf("SESSION_SECRET not set; generated one in %s", path)
	return secret, nil
}

type server struct {
	oauth   *oauth.ClientApp
	cookies *sessions.CookieStore
	baseURL string
}

// devHostRedirect sends localhost:PORT to 127.0.0.1:PORT in dev mode, so the
// session cookie and the OAuth callback are on the same host.
func (s *server) devHostRedirect(next http.Handler) http.Handler {
	want, _ := url.Parse(s.baseURL)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(want.Host, "127.0.0.1") && r.Host != want.Host && strings.HasPrefix(r.Host, "localhost") {
			http.Redirect(w, r, s.baseURL+r.URL.RequestURI(), http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// --- auth ---

func (s *server) clientMetadata(w http.ResponseWriter, r *http.Request) {
	doc := s.oauth.Config.ClientMetadata()
	name := "Habit"
	doc.ClientName = &name
	doc.ClientURI = &s.baseURL
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(doc)
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	handle := strings.TrimPrefix(strings.TrimSpace(r.FormValue("handle")), "@")
	redirectURL, err := s.oauth.StartAuthFlow(r.Context(), handle)
	if err != nil {
		log.Printf("login %q: %v", handle, err)
		s.render(w, "login.html", map[string]any{"Handle": handle, "Error": "Couldn't start login for that handle. Check the spelling and try again."})
		return
	}
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func (s *server) callback(w http.ResponseWriter, r *http.Request) {
	sess, err := s.oauth.ProcessCallback(r.Context(), r.URL.Query())
	if err != nil {
		log.Printf("oauth callback: %v", err)
		s.render(w, "login.html", map[string]any{"Error": "Login failed or was cancelled."})
		return
	}
	handle := sess.AccountDID.String()
	if ident, err := s.oauth.Dir.LookupDID(r.Context(), sess.AccountDID); err == nil && ident.Handle != syntax.HandleInvalid {
		handle = ident.Handle.String()
	}
	c, _ := s.cookies.Get(r, cookieName)
	c.Values["did"] = sess.AccountDID.String()
	c.Values["sid"] = sess.SessionID
	c.Values["handle"] = handle
	if err := c.Save(r, w); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	c, _ := s.cookies.Get(r, cookieName)
	if did, sid, ok := cookieSession(c); ok {
		if err := s.oauth.Logout(r.Context(), did, sid); err != nil {
			log.Printf("logout: %v", err)
		}
	}
	c.Options.MaxAge = -1
	c.Save(r, w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func cookieSession(c *sessions.Session) (syntax.DID, string, bool) {
	didStr, _ := c.Values["did"].(string)
	sid, _ := c.Values["sid"].(string)
	did, err := syntax.ParseDID(didStr)
	return did, sid, err == nil && sid != ""
}

// repo returns the logged-in user's PDS repo and handle, or nil if not logged in.
func (s *server) repo(w http.ResponseWriter, r *http.Request) (*Repo, string) {
	c, _ := s.cookies.Get(r, cookieName)
	did, sid, ok := cookieSession(c)
	if !ok {
		return nil, ""
	}
	sess, err := s.oauth.ResumeSession(r.Context(), did, sid)
	if err != nil {
		log.Printf("resume session %s: %v", did, err)
		c.Options.MaxAge = -1
		c.Save(r, w)
		return nil, ""
	}
	handle, _ := c.Values["handle"].(string)
	return &Repo{c: sess.APIClient(), did: did}, handle
}

// --- habits ---

// userLocation is the browser's timezone (set by JS in a cookie), else the server's.
func userLocation(r *http.Request) *time.Location {
	if c, err := r.Cookie("tz"); err == nil {
		if name, err := url.QueryUnescape(c.Value); err == nil {
			if loc, err := time.LoadLocation(name); err == nil {
				return loc
			}
		}
	}
	return time.Local
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func dayLabel(day, today time.Time) string {
	switch {
	case day.Equal(today):
		return "Today"
	case day.Equal(today.AddDate(0, 0, -1)):
		return "Yesterday"
	}
	return day.Format("Monday, January 2")
}

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	repo, handle := s.repo(w, r)
	if repo == nil {
		s.render(w, "login.html", nil)
		return
	}

	today := startOfDay(time.Now().In(userLocation(r)))
	day, err := parseDate(r.FormValue("date"), today.Location())
	if err != nil {
		day = today
	}
	date := day.Format(DateFormat)

	habits, err := repo.HabitsOn(r.Context(), date, weekOf(day, today))
	if err != nil {
		log.Printf("load habits for %s: %v", repo.did, err)
		http.Error(w, "Couldn't load your habits from your PDS. Try reloading, or log out and back in.", http.StatusBadGateway)
		return
	}

	weekLabel := "this week"
	if week := weekOf(day, today); week[0] != weekOf(today, today)[0] {
		weekLabel = "that week"
	}

	s.render(w, "index.html", map[string]any{
		"Handle":    handle,
		"WeekLabel": weekLabel,
		"Habits":    habits,
		"Date":      date,
		"Label":     dayLabel(day, today),
		"Sub":       day.Format("Mon Jan 2, 2006"),
		"Prev":      day.AddDate(0, 0, -1).Format(DateFormat),
		"Next":      day.AddDate(0, 0, 1).Format(DateFormat),
		"IsToday":   day.Equal(today),
	})
}

func (s *server) progress(w http.ResponseWriter, r *http.Request) {
	repo, handle := s.repo(w, r)
	if repo == nil {
		s.render(w, "login.html", nil)
		return
	}

	loc := userLocation(r)
	today := startOfDay(time.Now().In(loc))
	habits, err := repo.Habits(r.Context())
	if err != nil {
		log.Printf("load habits for %s: %v", repo.did, err)
		http.Error(w, "Couldn't load your habits from your PDS. Try reloading, or log out and back in.", http.StatusBadGateway)
		return
	}
	completions, err := repo.Completions(r.Context())
	if err != nil {
		log.Printf("load completions for %s: %v", repo.did, err)
		http.Error(w, "Couldn't load your completions from your PDS. Try reloading, or log out and back in.", http.StatusBadGateway)
		return
	}

	views := make([]HabitProgress, 0, len(habits))
	goals := false
	for _, h := range habits {
		done := completions[h.RKey]
		v := HabitProgress{
			Habit:   h,
			Columns: calendarColumns(today, CalendarWeeks, done, createdDay(h.CreatedAt, loc), h.PerWeek),
			Streak:  streak(done, today),
		}
		if h.PerWeek > 0 {
			goals = true
		}
		for _, col := range v.Columns {
			for _, day := range col.Days {
				if day.Done {
					v.Total++
				}
			}
		}
		views = append(views, v)
	}

	s.render(w, "progress.html", map[string]any{
		"Handle":   handle,
		"Habits":   views,
		"Weeks":    CalendarWeeks,
		"HasGoals": goals,
	})
}

func (s *server) createHabit(w http.ResponseWriter, r *http.Request) {
	repo, _ := s.repo(w, r)
	if repo == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	name, perWeek, err := habitForm(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := repo.CreateHabit(r.Context(), name, perWeek); err != nil {
		pdsError(w, "create the habit", err)
		return
	}
	redirectToDay(w, r)
}

// habitForm reads the name and goal fields shared by the add and edit forms.
func habitForm(r *http.Request) (name string, perWeek int, err error) {
	name = strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		return "", 0, errors.New("name is required")
	}
	if v := r.FormValue("per_week"); v != "" {
		perWeek, err = strconv.Atoi(v)
		if err != nil || perWeek < 0 || perWeek > 7 {
			return "", 0, fmt.Errorf("invalid goal %q", v)
		}
	}
	return name, perWeek, nil
}

func (s *server) editHabit(w http.ResponseWriter, r *http.Request) {
	repo, _ := s.repo(w, r)
	if repo == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	rkey, err := syntax.ParseRecordKey(r.PathValue("rkey"))
	if err != nil {
		http.Error(w, "bad habit id", http.StatusBadRequest)
		return
	}
	habit, err := repo.Habit(r.Context(), rkey.String())
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		pdsError(w, "load the habit", err)
		return
	}
	s.render(w, "edit.html", map[string]any{"Habit": habit, "Date": r.FormValue("date")})
}

func (s *server) updateHabit(w http.ResponseWriter, r *http.Request) {
	repo, _ := s.repo(w, r)
	if repo == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	rkey, err := syntax.ParseRecordKey(r.PathValue("rkey"))
	if err != nil {
		http.Error(w, "bad habit id", http.StatusBadRequest)
		return
	}
	name, perWeek, err := habitForm(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	err = repo.UpdateHabit(r.Context(), rkey.String(), name, perWeek)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		pdsError(w, "save the habit", err)
		return
	}
	redirectToDay(w, r)
}

func (s *server) completeHabit(w http.ResponseWriter, r *http.Request) {
	s.setDone(w, r, (*Repo).Complete)
}

func (s *server) uncompleteHabit(w http.ResponseWriter, r *http.Request) {
	s.setDone(w, r, (*Repo).Uncomplete)
}

func (s *server) setDone(w http.ResponseWriter, r *http.Request, op func(*Repo, context.Context, string, string) error) {
	repo, _ := s.repo(w, r)
	if repo == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	rkey, err := syntax.ParseRecordKey(r.PathValue("rkey"))
	if err != nil {
		http.Error(w, "bad habit id", http.StatusBadRequest)
		return
	}
	date := r.FormValue("date")
	if _, err := parseDate(date, userLocation(r)); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := op(repo, r.Context(), rkey.String(), date); err != nil {
		pdsError(w, "save that", err)
		return
	}
	redirectToDay(w, r)
}

func pdsError(w http.ResponseWriter, what string, err error) {
	log.Printf("%s: %v", what, err)
	http.Error(w, fmt.Sprintf("Couldn't %s on your PDS. If this keeps happening, log out and back in.", what), http.StatusBadGateway)
}

func redirectToDay(w http.ResponseWriter, r *http.Request) {
	target := "/"
	if d := r.FormValue("date"); d != "" {
		target += "?" + url.Values{"date": {d}}.Encode()
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *server) render(w http.ResponseWriter, name string, data any) {
	if err := tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Print(err)
	}
}
