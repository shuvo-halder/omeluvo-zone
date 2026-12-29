package httpapi

// Minimal 5-field cron: minute hour day-of-month month day-of-week.
// Supports *, */n, a, a-b, a-b/n and comma lists. Day matching follows
// Vixie cron: when both dom and dow are restricted, either may match.

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cronExpr struct {
	minute, hour, dom, month, dow map[int]bool
	domRestricted, dowRestricted  bool
}

func parseCronField(field string, min, max int) (map[int]bool, error) {
	out := map[int]bool{}
	for _, part := range strings.Split(field, ",") {
		step := 1
		base := part
		if i := strings.Index(part, "/"); i >= 0 {
			base = part[:i]
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("invalid step in %q", field)
			}
			step = n
		}
		lo, hi := min, max
		if base != "*" {
			if j := strings.Index(base, "-"); j >= 0 {
				a, err1 := strconv.Atoi(base[:j])
				b, err2 := strconv.Atoi(base[j+1:])
				if err1 != nil || err2 != nil {
					return nil, fmt.Errorf("invalid range %q", field)
				}
				lo, hi = a, b
			} else {
				v, err := strconv.Atoi(base)
				if err != nil {
					return nil, fmt.Errorf("invalid value %q", field)
				}
				lo, hi = v, v
			}
		}
		if lo < min || hi > max || lo > hi {
			return nil, fmt.Errorf("value out of range %d-%d in %q", min, max, field)
		}
		for v := lo; v <= hi; v += step {
			out[v] = true
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty cron field %q", field)
	}
	return out, nil
}

func parseCron(expr string) (cronExpr, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return cronExpr{}, fmt.Errorf("cron must have 5 fields (minute hour day month weekday)")
	}
	var c cronExpr
	var err error
	if c.minute, err = parseCronField(fields[0], 0, 59); err != nil {
		return c, err
	}
	if c.hour, err = parseCronField(fields[1], 0, 23); err != nil {
		return c, err
	}
	if c.dom, err = parseCronField(fields[2], 1, 31); err != nil {
		return c, err
	}
	if c.month, err = parseCronField(fields[3], 1, 12); err != nil {
		return c, err
	}
	if c.dow, err = parseCronField(fields[4], 0, 7); err != nil {
		return c, err
	}
	if c.dow[7] { // 7 == Sunday
		c.dow[0] = true
		delete(c.dow, 7)
	}
	c.domRestricted = fields[2] != "*"
	c.dowRestricted = fields[4] != "*"
	return c, nil
}

func (c cronExpr) dayMatches(t time.Time) bool {
	domOK := c.dom[t.Day()]
	dowOK := c.dow[int(t.Weekday())]
	if c.domRestricted && c.dowRestricted {
		return domOK || dowOK
	}
	return domOK && dowOK
}

func (c cronExpr) matches(t time.Time) bool {
	return c.minute[t.Minute()] && c.hour[t.Hour()] &&
		c.month[int(t.Month())] && c.dayMatches(t)
}

// nextCron returns the first fire time strictly after `from` (UTC,
// minute granularity). The search spans 8+ years so leap-day
// schedules (Feb 29, worst-case gap 2096->2104 across a non-leap
// century year) always resolve instead of erroring and refiring
// every tick (audit #79). Month/day/hour skipping keeps the scan
// fast even for expressions that never fire (e.g. Feb 30).
func nextCron(expr string, from time.Time) (time.Time, error) {
	c, err := parseCron(expr)
	if err != nil {
		return time.Time{}, err
	}
	t := from.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(8, 0, 2)
	for t.Before(limit) {
		switch {
		case !c.month[int(t.Month())]:
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !c.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case !c.hour[t.Hour()]:
			t = t.Truncate(time.Hour).Add(time.Hour)
		case c.minute[t.Minute()]:
			return t, nil
		default:
			t = t.Add(time.Minute)
		}
	}
	return time.Time{}, fmt.Errorf("cron %q never fires (check day/month combination)", expr)
}

func validCron(expr string) error {
	_, err := nextCron(expr, time.Now().UTC())
	return err
}
