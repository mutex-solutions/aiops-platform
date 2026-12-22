// SPDX-License-Identifier: Apache-2.0

package jobs

import (
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed cron expression. The zero Cron matches no minute.
type Cron struct{ minute, hour, day, month, weekday uint64 } // bit n is the value n

var cronFields = [5]struct {
	name   string
	lo, hi int
}{{"minute", 0, 59}, {"hour", 0, 23}, {"day of month", 1, 31}, {"month", 1, 12}, {"day of week", 0, 7}}

const (
	everyDay     = 1<<32 - 1<<1 // 1 to 31
	everyWeekday = 1<<7 - 1     // 0 to 6
)

// ParseCron reads a cron expression of five fields: minute, hour, day of month, month and
// day of week, where 0 and 7 are Sunday. A field is a list of parts with commas; a part is
// a number, a range a-b, or *, and a range and * may take a step, as in */15. Names are
// not read. The times are UTC. When both the day of month and the day of week leave
// values out, a day that matches either one matches, as in cron. An expression that no
// day ever matches, such as the 30th of February, is refused. Every refusal is
// ErrInvalidSpec.
func ParseCron(expr string) (Cron, error) {
	fields := strings.Fields(expr)
	if len(fields) != len(cronFields) {
		return Cron{}, fmt.Errorf("%w: cron %q has %d fields, not 5", ErrInvalidSpec, expr, len(fields))
	}
	var v [5]uint64
	for i, f := range fields {
		for part := range strings.SplitSeq(f, ",") {
			set, ok := cronPart(part, cronFields[i].lo, cronFields[i].hi)
			if !ok {
				return Cron{}, fmt.Errorf("%w: cron %q: %s %q", ErrInvalidSpec, expr, cronFields[i].name, part)
			}
			v[i] |= set
		}
	}
	c := Cron{v[0], v[1], v[2], v[3], v[4]&everyWeekday | v[4]>>7}
	if c.weekday == everyWeekday && !c.dated() {
		return Cron{}, fmt.Errorf("%w: cron %q matches no date", ErrInvalidSpec, expr)
	}
	return c, nil
}

func cronPart(part string, lo, hi int) (uint64, bool) {
	part, by, stepped := strings.Cut(part, "/")
	step := 1
	if stepped {
		n, ok := cronNumber(by, 1, hi)
		if !ok {
			return 0, false
		}
		step = n
	}
	if from, to, isRange := strings.Cut(part, "-"); part != "*" {
		a, ok := cronNumber(from, lo, hi)
		b, okTo := a, true
		if isRange {
			b, okTo = cronNumber(to, a, hi)
		}
		if !ok || !okTo || stepped && !isRange {
			return 0, false
		}
		lo, hi = a, b
	}
	var set uint64
	for n := lo; n <= hi; n += step {
		set |= 1 << n
	}
	return set, true
}

func cronNumber(s string, lo, hi int) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && s[0] >= '0' && s[0] <= '9' && n >= lo && n <= hi
}

// dated reports whether a month of c is long enough for a day of month of c.
func (c Cron) dated() bool {
	first := bits.TrailingZeros64(c.day)
	for m := time.January; m <= time.December; m++ {
		// Day 0 of the next month is the last one of m; 2000 is a leap year.
		if c.month>>m&1 == 1 && first <= time.Date(2000, m+1, 0, 0, 0, 0, 0, time.UTC).Day() {
			return true
		}
	}
	return false
}

// Next returns the first minute after t that c matches, in UTC, and the zero time for the
// zero Cron.
func (c Cron) Next(t time.Time) time.Time {
	if c == (Cron{}) {
		return time.Time{}
	}
	t = t.UTC().Truncate(time.Minute).Add(time.Minute)
	for {
		switch {
		case !c.onDay(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case c.hour>>t.Hour()&1 == 0:
			t = t.Truncate(time.Hour).Add(time.Hour)
		case c.minute>>t.Minute()&1 == 0:
			t = t.Add(time.Minute)
		default:
			return t
		}
	}
}

func (c Cron) onDay(t time.Time) bool {
	day, weekday := c.day>>t.Day()&1 == 1, c.weekday>>int(t.Weekday())&1 == 1
	either := c.day != everyDay && c.weekday != everyWeekday
	return c.month>>t.Month()&1 == 1 && (day && weekday || either && (day || weekday))
}
