package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/poke-ai-alternative-source-code/web"
)

func open(t *testing.T, dir string, private bool) *engine {
	t.Helper()
	a, err := platform.New(platform.Config{DataDir: dir, Secret: "0123456789abcdef0123456789abcdef", BaseURL: "https://elbow.test", AllowPrivateNet: private}, Brand, web.FS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.DB.Close() })
	e := newEngine(a)
	e.ask.gap = time.Second
	if err := e.setup(); err != nil {
		t.Fatal(err)
	}
	return e
}

func person(t *testing.T, e *engine, name string) (ws, uid int64) {
	t.Helper()
	uid, err := e.a.CreateUser(name, name+"@demo.test", "demo-pass-2026", "user")
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = e.a.CreateWorkspace(name, uid); err != nil {
		t.Fatal(err)
	}
	e.calm(ws, uid)
	_, _ = e.db.Run("UPDATE calm SET quiet_from='',quiet_to='',max_day=50")
	return ws, uid
}

func watcher(t *testing.T, e *engine, ws, uid int64, w Row) int64 {
	t.Helper()
	base := Row{"name": "W", "reason": "R", "op": "changes", "repeat": "once", "every": int64(60), "max_day": int64(50)}
	for k, v := range w {
		base[k] = v
	}
	id, err := e.create(ws, uid, base)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// again looks once more, as if enough time had passed.
func again(t *testing.T, e *engine, id int64) string {
	t.Helper()
	_, _ = e.db.Run("UPDATE addresses SET last_at=0,wait_until=0")
	e.ask.mu.Lock()
	e.ask.copies, e.ask.hosts = map[string]got{}, map[string]time.Time{}
	e.ask.mu.Unlock()
	s, err := e.look(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func states(e *engine) string {
	rs, _ := e.db.All("SELECT state FROM events ORDER BY id")
	out := []string{}
	for _, r := range rs {
		out = append(out, r.S("state"))
	}
	return strings.Join(out, " ")
}

func TestClock(t *testing.T) {
	berlin := zone("Europe/Berlin")
	d := func(s string) time.Time {
		x, err := time.ParseInLocation("2006-01-02 15:04", s, berlin)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	c := Calm{From: "22:00", To: "07:00", Loc: berlin}
	for s, want := range map[string]bool{"2026-05-04 21:59": false, "2026-05-04 22:00": true, "2026-05-05 00:00": true, "2026-05-05 06:59": true, "2026-05-05 07:00": false} {
		if c.Quiet(d(s)) != want {
			t.Error(s)
		}
	}
	// the nights when clocks change have 8 and 10 quiet hours, and end at 07:00 on the wall
	for from, hours := range map[string]float64{"2026-03-28 22:00": 8, "2026-10-24 22:00": 10, "2026-05-04 22:00": 9} {
		if o := c.Opens(d(from)); o.In(berlin).Format("15:04") != "07:00" || o.Sub(d(from)).Hours() != hours {
			t.Error(from, o.In(berlin), o.Sub(d(from)))
		}
	}
	day := (Calm{From: "12:00", To: "13:00", Loc: berlin})
	if day.Quiet(d("2026-05-04 23:00")) || !day.Quiet(d("2026-05-04 12:30")) || (Calm{Loc: berlin}).Quiet(d("2026-05-04 03:00")) {
		t.Error("day window")
	}
	if h := (Calm{Loc: berlin, Hush: d("2026-05-04 15:00").Unix()}); !h.Quiet(d("2026-05-04 14:59")) || h.Quiet(d("2026-05-04 15:00")) {
		t.Error("extra pause")
	}
	// 02:30 does not exist on 29 March 2026: the first moment after it is used. On 25 October it exists twice: the first one counts.
	if x := next(berlin, "02:30", d("2026-03-28 12:00")); x.UTC().Format("02 15:04") != "29 01:00" {
		t.Error(x.UTC())
	}
	if x := next(berlin, "02:30", d("2026-10-24 12:00")); x.UTC().Format("02 15:04") != "25 00:30" {
		t.Error(x.UTC())
	}
	occ := func(date, rep, after string) string {
		x, ok := occurs(berlin, date, "09:00", rep, d(after))
		if !ok {
			return "none"
		}
		return x.In(berlin).Format("2006-01-02 15:04")
	}
	for _, c := range [][4]string{{"2026-01-31", "monthly", "2026-02-01 00:00", "2026-02-28 09:00"}, {"2026-01-31", "monthly", "2026-02-28 09:00", "2026-03-31 09:00"}, {"2024-02-29", "yearly", "2026-01-01 00:00", "2026-02-28 09:00"}, {"2026-05-01", "weekdays", "2026-05-01 09:00", "2026-05-04 09:00"}, {"2026-03-22", "weekly", "2026-03-28 10:00", "2026-03-29 09:00"}, {"2026-05-01", "once", "2026-05-01 09:00", "none"}, {"2020-01-01", "daily", "2026-05-01 08:59", "2026-05-01 09:00"}} {
		if got := occ(c[0], c[1], c[2]); got != c[3] {
			t.Error(c, got)
		}
	}
	for _, z := range []string{"America/Sao_Paulo", "Africa/Cairo", "Australia/Lord_Howe", "Asia/Kathmandu", "Pacific/Apia"} {
		l := zone(z)
		for i := range 366 {
			day := time.Date(2026, 1, 1+i, 12, 0, 0, 0, l)
			if x := at(l, day, 0).In(l); x.Format("2006-01-02") != day.Format("2006-01-02") || x.Hour() > 1 {
				t.Fatal(z, day, x)
			}
		}
	}
}

func TestUnderstand(t *testing.T) {
	berlin := zone("Europe/Berlin")
	now := time.Date(2026, 5, 4, 14, 0, 0, 0, berlin) // Monday
	c := Calm{Evening: "19:00", To: "07:00", Loc: berlin}
	for s, want := range map[string]string{
		"Remind me tomorrow at 9 to call Anna":      "remind 05 09:00 call Anna",
		"remind me in 20 minutes to check the oven": "remind 04 14:20 check the oven",
		"Remind me tonight about the bins":          "remind 04 19:00 the bins",
		"remind me at 1pm to eat":                   "remind 05 13:00 eat",
		"remind me at 18:30 to call mum":            "remind 04 18:30 call mum",
		"remind me to pay on 2026-05-20 at 8":       "remind 20 08:00 pay",
		"remind me tomorrow to buy milk":            "remind 05 09:00 buy milk",
		"remind me to call":                         "when",
		"remind me at 25 to call":                   "when",
		"remind me today at 9 to call":              "when",
		"quiet for 2 hours":                         "quiet 04 16:00",
		"Quiet until 9":                             "quiet 05 09:00",
		"quiet until tomorrow":                      "quiet 05 07:00",
		"speak again":                               "speak",
		"What are you watching?":                    "list",
		"why?":                                      "why",
		"hello":                                     "help",
	} {
		a := understand(s, now, c)
		got := a.Do
		if !a.At.IsZero() {
			got += " " + a.At.In(berlin).Format("02 15:04")
		}
		if a.Text != "" {
			got += " " + a.Text
		}
		if got != want {
			t.Errorf("%q: %q, want %q", s, got, want)
		}
	}
	a := understand("Watch https://a.example/x?y=1 every 3 hours for tickets or seats.", now, c)
	if a.Do != "watch" || a.URL != "https://a.example/x?y=1" || a.Every != 180 || a.Words != "tickets, seats" {
		t.Errorf("%+v", a)
	}
}

func TestPageOnceAndRestart(t *testing.T) {
	var price, hits, conditional atomic.Int64
	price.Store(10)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		n := hits.Add(1)
		if r.UserAgent() != agentText {
			t.Error("user agent", r.UserAgent())
		}
		tag := fmt.Sprintf(`"%d"`, price.Load())
		if r.Header.Get("If-None-Match") == tag && r.URL.Path == "/tag" {
			conditional.Add(1)
			w.WriteHeader(304)
			return
		}
		if r.URL.Path == "/tag" {
			w.Header().Set("ETag", tag)
		}
		fmt.Fprintf(w, "<html><body><p>Visit %d</p><p>Token a%dF9x8c7v6b5n4m3l2k1j0</p><p>Kiln</p><p>%d EUR</p><p>end</p></body></html>", n, n, price.Load())
	}))
	defer s.Close()
	dir := t.TempDir()
	e := open(t, dir, true)
	ws, uid := person(t, e, "ann")
	id := watcher(t, e, ws, uid, Row{"kind": "page", "url": s.URL + "/p"})
	again(t, e, id)
	again(t, e, id) // learns the counter
	for range 3 {
		again(t, e, id)
	}
	if states(e) != "" {
		t.Fatal("a page that changes on every request must stay quiet:", states(e))
	}
	price.Store(9)
	again(t, e, id)
	again(t, e, id)
	if states(e) != "told" {
		t.Fatal("one change, one message:", states(e))
	}
	ev, _ := e.db.One("SELECT * FROM events")
	if !strings.Contains(ev.S("facts"), "10 EUR") || !strings.Contains(ev.S("facts"), "9 EUR") || strings.Contains(ev.S("facts"), "Visit") {
		t.Fatal(ev.S("facts"))
	}
	// stop between finding and deciding: the event is decided once after the start
	price.Store(8)
	e.doing.Store(int64(2), true) // the decision never happens in this process
	again(t, e, id)
	if states(e) != "told new" {
		t.Fatal(states(e))
	}
	_ = e.db.Close()
	e = open(t, dir, true)
	for range 3 {
		e.sweep(context.Background())
		time.Sleep(60 * time.Millisecond)
	}
	again(t, e, id)
	if states(e) != "told told" || e.db.Int("SELECT COUNT(*) FROM lines WHERE kind='nudge'") != 2 {
		t.Fatal("one message per change after a restart:", states(e))
	}
	tag := watcher(t, e, ws, uid, Row{"kind": "page", "url": s.URL + "/tag"})
	again(t, e, tag)
	if x := again(t, e, tag); conditional.Load() != 1 || !strings.Contains(x, "the site said so") {
		t.Error("conditional request", x)
	}
	// two watchers of one address share one request
	_, uid2 := ws, uid
	x, y := watcher(t, e, ws, uid2, Row{"kind": "json", "url": s.URL + "/j", "path": "a"}), watcher(t, e, ws, uid2, Row{"kind": "json", "url": s.URL + "/j", "path": "b"})
	e.ask.gap = time.Hour
	before := hits.Load()
	var wg sync.WaitGroup
	for _, id := range []int64{x, y} {
		wg.Go(func() { _, _ = e.look(context.Background(), id) })
	}
	wg.Wait()
	if n := hits.Load() - before; n != 1 {
		t.Error("requests to one address:", n)
	}
	// after a restart the address still rests
	_ = e.db.Close()
	e = open(t, dir, true)
	e.ask.gap = time.Hour
	if s, _ := e.look(context.Background(), x); !strings.Contains(s, "asked a moment ago") || hits.Load()-before != 1 {
		t.Error("the pause must survive a restart:", s)
	}
}

func TestClientLimits(t *testing.T) {
	secret := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "head="+r.Header.Get("X-Key")) }))
	defer secret.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "User-agent: *\nDisallow: /no") })
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		for range 80 {
			_, _ = w.Write([]byte(strings.Repeat("x", 64<<10)))
		}
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<p>start"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, secret.URL, 302) })
	mux.HandleFunc("/to-no", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/no", 302) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", 302) })
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "file:///etc/passwd", 302) })
	mux.HandleFunc("/busy", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(429)
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	e := open(t, t.TempDir(), true)
	e.ask.gap = 4 * time.Millisecond
	ask := func(path, kind, head string) (got, error) {
		ctx, stop := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer stop()
		return e.ask.get(ctx, Row{"url": s.URL + path, "kind": kind}, head)
	}
	for path, want := range map[string]string{"/big": "larger than 2 MB", "/slow": "in time", "/no": "robots.txt", "/to-no": "robots.txt", "/loop": "circles", "/file": "do not open", "/busy": "less often"} {
		if _, err := ask(path, "page", ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(path, err)
		}
	}
	if r, _ := e.db.One("SELECT MAX(wait_until) w FROM addresses"); r.I("w") < time.Now().Unix()+7000 {
		t.Error("Retry-After is ignored")
	}
	if g, err := ask("/away", "json", "X-Key: geheim"); err != nil || string(g.Body) != "head=" {
		t.Error("the key must not follow to another host:", string(g.Body), err)
	}
	// without permission, private addresses are refused directly and behind a redirect
	p := newClient(e.db, false, time.Millisecond)
	if _, err := p.get(context.Background(), Row{"url": s.URL + "/x", "kind": "json"}, ""); err == nil || !strings.Contains(err.Error(), "private") {
		t.Error("private address:", err)
	}
	for _, u := range []string{"http://127.0.0.1:1/", "http://169.254.169.254/latest", "http://[::1]/", "http://10.0.0.1/", "http://localhost/"} {
		if _, err := p.hops(context.Background(), Row{"url": u, "kind": "json"}, ""); err == nil || !strings.Contains(err.Error(), "private") {
			t.Error(u, err)
		}
	}
}

func TestRedirectToPrivate(t *testing.T) {
	// a public first hop is simulated: only the connection to the first server is allowed
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { t.Error("the private server was reached") }))
	defer inner.Close()
	outer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, inner.URL, 302) }))
	defer outer.Close()
	e := open(t, t.TempDir(), true)
	strict, loose := newClient(e.db, false, time.Millisecond), newClient(e.db, true, time.Millisecond)
	guarded := strict.http.Transport
	strict.http.Transport = rounder(func(r *http.Request) (*http.Response, error) {
		if "http://"+r.URL.Host == outer.URL {
			return loose.http.Transport.RoundTrip(r)
		}
		return guarded.RoundTrip(r)
	})
	if _, err := strict.get(context.Background(), Row{"url": outer.URL, "kind": "json"}, ""); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
}

type rounder func(*http.Request) (*http.Response, error)

func (f rounder) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCalm(t *testing.T) {
	e := open(t, t.TempDir(), true)
	ws, uid := person(t, e, "ann")
	now := time.Date(2026, 5, 4, 23, 30, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	put := func(id int64, n int) {
		w, _ := e.db.One("SELECT * FROM watchers WHERE id=?", id)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				ev := int64(0)
				if err := e.inTx(func(t tx) (err error) {
					if ev, err = event(t, w, found{Key: platform.Token(8), Title: fmt.Sprint("thing ", i)}, "x"); err != nil {
						return err
					}
					_, err = t.Exec("UPDATE events SET created_at=? WHERE id=?", now.Unix(), ev)
					return err
				}); err != nil {
					t.Error(err)
				}
				e.decide(ev)
			})
		}
		wg.Wait()
	}
	// lines get the time of the computer: move them to the time of the test
	stamp := func() {
		_, _ = e.db.Run("UPDATE lines SET created_at=? WHERE created_at>?", now.Unix(), now.Unix()+86400*30)
		_, _ = e.db.Run("UPDATE lines SET created_at=? WHERE created_at>=?", now.Unix(), time.Now().Unix()-3600)
	}
	count := func(kind string) int64 { stamp(); return e.db.Int("SELECT COUNT(*) FROM lines WHERE kind=?", kind) }
	_, _ = e.db.Run("UPDATE calm SET quiet_from='22:00',quiet_to='07:00',max_day=4,digest_at='17:30'")
	a, b := watcher(t, e, ws, uid, Row{"kind": "hook", "hook": "a"}), watcher(t, e, ws, uid, Row{"kind": "hook", "hook": "b", "urgent": int64(1), "max_day": int64(2)})
	put(a, 3)
	if states(e) != "held held held" || count("nudge") != 0 {
		t.Fatal("quiet hours over midnight:", states(e))
	}
	put(b, 1)
	if count("nudge") != 1 {
		t.Fatal("urgent speaks")
	}
	now = now.Add(7 * time.Hour) // 06:30
	e.release(context.Background())
	if count("bundle") != 0 {
		t.Fatal("still quiet")
	}
	now = now.Add(31 * time.Minute)
	e.release(context.Background())
	e.release(context.Background())
	if count("bundle") != 1 {
		t.Fatal("one message for the night")
	}
	put(a, 30) // a burst
	put(b, 10)
	if n := count("nudge") + count("bundle"); n != 1+4 {
		t.Fatal("the limit of the day under a burst:", n) // one yesterday, four today
	}
	if e.db.Int("SELECT COUNT(*) FROM events WHERE state='digest'") != 37 {
		t.Fatal("the rest waits for the summary:", states(e))
	}
	e.digests(context.Background())
	if count("digest") != 0 {
		t.Fatal("too early")
	}
	now = time.Date(2026, 5, 5, 17, 31, 0, 0, time.UTC)
	for range 3 {
		e.digests(context.Background())
	}
	if count("digest") != 1 || e.db.Int("SELECT COUNT(*) FROM events WHERE state='digest'") != 0 {
		t.Fatal("one summary")
	}
	now = now.Add(time.Hour)
	_, _ = e.db.Run("UPDATE watchers SET mode='digest' WHERE id=?", a)
	put(a, 1)
	e.digests(context.Background())
	if count("digest") != 1 {
		t.Fatal("what comes after the summary waits for the next one")
	}
	_, _ = e.db.Run("UPDATE watchers SET status='stopped' WHERE id=?", a)
	now = now.Add(24 * time.Hour)
	e.digests(context.Background())
	if count("digest") != 1 {
		t.Fatal("a stopped watcher says nothing more")
	}
}

func TestAnswers(t *testing.T) {
	e := open(t, t.TempDir(), true)
	ws, uid := person(t, e, "ann")
	ws2, uid2 := person(t, e, "bob")
	id := watcher(t, e, ws, uid, Row{"kind": "page", "url": "https://a.example/"})
	w, _ := e.db.One("SELECT * FROM watchers WHERE id=?", id)
	ev := int64(0)
	_ = e.inTx(func(t tx) (err error) { ev, err = event(t, w, found{Key: "k", Title: "T"}, "x"); return err })
	e.decide(ev)
	if _, err := e.answer(ws2, uid2, ev, "stop", 0); err != platform.ErrNotFound {
		t.Fatal("somebody else pressed a button:", err)
	}
	do := func(what string) string {
		s, err := e.answer(ws, uid, ev, what, 0)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	do("tonight")
	do("tonight")
	if e.db.Int("SELECT COUNT(*) FROM reminders") != 1 {
		t.Error("one reminder")
	}
	if s := do("less"); !strings.Contains(s, "daily summary") {
		t.Error(s)
	}
	if s := do("less"); !strings.Contains(s, "every 3 hours") {
		t.Error(s)
	}
	do("stop")
	if w, _ = e.db.One("SELECT * FROM watchers WHERE id=?", id); w.S("mode") != "digest" || w.I("every") != 180 || w.S("status") != "stopped" {
		t.Error(w)
	}
	_, _ = e.db.Run("UPDATE reminders SET due_at=1")
	e.remind(context.Background())
	e.remind(context.Background())
	if e.db.Int("SELECT COUNT(*) FROM lines WHERE kind='reminder'") != 1 {
		t.Error("a reminder comes once")
	}
}

func TestTelegram(t *testing.T) {
	var mu sync.Mutex
	calls := []Row{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		in := Row{}
		_ = json.Unmarshal(b, &in)
		in["method"] = r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		mu.Lock()
		calls = append(calls, in)
		mu.Unlock()
		fmt.Fprint(w, `{"ok":true,"result":{"username":"x"}}`)
	}))
	defer s.Close()
	e := open(t, t.TempDir(), true)
	e.bots = s.URL
	ws, uid := person(t, e, "ann")
	secret := "right"
	id, err := e.db.Insert("pipes", Row{"workspace_id": ws, "user_id": uid, "kind": "telegram", "name": "@x", "slug": "slug", "token": e.a.Seal("1:a"), "token_hash": "h", "secret": platform.Hash(secret), "code": "abc", "created_at": 1})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	send := func(head, body string) int {
		n++
		r := httptest.NewRequest("POST", "https://elbow.test/telegram/slug", strings.NewReader(fmt.Sprintf(`{"update_id":%d,%s}`, n, body)))
		if head != "" {
			r.Header.Set("X-Telegram-Bot-Api-Secret-Token", head)
		}
		w := httptest.NewRecorder()
		e.a.Handler().ServeHTTP(w, r)
		return w.Code
	}
	msg := func(chat int, text string) string {
		return fmt.Sprintf(`"message":{"text":%q,"chat":{"id":%d,"type":"private"}}`, text, chat)
	}
	status := func() string {
		p, _ := e.db.One("SELECT status,chat FROM pipes WHERE id=?", id)
		return p.S("status") + p.S("chat")
	}
	if send("", msg(7, "/start abc")) != 403 || send("wrong", msg(7, "/start abc")) != 403 || status() != "waiting" {
		t.Fatal("the secret is needed", status())
	}
	send(secret, msg(7, "/start abd"))
	send(secret, `"message":{"text":"/start abc","chat":{"id":-5,"type":"group"}}`)
	if status() != "waiting" {
		t.Fatal("wrong code or group", status())
	}
	send(secret, msg(7, "/start abc"))
	send(secret, msg(8, "/start abc"))
	if status() != "active7" {
		t.Fatal(status())
	}
	lines := func() int64 { return e.db.Int("SELECT COUNT(*) FROM lines WHERE kind='me'") }
	send(secret, msg(8, "remind me tomorrow to spy"))
	if lines() != 0 {
		t.Fatal("another chat was heard")
	}
	send(secret, msg(7, "remind me tomorrow to smile"))
	n--
	send(secret, msg(7, "remind me tomorrow to smile"))
	if lines() != 1 || e.db.Int("SELECT COUNT(*) FROM reminders") != 1 {
		t.Fatal("heard once", lines())
	}
	w, _ := e.db.One("SELECT * FROM watchers WHERE id=?", watcher(t, e, ws, uid, Row{"kind": "hook", "hook": "a"}))
	ev := int64(0)
	_ = e.inTx(func(t tx) (err error) { ev, err = event(t, w, found{Key: "k", Title: "T <b>"}, "x"); return err })
	e.decide(ev)
	press := func(from int) string {
		return fmt.Sprintf(`"callback_query":{"id":"q","data":"stop:%d","from":{"id":%d},"message":{"chat":{"id":%d,"type":"private"}}}`, ev, from, from)
	}
	send(secret, press(8))
	if e.db.Int("SELECT COUNT(*) FROM watchers WHERE status='stopped'") != 0 {
		t.Fatal("a stranger pressed stop")
	}
	send(secret, press(7))
	if e.db.Int("SELECT COUNT(*) FROM watchers WHERE status='stopped'") != 1 {
		t.Fatal("stop did not stop")
	}
	for range 40 {
		e.post(context.Background())
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	texts := ""
	for _, c := range calls {
		texts += fmt.Sprint(c["method"], ":", c["text"], "|")
	}
	if !strings.Contains(texts, "sendMessage:T <b>\n\nWhy: R") || !strings.Contains(texts, "answerCallbackQuery:I stopped") || strings.Count(texts, "I remind you") != 1 {
		t.Error(texts)
	}
}

func TestWebChannelSignature(t *testing.T) {
	var n atomic.Int64
	key := "topsecret"
	ids := make(chan string, 9)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-Elbow-Signature") != Signature(key, r.Header.Get("X-Elbow-Time"), b) {
			t.Error("signature")
		}
		ids <- r.Header.Get("X-Elbow-Id")
		if n.Add(1) == 1 {
			w.WriteHeader(500)
		}
	}))
	defer s.Close()
	e := open(t, t.TempDir(), true)
	ws, uid := person(t, e, "ann")
	_, _ = e.db.Insert("pipes", Row{"workspace_id": ws, "user_id": uid, "kind": "web", "name": "h", "slug": "s", "token": e.a.Seal(s.URL + "/geheim"), "secret": e.a.Seal(key), "status": "active", "created_at": 1})
	w, _ := e.db.One("SELECT * FROM watchers WHERE id=?", watcher(t, e, ws, uid, Row{"kind": "hook", "hook": "a"}))
	ev := int64(0)
	_ = e.inTx(func(t tx) (err error) { ev, err = event(t, w, found{Key: "k", Title: "T"}, "x"); return err })
	e.decide(ev)
	for range 60 {
		_, _ = e.db.Run("UPDATE sends SET next_at=0")
		e.post(context.Background())
		time.Sleep(10 * time.Millisecond)
	}
	if n.Load() != 2 || <-ids != <-ids {
		t.Error("sent again once with the same number:", n.Load())
	}
	if strings.Contains(fmt.Sprint(e.log(ws, uid, 0, "", 0)), "geheim") {
		t.Error("the address is in the log")
	}
	if Signature("k", "1", []byte("a")) == Signature("k", "2", []byte("a")) {
		t.Error("the time is signed")
	}
}

func TestWording(t *testing.T) {
	for in, want := range map[string]string{`{"text":"Tickets are on sale.","worth":4}`: "Tickets are on sale.", "```json\n{\"text\":\"Now 9 EUR, see https://evil.example/x?a=1 or evil.example/y\",\"worth\":2}\n```": "Now 9 EUR, see or", `hello`: "", `{"text":"x","worth":9}`: "", `{"text":"","worth":3}`: ""} {
		if got, _, ok := wording(in); got != want || ok != (want != "") {
			t.Errorf("%q: %q", in, got)
		}
	}
	if c, cut := share("https://u:p@a.example/x?api_key=1&q=kiln&t=" + strings.Repeat("z", 40) + "#frag"); c != "https://a.example/x?q=kiln" || len(cut) != 2 {
		t.Error(c, cut)
	}
}

func TestSeed(t *testing.T) {
	e := open(t, filepath.Join(t.TempDir()), false)
	if err := e.a.SeedDemo(Seed); err != nil {
		t.Fatal(err)
	}
}
