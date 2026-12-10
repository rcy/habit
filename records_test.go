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
		// Sat 2026-12-05: Sunday through today.
		{"2026-12-05", "2026-12-05", []string{"2026-11-29", "2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"}},
		// Sunday is the first day of its own week.
		{"2026-11-29", "2026-12-05", []string{"2026-11-29", "2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"}},
		// A past Saturday belongs to the week that started the Sunday before, all 7 days.
		{"2026-11-28", "2026-12-05", []string{"2026-11-22", "2026-11-23", "2026-11-24", "2026-11-25", "2026-11-26", "2026-11-27", "2026-11-28"}},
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

func TestCalendarColumns(t *testing.T) {
	today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) // a Saturday
	cols := calendarColumns(today, 3, map[string]bool{"2026-12-04": true}, "2026-11-25")
	if len(cols) != 3 {
		t.Fatalf("got %d columns, want 3", len(cols))
	}
	for _, col := range cols {
		if len(col.Days) != 7 {
			t.Fatalf("got %d days in a column, want 7", len(col.Days))
		}
	}
	last := cols[2]
	if last.Days[0].Date != "2026-11-29" || last.Days[6].Date != "2026-12-05" {
		t.Errorf("last column = %s..%s, want 2026-11-29..2026-12-05", last.Days[0].Date, last.Days[6].Date)
	}
	if last.Days[6].Future || !last.Days[5].Done {
		t.Errorf("today/friday flags wrong: %+v %+v", last.Days[6], last.Days[5])
	}
	if !cols[1].Days[0].Before {
		t.Error("2026-11-22 is before the habit was created")
	}
	if last.Label != "Dec" {
		t.Errorf("December column label = %q, want Dec", last.Label)
	}
	if cols[0].Label != "" {
		t.Errorf("column without the 1st of a month got label %q", cols[0].Label)
	}

	// Mid-week, the days after today in the same column are still future.
	mid := calendarColumns(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), 1, nil, "")
	if mid[0].Days[0].Date != "2026-11-29" || mid[0].Days[3].Future {
		t.Errorf("week of 2026-12-02 starts %s, today future = %v", mid[0].Days[0].Date, mid[0].Days[3].Future)
	}
	if !mid[0].Days[4].Future {
		t.Error("2026-12-03 should be marked future")
	}
}

func TestStreak(t *testing.T) {
	today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	done := map[string]bool{"2026-12-03": true, "2026-12-04": true, "2026-12-05": true}
	if got := streak(done, today); got != 3 {
		t.Errorf("streak including today = %d, want 3", got)
	}
	delete(done, "2026-12-05")
	if got := streak(done, today); got != 2 {
		t.Errorf("streak when today is still open = %d, want 2", got)
	}
	if got := streak(nil, today); got != 0 {
		t.Errorf("streak with no completions = %d, want 0", got)
	}
}

func TestCompletionKey(t *testing.T) {
	rec := CompletionRecord{
		Habit: "at://did:plc:abc/sh.rcy.habit.habit/3abc",
		Date:  "2026-12-05",
	}
	if habit, date, ok := completionKey("3abc-2026-12-05", rec); !ok || habit != "3abc" || date != "2026-12-05" {
		t.Errorf("from record fields: %q %q %v", habit, date, ok)
	}
	// Records written by other apps may leave the fields out; the key still says it.
	if habit, date, ok := completionKey("3abc-2026-12-05", CompletionRecord{}); !ok || habit != "3abc" || date != "2026-12-05" {
		t.Errorf("from record key: %q %q %v", habit, date, ok)
	}
	if _, _, ok := completionKey("garbage", CompletionRecord{}); ok {
		t.Error("garbage record key should not parse")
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
	if err := tmpl.ExecuteTemplate(io.Discard, "progress.html", map[string]any{
		"Handle": "x", "Weeks": CalendarWeeks,
		"Habits": []HabitProgress{{
			Habit:   habits[1],
			Columns: calendarColumns(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), 53, map[string]bool{"2026-12-05": true}, "2026-01-01"),
			Total:   1,
			Streak:  1,
		}},
	}); err != nil {
		t.Fatal(err)
	}
}
