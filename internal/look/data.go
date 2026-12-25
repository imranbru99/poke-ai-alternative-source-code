package look

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Parse reads a JSON answer and keeps numbers exact.
func Parse(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, errors.New("the answer is not JSON")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("the answer is not one JSON value")
	}
	return v, nil
}

func parts(path string) []string {
	return strings.FieldsFunc(strings.NewReplacer("[", ".", "]", ".").Replace(strings.TrimPrefix(strings.TrimSpace(path), "$")), func(r rune) bool { return r == '.' })
}

// Get finds a value by a path such as rates.USD or items[0].price.
func Get(v any, path string) (string, bool) {
	for _, k := range parts(path) {
		switch x := v.(type) {
		case map[string]any:
			n, ok := x[k]
			if !ok {
				return "", false
			}
			v = n
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i >= len(x) || i < -len(x) {
				return "", false
			}
			if i < 0 {
				i += len(x)
			}
			v = x[i]
		default:
			return "", false
		}
	}
	return show(v), true
}

func show(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return clipTo(x, 2000)
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	return clipTo(string(b), 2000)
}

// Paths lists places in an answer that hold a single value.
func Paths(v any, most int) []string {
	out := []string{}
	var walk func(any, string, int)
	walk = func(v any, at string, deep int) {
		if len(out) >= most || deep > 6 {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			ks := []string{}
			for k := range x {
				ks = append(ks, k)
			}
			slices.Sort(ks)
			for _, k := range ks {
				walk(x[k], strings.TrimPrefix(at+"."+k, "."), deep+1)
			}
		case []any:
			if len(x) > 0 {
				walk(x[0], strings.TrimPrefix(at+".0", "."), deep+1)
			}
		default:
			if at != "" {
				out = append(out, clipTo(at, 120))
			}
		}
	}
	walk(v, "", 0)
	return out
}

// Ops are the conditions for a value.
var Ops = []string{"changes", "above", "below", "is", "is_not", "contains", "moves"}

// ValueState is what is remembered about a value.
type ValueState struct {
	Last string `json:"last"`
	Told string `json:"told"` // the value at the last message, for “moves”
	On   bool   `json:"on"`   // the condition was already true and has been told
	Seen bool   `json:"seen"`
}

func number(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// CheckOp says whether a condition is written correctly.
func CheckOp(op, want string) error {
	if !slices.Contains(Ops, op) {
		return errors.New("choose a condition")
	}
	n, ok := number(want)
	switch op {
	case "above", "below":
		if !ok {
			return errors.New("above and below need a number")
		}
	case "moves":
		if !ok || n <= 0 {
			return errors.New("“moves by” needs a percentage above 0")
		}
	case "is", "is_not", "contains":
		if strings.TrimSpace(want) == "" {
			return errors.New("this condition needs a value to compare with")
		}
	}
	return nil
}

// Test compares a value with its condition. A condition is told once, and again only after it was false in between.
func Test(st *ValueState, op, want, cur string) (Outcome, error) {
	old, first := *st, !st.Seen
	st.Last, st.Seen = cur, true
	was := []Hunk{{Before: []string{old.Last}, After: []string{cur}}}
	if first {
		was[0].Before = nil
	}
	c, isNum := number(cur)
	w, _ := number(want)
	switch op {
	case "changes":
		if first {
			return Outcome{Why: "First look: " + clip(cur) + "."}, nil
		}
		if old.Last == cur {
			return Outcome{Why: "Still " + clip(cur) + "."}, nil
		}
		return Outcome{Told: true, Hunks: Short(was), Why: "The value changed."}, nil
	case "moves":
		if !isNum {
			*st = old
			return Outcome{}, errors.New("the value is not a number: " + clip(cur))
		}
		base, ok := number(old.Told)
		if first || !ok {
			st.Told = cur
			return Outcome{Why: "First look: " + clip(cur) + "."}, nil
		}
		by := math.Inf(1)
		if base != 0 {
			by = math.Abs(c-base) / math.Abs(base) * 100
		} else if c == 0 {
			by = 0
		}
		if by < w {
			return Outcome{Why: "Moved " + strconv.FormatFloat(by, 'f', 1, 64) + "% since " + clip(old.Told) + ", less than " + want + "%."}, nil
		}
		st.Told = cur
		was[0].Before = []string{old.Told}
		return Outcome{Told: true, Hunks: Short(was), Why: "The value moved by at least " + want + "%."}, nil
	}
	yes := false
	switch op {
	case "above", "below":
		if !isNum {
			*st = old
			return Outcome{}, errors.New("the value is not a number: " + clip(cur))
		}
		yes = op == "above" && c > w || op == "below" && c < w
	case "is":
		yes = strings.EqualFold(strings.TrimSpace(cur), strings.TrimSpace(want))
	case "is_not":
		yes = !strings.EqualFold(strings.TrimSpace(cur), strings.TrimSpace(want))
	case "contains":
		yes = strings.Contains(strings.ToLower(cur), strings.ToLower(strings.TrimSpace(want)))
	}
	st.On = yes
	switch {
	case !yes:
		return Outcome{Why: clip(cur) + ": the condition is not met."}, nil
	case old.On:
		return Outcome{Why: clip(cur) + ": the condition is still met, and I already told you."}, nil
	}
	return Outcome{Told: true, Hunks: Short(was), Why: "The condition is met."}, nil
}

func clip(s string) string { return clipTo(s, 80) }
