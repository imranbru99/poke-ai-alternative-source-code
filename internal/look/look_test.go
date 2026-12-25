package look

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func page(t *testing.T, h, part string) Page {
	t.Helper()
	p, err := Read([]byte(h), "text/html; charset=utf-8", part)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRead(t *testing.T) {
	h := `<html><head><title> Hall  one </title><style>p{}</style></head><body><nav>Menu</nav><main id="m"><p>Big
<b>news</b> today</p><p hidden>secret</p><div style="display: none">gone</div><script>var x=1</script><ul><li>A&amp;B</li><li>C</li></ul><div class="box price">10 <span>EUR</span></div></main><footer>2026</footer></body></html>`
	p := page(t, h, "")
	if got := strings.Join(p.Lines, "|"); got != "Big news today|A&B|C|10 EUR" || p.Title != "Hall one" {
		t.Fatalf("%q %q", got, p.Title)
	}
	if got := page(t, h, "main .price").Lines; len(got) != 1 || got[0] != "10 EUR" {
		t.Fatal(got)
	}
	if _, err := Read([]byte(h), "text/html", "#none"); err != ErrPart {
		t.Fatal(err)
	}
	for _, bad := range []string{"a > b", "[x]", "a:hover", "#", "..x"} {
		if _, err := Selector(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
	if _, err := Read([]byte{0x89, 'P', 'N', 'G'}, "image/png", ""); err == nil {
		t.Error("a picture is not a page")
	}
	if p, _ := Read([]byte("caf\xe9"), "text/plain; charset=iso-8859-1", ""); p.Lines[0] != "café" {
		t.Error(p.Lines)
	}
	deep := strings.Repeat("<div>", 100000) + "x"
	start := time.Now()
	if _, err := Read([]byte(deep), "text/html", ""); err != nil && !strings.Contains(err.Error(), "could not be read") {
		t.Error(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("deep nesting is slow")
	}
}

func TestCompare(t *testing.T) {
	mk := func(views, price, ad string) Page {
		return Page{Lines: []string{"Shop", views, "Kiln", price, "Offer of the moment", ad, "Contact"}}
	}
	st, now := PageState{}, int64(1000)
	if o := Compare(&st, mk("12 views", "10 EUR", "Ad A"), Rules{}, now); o.Told {
		t.Fatal("the first look is silent")
	}
	if o := Compare(&st, mk("15 views", "10 EUR", "Ad B"), Rules{}, now+10); o.Told || o.Muted != "Ad B" || len(st.Noise) != 1 {
		t.Fatal("the second look learns", o, st.Noise)
	}
	if o := Compare(&st, mk("99 views", "10 EUR", "Ad C"), Rules{}, now+3600); o.Told {
		t.Fatal("noise is ignored", o)
	}
	o := Compare(&st, mk("100 views", "9 EUR", "Ad D"), Rules{}, now+7200)
	if !o.Told || len(o.Hunks) != 1 || o.Hunks[0].Before[0] != "10 EUR" || o.Hunks[0].After[0] != "9 EUR" {
		t.Fatal("a real change with before and after", o)
	}
	if o := Compare(&st, mk("100 views", "9 EUR", "Ad E"), Rules{}, now+7300); o.Told {
		t.Fatal("told once")
	}
	if o := Compare(&st, mk("100 views", "8 EUR", "Ad E"), Rules{Words: "ticket"}, now+7400); o.Told {
		t.Fatal("words filter", o)
	}
	if o := Compare(&st, mk("100 views", "7 EUR", "Ad E"), Rules{Words: "ticket, eur"}, now+7500); !o.Told {
		t.Fatal("words match", o)
	}
	// a place that changes every time is told three times, then ignored and reported
	st = PageState{}
	told, muted := 0, ""
	for i := range 8 {
		o := Compare(&st, Page{Lines: []string{"a", fmt.Sprintf("value %d", i), "b"}}, Rules{}, now+int64(i)*3600)
		if o.Told {
			told++
		}
		muted += o.Muted
	}
	if told != 3 || muted != "value 4" {
		t.Fatal(told, muted)
	}
	// a chosen part is what the person wants, so it is never ignored that way
	st, told = PageState{}, 0
	for i := range 8 {
		if Compare(&st, Page{Lines: []string{fmt.Sprintf("value %d", i)}}, Rules{Exact: true}, now+int64(i)*3600).Told {
			told++
		}
	}
	if told != 7 {
		t.Fatal(told)
	}
	// order, ignored lines and clocks
	st = PageState{}
	Compare(&st, Page{Lines: []string{"a", "b", "c", "cookie x"}}, Rules{Ignore: "cookie"}, now)
	if o := Compare(&st, Page{Lines: []string{"c", "a", "b", "cookie y"}}, Rules{Ignore: "cookie"}, now+3600); o.Told {
		t.Fatal("order only", o)
	}
	for _, x := range [][2]string{{"Updated 3 minutes ago", "Updated 2 hours ago"}, {"12:04:11", "12:05:40"}, {"1.2k views", "1,391 views"}, {"id 9f86d081884c7d659a2f", "id 60303ae22b998861bce3"}, {"Page generated in 0.21 s", "Page generated in 0.4 s"}} {
		if Key(x[0]) != Key(x[1]) {
			t.Error("noise:", x, Key(x[0]), Key(x[1]))
		}
	}
	for _, x := range [][2]string{{"10 EUR", "11 EUR"}, {"Friday 20:00", "Friday 21:00"}, {"5 seats left", "4 seats left"}, {"12 days", "13 days"}} {
		if Key(x[0]) == Key(x[1]) {
			t.Error("a real change is hidden:", x)
		}
	}
	// very long pages stay fast
	a, b := []string{}, []string{}
	for i := range MaxLines {
		a, b = append(a, fmt.Sprintf("row %d", i)), append(b, fmt.Sprintf("line %d", i*7%6001))
	}
	start := time.Now()
	diff(a, b)
	if d := diff(a, append([]string{"new"}, a...)); len(d) != 1 || time.Since(start) > 3*time.Second {
		t.Error("long page", len(d), time.Since(start))
	}
}

func TestFeed(t *testing.T) {
	rss := `<?xml version="1.0"?><!DOCTYPE rss [<!ENTITY a "aaaa"><!ENTITY x SYSTEM "file:///etc/passwd">]><rss><channel><title>News</title>
<item><title><![CDATA[<b>One</b> &amp; two<script>x</script>]]></title><link>/one</link><guid>1</guid><description>&lt;p&gt;Hello&lt;/p&gt;</description></item>
<item><title>Bad link</title><link>javascript:alert(1)</link><guid>2</guid></item></channel></rss>`
	title, items, err := Feed([]byte(rss), "https://a.example/feed")
	if err != nil || title != "News" || len(items) != 2 || items[0].Title != "One & two" || items[0].Link != "https://a.example/one" || items[0].Text != "Hello" || items[1].Link != "" {
		t.Fatalf("%v %q %+v", err, title, items)
	}
	atom := `<feed xmlns="http://www.w3.org/2005/Atom"><title>T</title><entry><id>u1</id><title>E</title><link rel="self" href="https://x/self"/><link href="https://x/e"/></entry></feed>`
	if _, it, err := Feed([]byte(atom), "https://x/"); err != nil || len(it) != 1 || it[0].Link != "https://x/e" {
		t.Fatal(err, it)
	}
	lol := `<!DOCTYPE rss [<!ENTITY a "lol"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;"><!ENTITY c "&b;&b;&b;&b;&b;&b;&b;&b;&b;&b;">]><rss><channel><item><title>&c;</title></item></channel></rss>`
	if _, it, err := Feed([]byte(lol), "https://x/"); err == nil && len(it) > 0 && len(it[0].Title) > 20 {
		t.Fatal("entities were expanded", it)
	}
	xxe := `<!DOCTYPE rss [<!ENTITY x SYSTEM "file:///etc/passwd">]><rss><channel><item><title>&x;</title></item></channel></rss>`
	if _, it, _ := Feed([]byte(xxe), "https://x/"); len(it) > 0 && strings.Contains(it[0].Title, "root") {
		t.Fatal("a file was read")
	}
	for _, bad := range []string{"", "hello", "<html><body>x</body></html>", "<rss>" + strings.Repeat("<a>", 5000)} {
		if _, _, err := Feed([]byte(bad), "https://x/"); err == nil {
			t.Error("accepted", bad[:min(20, len(bad))])
		}
	}
	st := FeedState{}
	if f, _ := News(&st, items, "", ""); len(f) != 0 {
		t.Fatal("the first look is silent")
	}
	more := append([]Item{{ID: "3", Title: "Three ticket"}, {ID: "4", Title: "Four beta ticket"}, {ID: "5", Title: "Five"}}, items...)
	f, why := News(&st, more, "ticket", "beta")
	if len(f) != 1 || f[0].ID != "3" {
		t.Fatal(f, why)
	}
	if f, _ := News(&st, more, "", ""); len(f) != 0 {
		t.Fatal("told once", f)
	}
	// a feed that invents new numbers each time, with the same title and link
	more[0].ID = "other"
	if f, _ := News(&st, more, "", ""); len(f) != 0 {
		t.Fatal("same entry with another number", f)
	}
}

func TestValue(t *testing.T) {
	v, err := Parse([]byte(`{"rates":{"USD":1.10},"items":[{"p":"9.5"},{"p":7}],"big":12345678901234567890}`))
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"rates.USD": "1.10", "items[0].p": "9.5", "$.items.-1.p": "7", "big": "12345678901234567890"} {
		if got, ok := Get(v, p); !ok || got != want {
			t.Error(p, got)
		}
	}
	for _, p := range []string{"rates.EUR", "items[9].p", "rates.USD.x"} {
		if _, ok := Get(v, p); ok {
			t.Error("found", p)
		}
	}
	run := func(op, want string, vals ...string) (out string) {
		st := ValueState{}
		for _, x := range vals {
			o, err := Test(&st, op, want, x)
			switch {
			case err != nil:
				out += "!"
			case o.Told:
				out += "1"
			default:
				out += "0"
			}
		}
		return out
	}
	for _, c := range [][3]string{{"below", "100", "0110!1"}, {"above", "2", "1!0101"}, {"changes", "", "001011"}, {"moves", "10", "00101"}, {"is", "open", "0100"}, {"is_not", "ok", "010"}, {"contains", "err", "01"}} {
		vals := map[string][]string{"below": {"120", "99", "101", "90"}, "above": {"3", "x", "1"}, "changes": {"a", "a", "b", "b", "c", "d"}, "moves": {"100", "105", "111", "115", "90"}, "is": {"shut", "Open", "open", "shut"}, "is_not": {"ok", "down", "down"}, "contains": {"fine", "big ERR"}}[c[0]]
		want := map[string]string{"below": "0101", "above": "1!0"}[c[0]]
		if want == "" {
			want = c[2]
		}
		if got := run(c[0], c[1], vals...); got != want {
			t.Errorf("%s: %s, want %s", c[0], got, want)
		}
	}
	if CheckOp("above", "NaN") == nil || CheckOp("moves", "0") == nil || CheckOp("is", "") == nil || CheckOp("x", "1") == nil {
		t.Error("wrong conditions accepted")
	}
}

func TestRobots(t *testing.T) {
	r := ParseRobots("User-agent: *\nDisallow: /\n\nUser-agent: elbowwatcher\nUser-agent: other\nDisallow: /private/ # no\nAllow: /private/ok\nDisallow: /*.pdf$\nCrawl-delay: 3", "ElbowWatcher")
	for p, want := range map[string]bool{"/": true, "/private/x": false, "/private/ok/1": true, "/a/b.pdf": false, "/a/b.pdf?x": true} {
		if r.Allowed(p) != want {
			t.Error(p, !want)
		}
	}
	if r.Delay != 3*time.Second {
		t.Error(r.Delay)
	}
	if ParseRobots("User-agent: *\nDisallow: /x", "ElbowWatcher").Allowed("/x/1") || !ParseRobots("User-agent: bad\nDisallow: /", "ElbowWatcher").Allowed("/") || !ParseRobots("User-agent: *\nDisallow:", "ElbowWatcher").Allowed("/") {
		t.Error("groups")
	}
}
