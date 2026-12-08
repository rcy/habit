package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/syntax"
)

// Record collections (see lexicons/). All data lives in the user's own PDS repo.
const (
	HabitNSID      = "sh.rcy.habit.habit"
	CompletionNSID = "sh.rcy.habit.completion"

	// PermissionSetNSID bundles access to every sh.rcy.habit.* collection the
	// app uses. To add a collection, add it to lexicons/sh/rcy/habit/authFull.json
	// and republish (go run ./cmd/lexicons publish); users don't need to log in again.
	PermissionSetNSID = "sh.rcy.habit.authFull"
)

// DateFormat is how a completion's day is recorded (in the user's local time).
const DateFormat = "2006-01-02"

// GoalPeriodWeek is the only goal period the app understands so far.
const GoalPeriodWeek = "week"

type HabitRecord struct {
	Type      string `json:"$type"`
	Name      string `json:"name"`
	Goal      *Goal  `json:"goal,omitempty"`
	CreatedAt string `json:"createdAt"`
}

type Goal struct {
	Count  int    `json:"count"`
	Period string `json:"period"`
}

type CompletionRecord struct {
	Type      string `json:"$type"`
	Habit     string `json:"habit"` // at-uri of the habit record
	Date      string `json:"date"`  // YYYY-MM-DD
	CreatedAt string `json:"createdAt"`
}

// Habit is a habit record plus its completions around a particular day.
type Habit struct {
	RKey      string
	Name      string
	CreatedAt string
	PerWeek   int  // weekly target; 0 means a daily habit
	Done      bool // completed on the day being viewed
	WeekCount int  // completions in that day's week (weekly habits only)
}

func (h Habit) GoalMet() bool { return h.PerWeek > 0 && h.WeekCount >= h.PerWeek }

func habitFromRecord(rkey string, rec HabitRecord) Habit {
	h := Habit{RKey: rkey, Name: rec.Name, CreatedAt: rec.CreatedAt}
	// Goals with a period we don't understand (written by another app, or a
	// newer version of this one) fall back to daily rather than being dropped.
	if g := rec.Goal; g != nil && g.Period == GoalPeriodWeek && g.Count > 0 {
		h.PerWeek = g.Count
	}
	return h
}

func goalValue(perWeek int) *Goal {
	if perWeek <= 0 {
		return nil
	}
	return &Goal{Count: perWeek, Period: GoalPeriodWeek}
}

// Repo wraps an authenticated client for one user's PDS repo.
type Repo struct {
	c   *atclient.APIClient
	did syntax.DID
}

func completionRKey(habitRKey, date string) string { return habitRKey + "-" + date }

func (r *Repo) habitURI(rkey string) string {
	return fmt.Sprintf("at://%s/%s/%s", r.did, HabitNSID, rkey)
}

func now() string { return syntax.DatetimeNow().String() }

func (r *Repo) CreateHabit(ctx context.Context, name string, perWeek int) error {
	return r.c.Post(ctx, "com.atproto.repo.createRecord", map[string]any{
		"repo":       r.did.String(),
		"collection": HabitNSID,
		"record":     HabitRecord{Type: HabitNSID, Name: name, Goal: goalValue(perWeek), CreatedAt: now()},
	}, nil)
}

// ErrNotFound is returned when a record doesn't exist.
var ErrNotFound = errors.New("not found")

type getRecordOutput struct {
	CID   string          `json:"cid"`
	Value json.RawMessage `json:"value"`
}

func (r *Repo) getHabit(ctx context.Context, rkey string) (getRecordOutput, error) {
	var out getRecordOutput
	err := r.c.Get(ctx, "com.atproto.repo.getRecord", map[string]any{
		"repo": r.did.String(), "collection": HabitNSID, "rkey": rkey,
	}, &out)
	if isNotFound(err) {
		return out, ErrNotFound
	}
	return out, err
}

// Habit fetches one habit record.
func (r *Repo) Habit(ctx context.Context, rkey string) (Habit, error) {
	out, err := r.getHabit(ctx, rkey)
	if err != nil {
		return Habit{}, err
	}
	var rec HabitRecord
	if err := json.Unmarshal(out.Value, &rec); err != nil {
		return Habit{}, fmt.Errorf("decode habit %s: %w", rkey, err)
	}
	return habitFromRecord(rkey, rec), nil
}

// UpdateHabit changes a habit's name and goal. It edits the stored record as a
// generic map so fields written by other apps survive, and uses swapRecord so a
// concurrent change elsewhere isn't silently overwritten.
func (r *Repo) UpdateHabit(ctx context.Context, rkey, name string, perWeek int) error {
	out, err := r.getHabit(ctx, rkey)
	if err != nil {
		return err
	}
	var rec map[string]any
	if err := json.Unmarshal(out.Value, &rec); err != nil {
		return fmt.Errorf("decode habit %s: %w", rkey, err)
	}
	rec["name"] = name
	if g := goalValue(perWeek); g != nil {
		rec["goal"] = g
	} else {
		delete(rec, "goal")
	}
	return r.c.Post(ctx, "com.atproto.repo.putRecord", map[string]any{
		"repo":       r.did.String(),
		"collection": HabitNSID,
		"rkey":       rkey,
		"record":     rec,
		"swapRecord": out.CID,
	}, nil)
}

// Complete marks a habit done on date. It's idempotent: the record key is
// derived from (habit, date), so repeating it just overwrites the same record.
func (r *Repo) Complete(ctx context.Context, habitRKey, date string) error {
	return r.c.Post(ctx, "com.atproto.repo.putRecord", map[string]any{
		"repo":       r.did.String(),
		"collection": CompletionNSID,
		"rkey":       completionRKey(habitRKey, date),
		"record":     CompletionRecord{Type: CompletionNSID, Habit: r.habitURI(habitRKey), Date: date, CreatedAt: now()},
	}, nil)
}

// Uncomplete removes the completion record; deleting a missing record is a no-op.
func (r *Repo) Uncomplete(ctx context.Context, habitRKey, date string) error {
	return r.c.Post(ctx, "com.atproto.repo.deleteRecord", map[string]any{
		"repo":       r.did.String(),
		"collection": CompletionNSID,
		"rkey":       completionRKey(habitRKey, date),
	}, nil)
}

type listRecordsOutput struct {
	Cursor  string `json:"cursor"`
	Records []struct {
		URI   string      `json:"uri"`
		Value HabitRecord `json:"value"`
	} `json:"records"`
}

// Habits lists the user's habits (oldest first) without looking at completions.
func (r *Repo) Habits(ctx context.Context) ([]Habit, error) {
	var habits []Habit
	cursor := ""
	for {
		params := map[string]any{"repo": r.did.String(), "collection": HabitNSID, "limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var out listRecordsOutput
		if err := r.c.Get(ctx, "com.atproto.repo.listRecords", params, &out); err != nil {
			return nil, fmt.Errorf("listRecords: %w", err)
		}
		for _, rec := range out.Records {
			uri, err := syntax.ParseATURI(rec.URI)
			if err != nil || rec.Value.Name == "" {
				continue // skip malformed records; anything can be written to a repo
			}
			habits = append(habits, habitFromRecord(uri.RecordKey().String(), rec.Value))
		}
		if out.Cursor == "" || len(out.Records) == 0 {
			break
		}
		cursor = out.Cursor
	}
	sort.Slice(habits, func(i, j int) bool { return habits[i].CreatedAt < habits[j].CreatedAt })
	return habits, nil
}

// HabitsOn lists the user's habits (oldest first) with whether each was done
// on date. For weekly habits it also counts completions on the days in week
// (which should include date).
func (r *Repo) HabitsOn(ctx context.Context, date string, week []string) ([]Habit, error) {
	habits, err := r.Habits(ctx)
	if err != nil {
		return nil, err
	}

	// Completion record keys are deterministic, so look each day up directly:
	// one lookup per daily habit, one per day of the week for weekly habits.
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
		sem  = make(chan struct{}, 16) // be polite to the PDS
	)
	for i := range habits {
		h := &habits[i]
		days := []string{date}
		if h.PerWeek > 0 {
			days = week
		}
		for _, d := range days {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				done, err := r.exists(ctx, CompletionNSID, completionRKey(h.RKey, d))
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err != nil:
					errs = append(errs, err)
				case done:
					h.WeekCount++
					if d == date {
						h.Done = true
					}
				}
			}()
		}
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return habits, nil
}

func (r *Repo) exists(ctx context.Context, collection, rkey string) (bool, error) {
	err := r.c.Get(ctx, "com.atproto.repo.getRecord", map[string]any{
		"repo": r.did.String(), "collection": collection, "rkey": rkey,
	}, nil)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("getRecord %s: %w", rkey, err)
	}
	return true, nil
}

func isNotFound(err error) bool {
	var apiErr *atclient.APIError
	return errors.As(err, &apiErr) && apiErr.Name == "RecordNotFound"
}

type listCompletionsOutput struct {
	Cursor  string `json:"cursor"`
	Records []struct {
		URI   string           `json:"uri"`
		Value CompletionRecord `json:"value"`
	} `json:"records"`
}

// Completions maps each habit's record key to the set of days it was completed
// on. Reading a year of days one record at a time would be hundreds of calls,
// so list the collection instead and let the caller pick the days it cares
// about.
func (r *Repo) Completions(ctx context.Context) (map[string]map[string]bool, error) {
	out := map[string]map[string]bool{}
	cursor := ""
	for {
		params := map[string]any{"repo": r.did.String(), "collection": CompletionNSID, "limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page listCompletionsOutput
		if err := r.c.Get(ctx, "com.atproto.repo.listRecords", params, &page); err != nil {
			return nil, fmt.Errorf("listRecords %s: %w", CompletionNSID, err)
		}
		for _, rec := range page.Records {
			uri, err := syntax.ParseATURI(rec.URI)
			if err != nil {
				continue
			}
			habitRKey, date, ok := completionKey(uri.RecordKey().String(), rec.Value)
			if !ok {
				continue
			}
			if out[habitRKey] == nil {
				out[habitRKey] = map[string]bool{}
			}
			out[habitRKey][date] = true
		}
		if page.Cursor == "" || len(page.Records) == 0 {
			break
		}
		cursor = page.Cursor
	}
	return out, nil
}

// completionKey works out which habit and day a completion record is for. It
// prefers the record's own fields and falls back to the deterministic
// <habit>-<date> record key this app writes.
func completionKey(rkey string, rec CompletionRecord) (habitRKey, date string, ok bool) {
	if _, err := time.Parse(DateFormat, rec.Date); err == nil {
		date = rec.Date
	}
	if u, err := syntax.ParseATURI(rec.Habit); err == nil && u.Collection().String() == HabitNSID {
		habitRKey = u.RecordKey().String()
	}
	if (habitRKey == "" || date == "") && len(rkey) > 11 && rkey[len(rkey)-11] == '-' {
		if _, err := time.Parse(DateFormat, rkey[len(rkey)-10:]); err == nil {
			if date == "" {
				date = rkey[len(rkey)-10:]
			}
			if habitRKey == "" {
				habitRKey = rkey[:len(rkey)-11]
			}
		}
	}
	return habitRKey, date, habitRKey != "" && date != ""
}

// weekOf returns the dates (YYYY-MM-DD) from the Monday of day's week through
// Sunday, stopping at today since future days can't have completions.
func weekOf(day, today time.Time) []string {
	monday := day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	var out []string
	for d := monday; d.Before(monday.AddDate(0, 0, 7)) && !d.After(today); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format(DateFormat))
	}
	return out
}

// parseDate validates a YYYY-MM-DD string in loc and rejects future days.
func parseDate(s string, loc *time.Location) (time.Time, error) {
	day, err := time.ParseInLocation(DateFormat, s, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q", s)
	}
	if day.After(time.Now().In(loc)) {
		return time.Time{}, errors.New("cannot change a future day")
	}
	return day, nil
}
