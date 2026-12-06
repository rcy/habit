package main

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rcy/evoke"
)

// HabitView is the read model for a single habit.
type HabitView struct {
	ID        uuid.UUID
	Name      string
	CreatedAt time.Time
	Done      map[string]bool // YYYY-MM-DD -> completed
}

// Projection is an in-memory read model, rebuilt from the event log on startup.
type Projection struct {
	mu     sync.RWMutex
	habits map[uuid.UUID]*HabitView
}

func NewProjection() *Projection {
	return &Projection{habits: map[uuid.UUID]*HabitView{}}
}

// Handle implements evoke.EventHandler.
func (p *Projection) Handle(e evoke.Event, replay bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	switch e := e.(type) {
	case HabitCreated:
		p.habits[e.HabitID] = &HabitView{ID: e.HabitID, Name: e.Name, CreatedAt: e.CreatedAt, Done: map[string]bool{}}
	case HabitCompleted:
		h, ok := p.habits[e.HabitID]
		if !ok {
			return fmt.Errorf("projection: completion for unknown habit %s", e.HabitID)
		}
		h.Done[e.Date] = true
	case HabitUncompleted:
		h, ok := p.habits[e.HabitID]
		if !ok {
			return fmt.Errorf("projection: uncompletion for unknown habit %s", e.HabitID)
		}
		delete(h.Done, e.Date)
	}
	return nil
}

// Habits returns all habits, oldest first.
func (p *Projection) Habits() []HabitView {
	p.mu.RLock()
	defer p.mu.RUnlock()

	out := make([]HabitView, 0, len(p.habits))
	for _, h := range p.habits {
		done := make(map[string]bool, len(h.Done))
		for k, v := range h.Done {
			done[k] = v
		}
		cp := *h
		cp.Done = done
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}
