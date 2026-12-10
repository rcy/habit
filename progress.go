package main

import "time"

// CalendarWeeks is how many weeks of history the progress page shows: the
// current week plus the 52 before it, roughly a year.
const CalendarWeeks = 53

// CalendarDay is one cell of a GitHub-style contribution grid.
type CalendarDay struct {
	Date    string
	Done    bool
	Partial bool // done, but its week hasn't reached a weekly goal
	Future  bool
	Before  bool // before the habit existed
}

// CalendarColumn is one week (Sunday first) and the month label above it.
type CalendarColumn struct {
	Label string
	Days  []CalendarDay
}

// HabitProgress is one habit's grid plus its headline numbers.
type HabitProgress struct {
	Habit   Habit
	Columns []CalendarColumn
	Total   int
	Streak  int
}

// calendarColumns lays out weeks columns of Sun–Sat days ending with the week
// that contains today. Label is set on the column holding the 1st of a month.
// With a weekly goal, completed days stay Partial until their week reaches it.
func calendarColumns(today time.Time, weeks int, done map[string]bool, created string, perWeek int) []CalendarColumn {
	today = startOfDay(today)
	sunday := today.AddDate(0, 0, -int(today.Weekday()))
	start := sunday.AddDate(0, 0, -7*(weeks-1))

	cols := make([]CalendarColumn, 0, weeks)
	for w := range weeks {
		col := CalendarColumn{}
		for d := range 7 {
			day := start.AddDate(0, 0, 7*w+d)
			date := day.Format(DateFormat)
			cell := CalendarDay{Date: date}
			switch {
			case day.After(today):
				cell.Future = true
			case created != "" && date < created:
				cell.Before = true
			default:
				cell.Done = done[date]
			}
			if day.Day() == 1 {
				col.Label = day.Format("Jan")
			}
			col.Days = append(col.Days, cell)
		}
		if perWeek > 0 {
			count := 0
			for _, day := range col.Days {
				if day.Done {
					count++
				}
			}
			for i := range col.Days {
				col.Days[i].Partial = col.Days[i].Done && count < perWeek
			}
		}
		cols = append(cols, col)
	}
	return cols
}

// streak counts consecutive completed days ending today, or yesterday if today
// hasn't been completed yet.
func streak(done map[string]bool, today time.Time) int {
	day := startOfDay(today)
	if !done[day.Format(DateFormat)] {
		day = day.AddDate(0, 0, -1)
	}
	n := 0
	for done[day.Format(DateFormat)] {
		n++
		day = day.AddDate(0, 0, -1)
	}
	return n
}

// createdDay is the local date a habit was created on, or "" if createdAt
// isn't a timestamp we understand.
func createdDay(createdAt string, loc *time.Location) string {
	t, err := time.Parse(time.RFC3339, createdAt)
	if err != nil {
		return ""
	}
	return t.In(loc).Format(DateFormat)
}
