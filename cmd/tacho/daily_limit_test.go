package main

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// `tacho daily -days` takes 1 to maxDailyDays: one day more exits 2 with the
// reason, before any day is worked out, as one day too few does (#608).
func TestDailyDaysLimit(t *testing.T) {
	isolateRun(t)
	for _, c := range []struct {
		days int
		rows int    // of the table; 0 for an error
		err  string // on stderr
	}{
		{1, 1, ""},
		{maxDailyDays, maxDailyDays, ""},
		{maxDailyDays + 1, 0, "tacho: -days must be at most 3660 (about 10 years)\n"},
		{math.MaxInt, 0, "tacho: -days must be at most 3660 (about 10 years)\n"},
		{0, 0, "tacho: -days must be at least 1\n"},
		{math.MinInt, 0, "tacho: -days must be at least 1\n"},
	} {
		code, stdout, stderr := runCaptured(t, []string{"daily", "-days", strconv.Itoa(c.days)})
		if want := map[bool]int{true: 0, false: 2}[c.rows > 0]; code != want || stderr != c.err {
			t.Errorf("-days %d: exit %d, stderr %q; want %d, %q", c.days, code, stderr, want, c.err)
		}
		rows := 0
		for _, l := range strings.Split(stdout, "\n") {
			if len(l) > 10 && l[4] == '-' && l[7] == '-' && l[0] != '-' {
				rows++
			}
		}
		if rows != c.rows || c.rows == 0 && stdout != "" {
			t.Errorf("-days %d: %d rows, want %d", c.days, rows, c.rows)
		}
	}
}

// The help names the range each number is taken in (#608).
func TestHelpNamesTheRanges(t *testing.T) {
	isolateRun(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"daily", "-h"}, "(1 to " + strconv.Itoa(maxDailyDays) + ")"},
		{[]string{"watch", "-h"}, "(1 to " + strconv.Itoa(maxWatchInterval) + "; less is taken as 1)"},
	} {
		if _, _, stderr := runCaptured(t, c.args); !strings.Contains(stderr, c.want) {
			t.Errorf("run(%q) stderr %q, want %q", c.args, stderr, c.want)
		}
	}
	for _, want := range []string{"1 to " + strconv.Itoa(maxDailyDays) + " (default 30)", "1 to " + strconv.Itoa(maxWatchInterval) + " seconds (default 5)"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage missing %q", want)
		}
	}
}
