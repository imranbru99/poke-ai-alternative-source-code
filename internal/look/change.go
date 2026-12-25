package look

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Hunk is one changed place: what stood there and what stands there now.
type Hunk struct {
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
	gap    string
}

// PageState is what is remembered about a page between two looks.
type PageState struct {
	Title string            `json:"title"`
	Lines []string          `json:"lines"`
	Noise map[string]string `json:"noise,omitempty"` // place -> example of what is ignored there
	Churn map[string]int    `json:"churn,omitempty"` // place -> looks in a row with a change
	Seen  bool              `json:"seen"`
	At    int64             `json:"at"`
	Learn bool              `json:"learn"` // the next look only finds out what changes by itself
}

// LearnWithin is how soon a second look must follow to count as learning, in seconds.
const LearnWithin = 15 * 60

var noiseRe = []*regexp.Regexp{
	regexp.MustCompile(`\b(\d+|an?|one|a few|few)\s*(s|secs?|seconds?|m|mins?|minutes?|h|hrs?|hours?|d|days?|weeks?|months?|years?) ago\b|\b(just|moments?) (now|ago)\b`),
	regexp.MustCompile(`\b\d{1,2}:\d{2}:\d{2}(\.\d+)?\b`),
	regexp.MustCompile(`\b\d[\d.,]*[km]?\+?\s*(page ?views?|views?|visitors?|visits?|readers?|people (are )?(viewing|watching|looking|online)|(users?|guests?|members?) online|online now)\b`),
	regexp.MustCompile(`\b(views?|visitors?|visits?|readers?|online):? ?\d[\d.,]*[km]?\b`),
	regexp.MustCompile(`\b(generated|rendered|loaded|served|created) in [\d.,]+ ?(ms|s|sec|seconds?|milliseconds?)\b`),
	regexp.MustCompile(`\b[0-9a-f]{16,}\b`),
}

var tokenRe = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)

// Key is a line without the things that change all by themselves.
func Key(l string) string {
	l = tokenRe.ReplaceAllStringFunc(l, func(t string) string {
		if strings.ContainsAny(t, "0123456789") && strings.ToLower(t) != t {
			return "~"
		}
		return t
	})
	l = strings.ToLower(l)
	for _, r := range noiseRe {
		l = r.ReplaceAllString(l, "~")
	}
	return strings.Join(strings.Fields(l), " ")
}

func place(a, b string) string {
	h := sha256.Sum256([]byte(a + "\x00" + b))
	return hex.EncodeToString(h[:8])
}

// diff compares two lists of lines by their keys.
func diff(old, now []string) []Hunk {
	a, b := keys(old), keys(now)
	s := 0
	for s < len(a) && s < len(b) && a[s] == b[s] {
		s++
	}
	e := 0
	for e < len(a)-s && e < len(b)-s && a[len(a)-1-e] == b[len(b)-1-e] {
		e++
	}
	x, y := a[s:len(a)-e], b[s:len(b)-e]
	if len(x) == 0 && len(y) == 0 {
		return nil
	}
	same := [][2]int{} // matching positions inside x and y
	if len(x)*len(y) <= 9_000_000 {
		w := len(y) + 1
		t := make([]uint16, (len(x)+1)*w)
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					t[i*w+j] = t[(i+1)*w+j+1] + 1
				} else {
					t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
				}
			}
		}
		for i, j := 0, 0; i < len(x) && j < len(y); {
			switch {
			case x[i] == y[j]:
				same = append(same, [2]int{i, j})
				i++
				j++
			case t[(i+1)*w+j] >= t[i*w+j+1]:
				i++
			default:
				j++
			}
		}
	} else { // a rough comparison for very long pages: match lines that keep their order
		at := map[string][]int{}
		for j, k := range y {
			at[k] = append(at[k], j)
		}
		last := -1
		for i, k := range x {
			ps := at[k]
			n, _ := slices.BinarySearch(ps, last+1)
			if n < len(ps) && ps[n]-last < 500 {
				same, last = append(same, [2]int{i, ps[n]}), ps[n]
			}
		}
	}
	out := []Hunk{}
	pi, pj := 0, 0
	add := func(i, j int) {
		if i > pi || j > pj {
			above, below := "", ""
			if s+pj > 0 {
				above = b[s+pj-1]
			}
			if s+j < len(b) {
				below = b[s+j]
			}
			out = append(out, Hunk{slices.Clone(old[s+pi : s+i]), slices.Clone(now[s+pj : s+j]), place(above, below)})
		}
	}
	for _, m := range same {
		add(m[0], m[1])
		pi, pj = m[0]+1, m[1]+1
	}
	add(len(x), len(y))
	return out
}

func keys(ls []string) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = Key(l)
	}
	return out
}

// Words splits a comma-separated list.
func Words(s string) []string {
	out := []string{}
	for _, w := range strings.Split(s, ",") {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// Has reports whether a text contains one of the words. No words means yes.
func Has(words, text string) bool {
	ws := Words(words)
	text = strings.ToLower(text)
	return len(ws) == 0 || slices.ContainsFunc(ws, func(w string) bool { return strings.Contains(text, w) })
}

// Outcome is the result of one comparison. Told is false when there is no reason to speak.
type Outcome struct {
	Told  bool
	Hunks []Hunk
	Why   string
	Muted string // an example of a place that is ignored from now on
}

func example(h Hunk) string {
	for _, l := range append(slices.Clone(h.After), h.Before...) {
		return clipTo(l, 90)
	}
	return ""
}

// Rules say which changes of a page count.
type Rules struct {
	Words, Ignore string
	Exact         bool // a chosen part is never ignored just because it changes often
}

// Compare looks at a page again. It changes st to the new state.
func Compare(st *PageState, p Page, r Rules, now int64) Outcome {
	lines := p.Lines
	if len(Words(r.Ignore)) > 0 {
		lines = slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return Has(r.Ignore, l) })
	}
	if !st.Seen {
		*st = PageState{Title: p.Title, Lines: lines, Seen: true, At: now, Learn: true}
		return Outcome{Why: "First look. From now on I compare with this."}
	}
	hs := diff(st.Lines, lines)
	learning := st.Learn && now-st.At <= LearnWithin
	st.Title, st.Lines, st.At, st.Learn = p.Title, lines, now, false
	if len(hs) == 0 {
		st.Churn = nil
		return Outcome{Why: "Nothing changed."}
	}
	if st.Noise == nil {
		st.Noise = map[string]string{}
	}
	if learning {
		for _, h := range hs {
			st.Noise[h.gap] = example(h)
		}
		return Outcome{Why: "Learned what changes by itself on this page: " + plural(len(hs), "place") + " will be ignored.", Muted: example(hs[0])}
	}
	var gone, came []string
	for _, h := range hs {
		gone, came = append(gone, keys(h.Before)...), append(came, keys(h.After)...)
	}
	slices.Sort(gone)
	slices.Sort(came)
	if slices.Equal(gone, came) {
		return Outcome{Why: "Only the order changed."}
	}
	churn, keep, quiet, muted := map[string]int{}, []Hunk{}, 0, ""
	for _, h := range hs {
		if _, ok := st.Noise[h.gap]; ok {
			quiet++
			continue
		}
		if churn[h.gap] = st.Churn[h.gap] + 1; !r.Exact && churn[h.gap] >= 4 && len(st.Noise) < 200 {
			st.Noise[h.gap] = example(h)
			muted = example(h)
			quiet++
			continue
		}
		keep = append(keep, h)
	}
	st.Churn = churn
	if len(keep) == 0 {
		return Outcome{Why: "Only places changed that change all the time: " + plural(quiet, "place") + ".", Muted: muted}
	}
	if len(Words(r.Words)) > 0 {
		keep = slices.DeleteFunc(keep, func(h Hunk) bool {
			return !Has(r.Words, strings.Join(h.Before, "\n")+"\n"+strings.Join(h.After, "\n"))
		})
		if len(keep) == 0 {
			return Outcome{Why: "The page changed, but none of your words is in the changed text.", Muted: muted}
		}
	}
	return Outcome{Told: true, Hunks: Short(keep), Why: plural(len(keep), "place") + " changed.", Muted: muted}
}

// Short keeps a list of changes small enough to store and show.
func Short(hs []Hunk) []Hunk {
	cut := func(ls []string) []string {
		out := []string{}
		for i, l := range ls {
			if i == 8 {
				out = append(out, "…")
				break
			}
			out = append(out, clipTo(l, 300))
		}
		return out
	}
	out := []Hunk{}
	for i, h := range hs {
		if i == 10 {
			break
		}
		out = append(out, Hunk{Before: cut(h.Before), After: cut(h.After)})
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return itoa(n) + " " + w + "s"
}
