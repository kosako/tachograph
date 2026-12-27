// Package day computes local calendar day boundaries and keys.
package day

import "time"

// Start returns the first instant of t's local calendar day, never later
// than t. Day windows passed to ClaudeDays / CodexDays are built from it and
// StartFrom, so a window boundary is always where a local day begins.
func Start(t time.Time) time.Time {
	return StartFrom(t, 0)
}

// StartFrom returns the first instant of the local day days after t's
// (before it when days is negative), counting only days that exist: a date a
// DST switch skips entirely (Pacific/Apia, 2011-12-30) is no day. Step
// through days with it rather than with AddDate, which time.Date
// re-normalizes: a day whose midnight a DST switch skips (America/Santiago)
// would land on the day before (#346).
func StartFrom(t time.Time, days int) time.Time {
	start := dayStart(t.Local())
	for ; days > 0; days-- {
		y, m, d := start.Date()
		start = dateStart(y, m, d+1, start.Location())
	}
	for ; days < 0; days++ {
		start = dayStart(start.Add(-time.Nanosecond)) // the day the instant before belongs to
	}
	return start
}

// dayStart is the first instant of l's calendar date in l's location.
func dayStart(l time.Time) time.Time {
	y, m, d := l.Date()
	return dateStart(y, m, d, l.Location())
}

// dateStart is the first instant in loc whose local date is the calendar
// date (day 32 being the next month's first, as time.Date normalizes) or
// later. That is usually the date's midnight, but a DST switch can skip
// midnight — time.Date then lands on the day before (America/Santiago) — or
// the whole date (Pacific/Apia, 2011-12-30), or come back to the day before
// just after midnight (America/St_Johns, 2008-11-02), so local dates don't
// even run in order. Within one zone period (a constant offset) they do, so
// the periods are walked from a point before the date in every zone, and in
// the first one that reaches the date, the date begins at its midnight under
// that offset, or at the period's start if that midnight came earlier.
func dateStart(year int, month time.Month, day int, loc *time.Location) time.Time {
	midnight := time.Date(year, month, day, 0, 0, 0, 0, time.UTC) // the date's midnight at offset 0
	t := midnight.Add(-26 * time.Hour)                            // UTC offsets stay well within ±26h
	for {
		l := t.In(loc)
		_, offset := l.Zone()
		_, end := l.ZoneBounds()
		if !end.IsZero() && !end.After(t) {
			// Past a zone's last listed transition Go follows its TZ rule and
			// ends that rule's periods 365 days into each UTC year, short of a
			// leap year's end, so end can come at or before t. The offset holds
			// until the next UTC year there.
			end = time.Date(t.UTC().Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		first := midnight.Add(-time.Duration(offset) * time.Second)
		if first.Before(t) {
			first = t
		}
		if end.IsZero() || first.Before(end) {
			return first.In(loc)
		}
		t = end
	}
}

// Key is the key ClaudeDays / CodexDays use for t's local calendar day.
func Key(t time.Time) string {
	return t.Local().Format("2006-01-02")
}
