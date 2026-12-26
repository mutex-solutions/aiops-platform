// SPDX-License-Identifier: Apache-2.0

package jobs_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
)

func TestSnoozeFor(t *testing.T) {
	if d, ok := jobs.Snoozed(fmt.Errorf("later: %w", jobs.SnoozeFor(time.Minute))); !ok || d != time.Minute {
		t.Errorf("Snoozed of a wrapped SnoozeFor = %s, %v", d, ok)
	}
	if d, ok := jobs.Snoozed(jobs.SnoozeFor(-time.Minute)); !ok || d != 0 {
		t.Errorf("Snoozed of a negative SnoozeFor = %s, %v, want 0", d, ok)
	}
	for _, err := range []error{nil, errors.New("boom")} {
		if _, ok := jobs.Snoozed(err); ok {
			t.Errorf("Snoozed(%v) = true", err)
		}
	}
}

func TestCronNext(t *testing.T) {
	from := time.Date(2026, 12, 21, 10, 15, 30, 0, time.UTC) // a Monday
	for expr, want := range map[string]string{
		"* * * * *":        "2026-12-21 10:16",
		"15 10 * * *":      "2026-12-22 10:15",
		"*/20 * * * *":     "2026-12-21 10:20",
		"0-30/15 11 * * *": "2026-12-21 11:00",
		"5,50 * * * *":     "2026-12-21 10:50",
		"0 0 1 1 *":        "2027-01-01 00:00",
		"0 0 29 2 *":       "2028-02-29 00:00",
		"0 0 31 4,5 *":     "2027-05-31 00:00",
		"0 0 * * 0":        "2026-12-27 00:00",
		"0 0 * * 7":        "2026-12-27 00:00",
		"0 0 * * 5-7":      "2026-12-25 00:00",
		// Both restricted: either one matches. */1 leaves no value out.
		"0 0 23 * 0":   "2026-12-23 00:00",
		"0 0 30 2 1":   "2027-02-01 00:00",
		"0 0 */1 * 0":  "2026-12-27 00:00",
		"0 0 23 * */1": "2026-12-23 00:00",
	} {
		c, err := jobs.ParseCron(expr)
		if err != nil {
			t.Errorf("ParseCron(%q) = %v", expr, err)
			continue
		}
		if got := c.Next(from).Format("2006-01-02 15:04"); got != want {
			t.Errorf("%q after %s = %s, want %s", expr, from, got, want)
		}
	}
	// The next minute of a time in another zone is a minute of UTC.
	c, err := jobs.ParseCron("0 0 * * *")
	if err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("east", 7*3600)
	if got := c.Next(time.Date(2026, 12, 21, 6, 0, 0, 0, zone)); !got.Equal(time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("Next in another zone = %s", got)
	}
	if got := (jobs.Cron{}).Next(from); !got.IsZero() {
		t.Errorf("Next of the zero Cron = %s", got)
	}
}

func TestParseCronRefuses(t *testing.T) {
	for _, expr := range []string{"", "bad", "1 2 3", "* * * * * *", "60 * * * *", "-1 * * * *", "+1 * * * *", "* 24 * * *", "* * 0 * *",
		"* * * 13 *", "* * * * 8", "*/0 * * * *", "*/61 * * * *", "5/10 * * * *", "30-10 * * * *", "1,,2 * * * *", "* * * jan *",
		"*-5 * * * *", "0 0 30 2 *", "0 0 31 4,6 *"} {
		if _, err := jobs.ParseCron(expr); !errors.Is(err, jobs.ErrInvalidSpec) {
			t.Errorf("ParseCron(%q) = %v, want ErrInvalidSpec", expr, err)
		}
	}
}

func TestBucket(t *testing.T) {
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	b := jobs.Bucket{Left: 3, At: at}
	for range 3 {
		if wait := b.Take(3, at); wait != 0 {
			t.Fatalf("a full bucket of 3 refused a job for %s", wait)
		}
	}
	wait := b.Take(3, at)
	if wait < 20*time.Second || wait > 20*time.Second+time.Millisecond {
		t.Fatalf("an empty bucket of 3 a minute waits %s, want 20 s", wait)
	}
	if again := b.Take(3, at.Add(wait)); again != 0 {
		t.Fatalf("no token after the wait: %s", again)
	}
	// A full one gives its tokens at once and refills in the same minute, and from then on gives
	// rate a minute.
	for _, rate := range []jobs.Rate{2, 60, 600} {
		var full jobs.Bucket
		in := [3]int{}
		for step := range 3 * 6000 { // of 10 ms
			if full.Take(rate, at.Add(time.Duration(step)*10*time.Millisecond)) == 0 {
				in[step/6000]++
			}
		}
		if most := int(rate); in[0] < most || in[0] >= 2*most || in[1] > most || in[2] > most {
			t.Errorf("a rate of %d starts %v jobs in the first minutes", rate, in)
		}
	}
	// A clock that goes back gives nothing and takes nothing.
	if back := b.Take(3, at); back < 20*time.Second || !b.At.Equal(at.Add(wait)) {
		t.Fatalf("a clock that went back: %s, %s", back, b.At)
	}
	// A steady rate below the budget is never refused.
	b = jobs.Bucket{Left: 3, At: at}
	for i := range 100 {
		if wait := b.Take(3, at.Add(time.Duration(i)*21*time.Second)); wait != 0 {
			t.Fatalf("job %d of one each 21 s was refused for %s", i, wait)
		}
	}
	for range 3 {
		b.Take(3, at.Add(24*time.Hour))
	}
	if b.Take(3, at.Add(24*time.Hour)) == 0 {
		t.Fatal("a day of rest gave more than a full bucket")
	}
}
