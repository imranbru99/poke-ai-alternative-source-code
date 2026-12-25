package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/look"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

// Kinds are the things that can be watched.
var Kinds = []string{"page", "feed", "json", "hook", "date"}

const wrong = platform.UserError("")

func fail(s string) error { return platform.UserError(s) }

// one loads a watcher of the person who asks. Nobody else can open it.
func (e *engine) one(c *platform.Ctx, id int64) (Row, error) {
	w, err := e.db.One("SELECT * FROM watchers WHERE id=? AND workspace_id=? AND user_id=?", id, c.WSID(), c.UID())
	if err == nil && w == nil {
		err = platform.ErrNotFound
	}
	return w, err
}

var headRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,60}$`)

// check reads the settings of a watcher from a form or from JSON.
func (e *engine) check(c *platform.Ctx, f func(string) string, old Row) (Row, error) {
	w := Row{"kind": f("kind"), "name": platform.Trunc(80, f("name")), "reason": platform.Trunc(300, f("reason")), "url": f("url"), "part": f("part"), "words": platform.Trunc(400, f("words")), "ignore_words": platform.Trunc(400, f("ignore_words")), "path": platform.Trunc(200, f("path")), "op": f("op"), "want": platform.Trunc(200, f("want")), "due_date": f("due_date"), "due_time": f("due_time"), "repeat": f("repeat")}
	if old != nil {
		w["kind"] = old.S("kind")
	}
	kind := w.S("kind")
	if !slices.Contains(Kinds, kind) {
		return nil, fail("Choose what to watch.")
	}
	if w.S("name") == "" {
		return nil, fail("Give the watcher a name.")
	}
	if w.S("reason") == "" {
		return nil, fail("Write why you want to know. Each message repeats this reason.")
	}
	w["urgent"] = int64(0)
	if v := f("urgent"); v == "1" || v == "true" || v == "on" {
		w["urgent"] = int64(1)
	}
	num := func(k string, def, lo, hi int64) (int64, error) {
		if f(k) == "" {
			return def, nil
		}
		n, err := strconv.ParseInt(f(k), 10, 64)
		if err != nil || n < lo || n > hi {
			return 0, fail(fmt.Sprintf("%s must be a number from %d to %d.", map[string]string{"max_day": "Messages a day", "every": "Every"}[k], lo, hi))
		}
		return n, nil
	}
	var err error
	if w["max_day"], err = num("max_day", 3, 1, 50); err != nil {
		return nil, err
	}
	if w["every"], err = num("every", 60, 15, 10080); err != nil {
		return nil, err
	}
	if !slices.Contains(steps, w.I("every")) {
		return nil, fail("Choose one of the offered rhythms.")
	}
	clear := func(ks ...string) {
		for _, k := range ks {
			w[k] = ""
		}
	}
	switch kind {
	case "page", "feed", "json":
		if _, err := address(w.S("url")); err != nil {
			return nil, err
		}
		clear("due_date", "due_time")
	case "hook":
		clear("url", "due_date", "due_time")
	case "date":
		clear("url")
		if !slices.Contains(Repeats, w.S("repeat")) {
			w["repeat"] = "once"
		}
		if w.S("due_time") == "" {
			w["due_time"] = "09:00"
		}
		if _, ok := minutes(w.S("due_time")); !ok {
			return nil, fail("Write the time like 09:00.")
		}
		if _, err := time.Parse("2006-01-02", w.S("due_date")); err != nil {
			return nil, fail("Choose a date.")
		}
	}
	if kind != "date" {
		w["repeat"] = "once"
	}
	if kind != "page" {
		clear("part")
	} else if _, err := look.Selector(w.S("part")); err != nil {
		return nil, fail("Part of the page: " + err.Error() + ".")
	}
	if kind == "json" || kind == "hook" && w.S("path") != "" {
		clear("words", "ignore_words")
		if w.S("path") == "" {
			return nil, fail("Write where the value is, for example rates.USD.")
		}
		if w.S("op") == "" {
			w["op"] = "changes"
		}
		if err := look.CheckOp(w.S("op"), w.S("want")); err != nil {
			m := err.Error()
			return nil, fail(strings.ToUpper(m[:1]) + m[1:] + ".")
		}
	} else {
		w["op"] = "changes"
		clear("path", "want")
	}
	if kind == "date" {
		clear("words", "ignore_words")
	}
	// the optional key for the site: one header, stored encrypted
	w["header"] = ""
	if kind == "json" || kind == "feed" || kind == "page" {
		if old != nil && old.S("url") == w.S("url") && f("clear_header") == "" {
			w["header"] = old.S("header")
		}
		if n, v := f("header_name"), f("header_value"); v != "" {
			if !headRe.MatchString(n) || strings.ContainsAny(v, "\r\n") || len(v) > 2000 || slices.Contains([]string{"host", "content-length", "connection", "transfer-encoding", "user-agent"}, strings.ToLower(n)) {
				return nil, fail("Write a header name such as Authorization and its value.")
			}
			w["header"] = e.a.Seal(n + ": " + v)
		}
	}
	return w, nil
}

// create stores a watcher when the plan has room for it.
func (e *engine) create(ws, uid int64, w Row) (int64, error) {
	s, err := e.db.One("SELECT * FROM workspaces WHERE id=?", ws)
	if err != nil || s == nil {
		return 0, platform.ErrNotFound
	}
	limit, now, next := e.a.PlanOf(s).Limits["watchers"], e.now(), e.now()
	if w.S("kind") == "date" {
		var ok bool
		if next, ok = occurs(e.calm(ws, uid).Loc, w.S("due_date"), w.S("due_time"), w.S("repeat"), now); !ok {
			return 0, fail("This moment is already over.")
		}
	}
	id := int64(0)
	err = e.inTx(func(t tx) error {
		if limit >= 0 && t.one("SELECT COUNT(*) FROM watchers WHERE workspace_id=?", ws) >= limit {
			return fail(fmt.Sprintf("Your plan has room for %d watchers in this workspace. Delete one or choose a larger plan.", limit))
		}
		var err error
		id, err = t.add("INSERT INTO watchers(workspace_id,user_id,name,kind,url,part,words,ignore_words,path,op,want,header,hook,due_date,due_time,repeat,reason,every,urgent,max_day,next_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			ws, uid, w.S("name"), w.S("kind"), w.S("url"), w.S("part"), w.S("words"), w.S("ignore_words"), w.S("path"), w.S("op"), w.S("want"), w.S("header"), w.S("hook"), w.S("due_date"), w.S("due_time"), w.S("repeat"), w.S("reason"), w.I("every"), w.I("urgent"), w.I("max_day"), next.Unix(), now.Unix())
		if err != nil {
			return err
		}
		return note(t, Row{"workspace_id": ws, "user_id": uid}, id, 0, "set", "The watcher was created.")
	})
	return id, err
}

// change saves new settings. What was remembered is only kept while it still fits.
func (e *engine) change(old, w Row) error {
	fresh := false
	for _, k := range []string{"url", "part", "path", "op", "want", "ignore_words", "header"} {
		fresh = fresh || old.S(k) != w.S(k)
	}
	next := old.I("next_at")
	status := old.S("status")
	if old.S("kind") == "date" {
		c := e.calm(old.I("workspace_id"), old.I("user_id"))
		t, ok := occurs(c.Loc, w.S("due_date"), w.S("due_time"), w.S("repeat"), e.now())
		if !ok {
			return fail("This moment is already over.")
		}
		if next = t.Unix(); status == "done" {
			status = "active"
		}
	} else if fresh {
		next = e.now().Unix()
	}
	return e.inTx(func(t tx) error {
		_, err := t.Exec("UPDATE watchers SET name=?,url=?,part=?,words=?,ignore_words=?,path=?,op=?,want=?,header=?,due_date=?,due_time=?,repeat=?,reason=?,every=?,urgent=?,max_day=?,next_at=?,status=?,rev=rev+1 WHERE id=?",
			w.S("name"), w.S("url"), w.S("part"), w.S("words"), w.S("ignore_words"), w.S("path"), w.S("op"), w.S("want"), w.S("header"), w.S("due_date"), w.S("due_time"), w.S("repeat"), w.S("reason"), w.I("every"), w.I("urgent"), w.I("max_day"), next, status, old.I("id"))
		if err != nil {
			return err
		}
		if fresh && old.S("kind") != "date" {
			if _, err := t.Exec("UPDATE watchers SET state='',etag='',modified='',fails=0,error='' WHERE id=?", old.I("id")); err != nil {
				return err
			}
		}
		return note(t, old, old.I("id"), 0, "set", "You changed the settings.")
	})
}

// turn pauses, starts or stops a watcher, or changes how it speaks.
func (e *engine) turn(w Row, do string) (string, error) {
	q, args, text := "", []any{}, ""
	switch do {
	case "pause":
		q, text = "status='paused',rev=rev+1", "Paused."
	case "stop":
		q, text = "status='stopped',rev=rev+1", "Stopped."
	case "start":
		next := e.now()
		if w.S("kind") == "date" {
			var ok bool
			if next, ok = occurs(e.calm(w.I("workspace_id"), w.I("user_id")).Loc, w.S("due_date"), w.S("due_time"), w.S("repeat"), next); !ok {
				return "", fail("This moment is already over. Choose a new date first.")
			}
		}
		q, args, text = "status='active',rev=rev+1,fails=0,error='',next_at=?", []any{next.Unix()}, "Running again."
	case "digest":
		q, text = "mode='digest'", "It only appears in the daily summary now."
	case "nudge":
		q, text = "mode='nudge'", "It may speak at once again."
	default:
		return "", platform.ErrNotFound
	}
	return text, e.inTx(func(t tx) error {
		if _, err := t.Exec("UPDATE watchers SET "+q+" WHERE id=?", append(args, w.I("id"))...); err != nil {
			return err
		}
		return note(t, w, w.I("id"), 0, "set", text)
	})
}

// hear takes a request from a person's own system.
func (e *engine) hear(rw http.ResponseWriter, r *http.Request) {
	out := func(code int, v Row) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(code)
		_ = json.NewEncoder(rw).Encode(v)
	}
	h := platform.Hash(r.PathValue("token"))
	w, _ := e.db.One("SELECT w.* FROM watchers w"+alive+"WHERE w.hook=? AND w.kind='hook'", h)
	if w == nil {
		out(404, Row{"error": "unknown address"})
		return
	}
	if !e.a.Allow("hook:"+h, 60, time.Minute) {
		rw.Header().Set("Retry-After", "60")
		out(429, Row{"error": "60 requests a minute are the limit"})
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, 64<<10))
	if err != nil {
		out(413, Row{"error": "64 KB are the limit"})
		return
	}
	if w.S("status") != "active" {
		out(202, Row{"received": true, "note": "the watcher is " + w.S("status")})
		return
	}
	if err := e.a.Spend(w.I("workspace_id"), "looks", 1); err != nil {
		out(402, Row{"error": err.Error()})
		return
	}
	f, res, state, err := found{Title: w.S("name")}, look.Outcome{Told: true, Why: "A request came in."}, w.S("state"), error(nil)
	if k := r.Header.Get("Idempotency-Key"); k != "" {
		f.Key = "h" + platform.Hash(k)
		if e.db.Int("SELECT COUNT(*) FROM events WHERE watcher_id=? AND key=?", w.I("id"), f.Key) > 0 {
			out(202, Row{"received": true, "note": "this request was already received"})
			return
		}
	}
	if len(b) == 0 {
		b = []byte(r.URL.Query().Get("text"))
	}
	v, notJSON := look.Parse(b)
	if w.S("path") != "" {
		if notJSON != nil {
			out(422, Row{"error": "send JSON, because this watcher looks at one value"})
			return
		}
		if res, f2, st, err2 := e.value(w, v, f); err2 != nil {
			out(422, Row{"error": err2.Error()})
			return
		} else {
			_, err = e.heard(w, st, res, f2)
		}
	} else {
		text := strings.TrimSpace(string(b))
		if m, ok := v.(map[string]any); ok && notJSON == nil {
			for _, k := range []string{"title", "subject", "event"} {
				if s, ok := look.Get(m, k); ok && s != "" {
					f.Title = s
					break
				}
			}
			for _, k := range []string{"text", "message", "body", "description"} {
				if s, ok := look.Get(m, k); ok && s != "" {
					text = s
					break
				}
			}
			if s, ok := look.Get(m, "link"); ok {
				if u, err := address(s); err == nil {
					f.Link = u.String()
				}
			}
		}
		p, _ := look.Read([]byte(text), "text/plain", "")
		h := look.Hunk{After: p.Lines}
		f.Facts = look.Short([]look.Hunk{h})
		words, ignore := e.lists(w.I("workspace_id"), w.S("words")), e.lists(w.I("workspace_id"), w.S("ignore_words"))
		all := f.Title + "\n" + text
		if !look.Has(words, all) {
			res = look.Outcome{Why: "A request came in, but none of your words is in it."}
		} else if len(look.Words(ignore)) > 0 && look.Has(ignore, all) {
			res = look.Outcome{Why: "A request came in with a word that you ignore."}
		}
		_, err = e.heard(w, state, res, f)
	}
	if err != nil {
		if _, ok := err.(platform.UserError); ok {
			out(409, Row{"error": "the watcher was changed at this moment, send it again"})
			return
		}
		out(500, Row{"error": "internal error"})
		return
	}
	out(202, Row{"received": true})
}

func (e *engine) heard(w Row, state string, res look.Outcome, f found) (string, error) {
	id, ev := w.I("id"), int64(0)
	err := e.inTx(func(t tx) error {
		n, err := t.do("UPDATE watchers SET state=?,last_at=?,seq=seq+1 WHERE id=? AND rev=? AND status='active' AND state=?", state, e.now().Unix(), id, w.I("rev"), w.S("state"))
		if err != nil {
			return err
		}
		if n == 0 {
			return wrong
		}
		if !res.Told {
			return note(t, w, id, 0, "look", res.Why)
		}
		if f.Key == "" {
			f.Key = "n" + strconv.FormatInt(t.one("SELECT seq FROM watchers WHERE id=?", id), 10)
		}
		ev, err = event(t, w, f, res.Why)
		return err
	})
	if ev > 0 {
		guard(func() { e.decide(ev) })
	}
	return "", err
}

var secretRe = regexp.MustCompile(`(?i)(key|token|secret|auth|sig|pass|pwd|session|sid|code|access|user|email|mail)`)

// share removes everything from an address that may be private. cut names what was removed.
func share(raw string) (clean string, cut []string) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", nil
	}
	u.User, u.Fragment = nil, ""
	q := u.Query()
	for k, vs := range q {
		long := slices.ContainsFunc(vs, func(v string) bool { return len(v) > 24 })
		if secretRe.MatchString(k) || long {
			q.Del(k)
			cut = append(cut, k)
		}
	}
	slices.Sort(cut)
	u.RawQuery = q.Encode()
	return u.String(), cut
}

// recipe turns a shared recipe into the settings of a new watcher.
func recipe(r Row) Row {
	w := Row{}
	for _, k := range []string{"kind", "url", "part", "words", "ignore_words", "path", "op", "want", "reason", "repeat", "due_time"} {
		w[k] = r.S(k)
	}
	w["name"], w["every"], w["max_day"], w["urgent"] = r.S("name"), r.I("every"), int64(3), int64(0)
	return w
}

func (e *engine) try(ctx context.Context, id int64) string {
	ctx, stop := context.WithTimeout(ctx, 25*time.Second)
	defer stop()
	s, err := e.look(ctx, id)
	if err != nil {
		if ue, ok := err.(platform.UserError); ok {
			return ue.Error()
		}
		return "The first look did not work. I try again soon."
	}
	return s
}
