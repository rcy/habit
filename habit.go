package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rcy/evoke"
)

// DateFormat is how a completion's day is recorded (in local time).
const DateFormat = "2006-01-02"

// --- Commands ---

type CreateHabit struct {
	HabitID uuid.UUID
	Name    string
}

func (c CreateHabit) AggregateID() uuid.UUID { return c.HabitID }

type CompleteHabit struct {
	HabitID uuid.UUID
	Date    string    // YYYY-MM-DD, the day the habit was done
	At      time.Time // when the completion was logged
}

func (c CompleteHabit) AggregateID() uuid.UUID { return c.HabitID }

type UncompleteHabit struct {
	HabitID uuid.UUID
	Date    string    // YYYY-MM-DD, the day to un-mark
	At      time.Time // when the undo was logged
}

func (c UncompleteHabit) AggregateID() uuid.UUID { return c.HabitID }

// --- Events ---

type HabitCreated struct {
	HabitID   uuid.UUID
	Name      string
	CreatedAt time.Time
}

type HabitCompleted struct {
	HabitID     uuid.UUID
	Date        string    // YYYY-MM-DD, the day the habit counts for
	CompletedAt time.Time // when it was logged (may be later than Date)
}

type HabitUncompleted struct {
	HabitID       uuid.UUID
	Date          string    // YYYY-MM-DD, the day no longer counted
	UncompletedAt time.Time // when the undo was logged
}

func registerEvents(r evoke.EventRegisterer) {
	evoke.RegisterEvent(r, &HabitCreated{})
	evoke.RegisterEvent(r, &HabitCompleted{})
	evoke.RegisterEvent(r, &HabitUncompleted{})
}

// --- Aggregate ---

var (
	ErrHabitExists     = errors.New("habit already exists")
	ErrHabitNotFound   = errors.New("habit not found")
	ErrAlreadyComplete = errors.New("habit already completed for that day")
	ErrNotComplete     = errors.New("habit not completed for that day")
)

type Habit struct {
	id        uuid.UUID
	created   bool
	completed map[string]bool
}

func NewHabit(id uuid.UUID) evoke.Aggregate {
	return &Habit{id: id, completed: map[string]bool{}}
}

func (h *Habit) HandleCommand(cmd evoke.Command) ([]evoke.Event, error) {
	switch c := cmd.(type) {
	case CreateHabit:
		if h.created {
			return nil, ErrHabitExists
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			return nil, errors.New("name is required")
		}
		return []evoke.Event{HabitCreated{HabitID: c.HabitID, Name: name, CreatedAt: time.Now()}}, nil

	case CompleteHabit:
		if !h.created {
			return nil, ErrHabitNotFound
		}
		day, err := time.ParseInLocation(DateFormat, c.Date, c.At.Location())
		if err != nil {
			return nil, fmt.Errorf("invalid date %q", c.Date)
		}
		if day.After(c.At) {
			return nil, errors.New("cannot complete a habit in the future")
		}
		if h.completed[c.Date] {
			return nil, ErrAlreadyComplete
		}
		return []evoke.Event{HabitCompleted{HabitID: c.HabitID, Date: c.Date, CompletedAt: c.At}}, nil

	case UncompleteHabit:
		if !h.created {
			return nil, ErrHabitNotFound
		}
		if !h.completed[c.Date] {
			return nil, ErrNotComplete
		}
		return []evoke.Event{HabitUncompleted{HabitID: c.HabitID, Date: c.Date, UncompletedAt: c.At}}, nil
	}
	return nil, fmt.Errorf("unknown command %T", cmd)
}

func (h *Habit) Apply(e evoke.Event) error {
	switch e := e.(type) {
	case HabitCreated:
		h.created = true
	case HabitCompleted:
		h.completed[e.Date] = true
	case HabitUncompleted:
		delete(h.completed, e.Date)
	default:
		return fmt.Errorf("unknown event %T", e)
	}
	return nil
}
