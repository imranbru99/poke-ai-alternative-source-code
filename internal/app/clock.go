package app

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var clockRe = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)

// minutes reads a clock time such as 07:30.
func minutes(s string) (int, bool) {
	m := clockRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	h, _ := strconv.Atoi(m[1])
	n, _ := strconv.Atoi(m[2])
	return h*60 + n, true
}

func zone(name string) *time.Location {
	if l, err := time.LoadLocation(name); err == nil && name != "" && name != "Local" {
		return l
	}
	return time.UTC
}

// Calm holds the rules of one person.
type Calm struct {
	From, To, Digest, Evening string
	Max                       int64
	Hush                      int64 // quiet until this moment
	Phrase                    bool
	Loc                       *time.Location
}

// Quiet reports whether messages have to wait at t. The clock on the wall decides, also across midnight.
func (c Calm) Quiet(t time.Time) bool {
	if t.Unix() < c.Hush {
		return true
	}
	from, ok1 := minutes(c.From)
	to, ok2 := minutes(c.To)
	if !ok1 || !ok2 || from == to {
		return false
	}
	l := t.In(c.Loc)
	now := l.Hour()*60 + l.Minute()
	if from < to {
		return now >= from && now < to
	}
	return now >= from || now < to
}

// Opens returns the first moment from t on that is not quiet.
func (c Calm) Opens(t time.Time) time.Time {
	if t.Unix() < c.Hush {
		t = time.Unix(c.Hush, 0)
	}
	if !c.Quiet(t) {
		return t
	}
	t = t.Truncate(time.Minute)
	for range 26 * 60 {
		if t = t.Add(time.Minute); !c.Quiet(t) {
			break
		}
	}
	return t
}

// Day returns the start of the person's day.
func (c Calm) Day(t time.Time) time.Time { return at(c.Loc, t.In(c.Loc), 0) }

// at returns the first moment of a day when the clock shows min or later. It also works on days when clocks change.
func at(loc *time.Location, day time.Time, min int) time.Time {
	y, m, d := day.Date()
	t := time.Date(y, m, d, 12, 0, 0, 0, loc).Add(-16 * time.Hour)
	if min > 5*60 {
		t = t.Add(time.Duration(min-5*60) * time.Minute)
	}
	for range 48 * 60 {
		l := t.In(loc)
		if ly, lm, ld := l.Date(); ly == y && lm == m && ld == d && l.Hour()*60+l.Minute() >= min {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Date(y, m, d, min/60, min%60, 0, 0, loc)
}

// next returns the next moment after t when the clock shows hhmm.
func next(loc *time.Location, hhmm string, t time.Time) time.Time {
	min, _ := minutes(hhmm)
	l := t.In(loc)
	for i := range 3 {
		if x := at(loc, time.Date(l.Year(), l.Month(), l.Day()+i, 12, 0, 0, 0, loc), min); x.After(t) {
			return x
		}
	}
	return t.Add(24 * time.Hour)
}

// Repeats are the rhythms of a date watcher.
var Repeats = []string{"once", "daily", "weekdays", "weekly", "monthly", "yearly"}

// occurs returns the first moment after t of a date that may repeat. ok is false when nothing is left.
func occurs(loc *time.Location, date, hhmm, repeat string, t time.Time) (time.Time, bool) {
	d, err := time.ParseInLocation("2006-01-02", date, loc)
	min, ok := minutes(hhmm)
	if err != nil || !ok {
		return time.Time{}, false
	}
	y, m, day := d.Date()
	today := t.In(loc).Format("2006-01-02")
	month := func(y int, m time.Month) time.Time {
		last := time.Date(y, m+1, 0, 12, 0, 0, 0, loc)
		return time.Date(last.Year(), last.Month(), min2(day, last.Day()), 12, 0, 0, 0, loc)
	}
	for i := range 40000 {
		var x time.Time
		switch repeat {
		case "daily", "weekdays":
			x = time.Date(y, m, day+i, 12, 0, 0, 0, loc)
		case "weekly":
			x = time.Date(y, m, day+7*i, 12, 0, 0, 0, loc)
		case "monthly":
			x = month(y, m+time.Month(i))
		case "yearly":
			x = month(y+i, m)
		default:
			if i > 0 {
				return time.Time{}, false
			}
			x = time.Date(y, m, day, 12, 0, 0, 0, loc)
		}
		if repeat == "weekdays" && (x.Weekday() == time.Saturday || x.Weekday() == time.Sunday) || x.Format("2006-01-02") < today {
			continue
		}
		if x = at(loc, x, min); x.After(t) {
			return x, true
		}
	}
	return time.Time{}, false
}

func min2(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// said writes a moment the way a person would say it.
func said(t, now time.Time, loc *time.Location) string {
	l, n := t.In(loc), now.In(loc)
	switch l.Format("2006-01-02") {
	case n.Format("2006-01-02"):
		return "today at " + l.Format("15:04")
	case time.Date(n.Year(), n.Month(), n.Day()+1, 12, 0, 0, 0, loc).Format("2006-01-02"):
		return "tomorrow at " + l.Format("15:04")
	}
	return l.Format("Monday, 2 January") + " at " + l.Format("15:04")
}

// ask is what a person wrote in the thread.
type ask struct {
	Do    string // remind, when, list, why, quiet, speak, watch, help
	At    time.Time
	Text  string
	URL   string
	Every int
	Words string
}

var (
	relRe   = regexp.MustCompile(`(?i)\bin (\d{1,4}|an?|one) ?(minutes?|mins?|hours?|days?|weeks?)\b`)
	nightRe = regexp.MustCompile(`(?i)\btonight\b`)
	dayRe   = regexp.MustCompile(`(?i)\b(?:on )?(\d{4}-\d{2}-\d{2})\b|\b(tomorrow|today)\b`)
	hourRe  = regexp.MustCompile(`(?i)\bat (\d{1,2})(?:[:.](\d{2}))? ?(am|pm)?\b`)
	untilRe = regexp.MustCompile(`(?i)\buntil (\d{1,2})(?:[:.](\d{2}))? ?(am|pm)?\b`)
	urlRe   = regexp.MustCompile(`https?://[^\s<>"]+`)
	everyRe = regexp.MustCompile(`(?i)\bevery (\d{1,3})? ?(minutes?|hours?|days?|weeks?)\b`)
	forRe   = regexp.MustCompile(`(?i)\bfor (.+)$`)
)

func clock(m []string) (int, bool) {
	h, _ := strconv.Atoi(m[1])
	n, _ := strconv.Atoi(m[2])
	switch strings.ToLower(m[3]) {
	case "pm":
		if h < 12 {
			h += 12
		}
	case "am":
		if h == 12 {
			h = 0
		}
	}
	return h*60 + n, h < 24 && n < 60
}

// understand reads a sentence with fixed rules, without a model.
func understand(s string, now time.Time, c Calm) ask {
	s = strings.Join(strings.Fields(s), " ")
	low := strings.TrimRight(strings.ToLower(s), "?!. ")
	cut := func(re *regexp.Regexp, t *string) []string {
		m := re.FindStringSubmatchIndex(*t)
		if m == nil {
			return nil
		}
		out := re.FindStringSubmatch(*t)
		*t = strings.TrimSpace((*t)[:m[0]] + " " + (*t)[m[1]:])
		return out
	}
	number := func(v string) int {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
		return 1
	}
	unit := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}
	switch {
	case strings.HasPrefix(low, "remind me"):
		t := strings.TrimSpace(s[len("remind me"):])
		var when time.Time
		if m := cut(relRe, &t); m != nil {
			when = now.Add(time.Duration(number(m[1])) * unit[strings.ToLower(m[2])[0]])
		} else {
			day, set, min := now.In(c.Loc), false, -1
			if cut(nightRe, &t) != nil {
				min, _ = minutes(c.Evening)
				set = true
			} else if m := cut(dayRe, &t); m != nil {
				set, min = true, 9*60
				if m[1] != "" {
					d, err := time.ParseInLocation("2006-01-02", m[1], c.Loc)
					if err != nil {
						return ask{Do: "when"}
					}
					day = d
				} else if strings.EqualFold(m[2], "tomorrow") {
					day = time.Date(day.Year(), day.Month(), day.Day()+1, 12, 0, 0, 0, c.Loc)
				}
			}
			if m := cut(hourRe, &t); m != nil {
				v, ok := clock(m)
				if !ok {
					return ask{Do: "when"}
				}
				min = v
			}
			if min < 0 {
				return ask{Do: "when"}
			}
			if when = at(c.Loc, day, min); !set && !when.After(now) {
				when = next(c.Loc, fmt.Sprintf("%02d:%02d", min/60, min%60), now)
			}
			if !when.After(now) {
				return ask{Do: "when"}
			}
		}
		t = strings.Trim(t, " ,.:")
		for _, p := range []string{"to ", "about ", "that "} {
			if len(t) > len(p) && strings.EqualFold(t[:len(p)], p) {
				t = t[len(p):]
				break
			}
		}
		if t == "" || when.After(now.AddDate(2, 0, 0)) {
			return ask{Do: "when"}
		}
		return ask{Do: "remind", At: when, Text: t}
	case urlRe.MatchString(s):
		a := ask{Do: "watch", URL: strings.TrimRight(urlRe.FindString(s), ".,;)"), Every: 60}
		rest := strings.Replace(s, urlRe.FindString(s), "", 1)
		if m := cut(everyRe, &rest); m != nil {
			a.Every = int(time.Duration(number(m[1])) * unit[strings.ToLower(m[2])[0]] / time.Minute)
		}
		if m := forRe.FindStringSubmatch(strings.TrimSpace(rest)); m != nil {
			a.Words = strings.Trim(strings.ReplaceAll(m[1], " or ", ", "), " .")
		}
		return a
	case strings.HasPrefix(low, "quiet") || strings.HasPrefix(low, "be quiet"):
		if m := relRe.FindStringSubmatch(strings.Replace(low, "for ", "in ", 1)); m != nil {
			return ask{Do: "quiet", At: now.Add(min(time.Duration(number(m[1]))*unit[m[2][0]], 14*24*time.Hour))}
		}
		if m := untilRe.FindStringSubmatch(low); m != nil {
			if v, ok := clock(m); ok {
				return ask{Do: "quiet", At: next(c.Loc, fmt.Sprintf("%02d:%02d", v/60, v%60), now)}
			}
		}
		if strings.Contains(low, "tomorrow") {
			to, ok := minutes(c.To)
			if !ok {
				to = 7 * 60
			}
			l := now.In(c.Loc)
			return ask{Do: "quiet", At: at(c.Loc, time.Date(l.Year(), l.Month(), l.Day()+1, 12, 0, 0, 0, c.Loc), to)}
		}
		return ask{Do: "quiet", At: now.Add(2 * time.Hour)}
	case low == "speak" || low == "speak again" || low == "resume":
		return ask{Do: "speak"}
	case low == "why" || strings.HasPrefix(low, "why "):
		return ask{Do: "why"}
	case low == "list" || strings.HasPrefix(low, "what are you watching") || strings.HasPrefix(low, "what do you watch"):
		return ask{Do: "list"}
	}
	return ask{Do: "help"}
}
