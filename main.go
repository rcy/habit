package main

import (
	"embed"
	"errors"
	"flag"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/rcy/evoke"
)

//go:embed templates/*.html
var templateFS embed.FS

var tmpl = template.Must(template.ParseFS(templateFS, "templates/*.html"))

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := flag.String("addr", ":"+port, "listen address (default from $PORT)")
	dbFile := flag.String("db", "data/events.db", "sqlite event store file")
	flag.Parse()

	store, err := evoke.NewFileStore(*dbFile)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	registerEvents(store)

	// Events flow: store -> bus -> projection
	proj := NewProjection()
	bus := evoke.NewEventBus()
	bus.Subscribe(HabitCreated{}, proj)
	bus.Subscribe(HabitCompleted{}, proj)
	bus.Subscribe(HabitUncompleted{}, proj)
	store.RegisterPublisher(bus)

	// Rebuild the read model from the full event log.
	if err := store.ReplayFrom(0, bus.Publish); err != nil {
		log.Fatal(err)
	}

	cmds := evoke.NewCommandBus()
	habits := evoke.NewAggregateHandler(store, NewHabit)
	cmds.RegisterHandler(CreateHabit{}, habits)
	cmds.RegisterHandler(CompleteHabit{}, habits)
	cmds.RegisterHandler(UncompleteHabit{}, habits)

	s := &server{cmds: cmds, proj: proj}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("POST /habits", s.createHabit)
	mux.HandleFunc("POST /habits/{id}/complete", s.completeHabit)
	mux.HandleFunc("POST /habits/{id}/uncomplete", s.uncompleteHabit)

	log.Printf("listening on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

type server struct {
	cmds evoke.CommandSender
	proj *Projection
}

type habitButton struct {
	ID   uuid.UUID
	Name string
	Done bool
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// selectedDay returns the day from ?date=YYYY-MM-DD, defaulting to (and capped at) today.
func selectedDay(r *http.Request, now time.Time) time.Time {
	today := startOfDay(now)
	day, err := time.ParseInLocation(DateFormat, r.FormValue("date"), now.Location())
	if err != nil || day.After(today) {
		return today
	}
	return day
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
	now := time.Now()
	today := startOfDay(now)
	day := selectedDay(r, now)
	date := day.Format(DateFormat)

	var habits []habitButton
	for _, h := range s.proj.Habits() {
		habits = append(habits, habitButton{ID: h.ID, Name: h.Name, Done: h.Done[date]})
	}

	data := map[string]any{
		"Habits":  habits,
		"Date":    date,
		"Label":   dayLabel(day, today),
		"Sub":     day.Format("Mon Jan 2, 2006"),
		"Prev":    day.AddDate(0, 0, -1).Format(DateFormat),
		"Next":    day.AddDate(0, 0, 1).Format(DateFormat),
		"IsToday": day.Equal(today),
	}
	if err := tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		log.Print(err)
	}
}

func redirectToDay(w http.ResponseWriter, r *http.Request) {
	target := "/"
	if d := r.FormValue("date"); d != "" {
		target += "?" + url.Values{"date": {d}}.Encode()
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *server) createHabit(w http.ResponseWriter, r *http.Request) {
	err := s.cmds.Send(CreateHabit{HabitID: uuid.New(), Name: r.FormValue("name")})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectToDay(w, r)
}

func (s *server) completeHabit(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	err = s.cmds.Send(CompleteHabit{HabitID: id, Date: r.FormValue("date"), At: time.Now()})
	if err != nil && !errors.Is(err, ErrAlreadyComplete) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectToDay(w, r)
}

func (s *server) uncompleteHabit(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	err = s.cmds.Send(UncompleteHabit{HabitID: id, Date: r.FormValue("date"), At: time.Now()})
	if err != nil && !errors.Is(err, ErrNotComplete) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectToDay(w, r)
}
