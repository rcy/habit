package main

import (
	"context"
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

type HabitRecord struct {
	Type      string `json:"$type"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
}

type CompletionRecord struct {
	Type      string `json:"$type"`
	Habit     string `json:"habit"` // at-uri of the habit record
	Date      string `json:"date"`  // YYYY-MM-DD
	CreatedAt string `json:"createdAt"`
}

// Habit is a habit record plus whether it was completed on a particular day.
type Habit struct {
	RKey      string
	Name      string
	CreatedAt string
	Done      bool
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

func (r *Repo) CreateHabit(ctx context.Context, name string) error {
	return r.c.Post(ctx, "com.atproto.repo.createRecord", map[string]any{
		"repo":       r.did.String(),
		"collection": HabitNSID,
		"record":     HabitRecord{Type: HabitNSID, Name: name, CreatedAt: now()},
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

// HabitsOn lists the user's habits (oldest first) and whether each was done on date.
func (r *Repo) HabitsOn(ctx context.Context, date string) ([]Habit, error) {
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
			habits = append(habits, Habit{RKey: uri.RecordKey().String(), Name: rec.Value.Name, CreatedAt: rec.Value.CreatedAt})
		}
		if out.Cursor == "" || len(out.Records) == 0 {
			break
		}
		cursor = out.Cursor
	}
	sort.Slice(habits, func(i, j int) bool { return habits[i].CreatedAt < habits[j].CreatedAt })

	// Completion record keys are deterministic, so look each one up directly.
	var wg sync.WaitGroup
	errs := make([]error, len(habits))
	for i := range habits {
		wg.Add(1)
		go func(h *Habit, errp *error) {
			defer wg.Done()
			h.Done, *errp = r.exists(ctx, CompletionNSID, completionRKey(h.RKey, date))
		}(&habits[i], &errs[i])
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
	var apiErr *atclient.APIError
	if errors.As(err, &apiErr) && apiErr.Name == "RecordNotFound" {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("getRecord %s: %w", rkey, err)
	}
	return true, nil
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
