package main

import (
	"io"
	"reflect"
	"testing"
	"time"
)

func TestWeekOf(t *testing.T) {
	d := func(s string) time.Time { t, _ := time.Parse(DateFormat, s); return t }
	cases := []struct {
		day, today string
		want       []string
	}{
		// Sat 2026-12-05: Monday through today.
		{"2026-12-05", "2026-12-05", []string{"2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"}},
		// Monday is the first day of its own week.
		{"2026-11-30", "2026-12-05", []string{"2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"}},
		// A past Sunday belongs to the week that started the Monday before, all 7 days.
		{"2026-11-29", "2026-12-05", []string{"2026-11-23", "2026-11-24", "2026-11-25", "2026-11-26", "2026-11-27", "2026-11-28", "2026-11-29"}},
	}
	for _, c := range cases {
		if got := weekOf(d(c.day), d(c.today)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("weekOf(%s, %s) = %v, want %v", c.day, c.today, got, c.want)
		}
	}
}

func TestHabitFromRecord(t *testing.T) {
	if h := habitFromRecord("k", HabitRecord{Name: "run", Goal: &Goal{Count: 5, Period: "week"}}); h.PerWeek != 5 {
		t.Errorf("weekly goal: PerWeek = %d, want 5", h.PerWeek)
	}
	if h := habitFromRecord("k", HabitRecord{Name: "run", Goal: &Goal{Count: 3, Period: "month"}}); h.PerWeek != 0 {
		t.Errorf("unknown period should fall back to daily, got PerWeek = %d", h.PerWeek)
	}
}

func TestTemplatesRender(t *testing.T) {
	habits := []Habit{
		{RKey: "a", Name: "daily"},
		{RKey: "b", Name: "weekly", PerWeek: 5, WeekCount: 5, Done: true},
	}
	if err := tmpl.ExecuteTemplate(io.Discard, "index.html", map[string]any{
		"Handle": "x", "Habits": habits, "Date": "2026-12-05", "WeekLabel": "this week", "IsToday": true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tmpl.ExecuteTemplate(io.Discard, "edit.html", map[string]any{"Habit": habits[1], "Date": ""}); err != nil {
		t.Fatal(err)
	}
}
