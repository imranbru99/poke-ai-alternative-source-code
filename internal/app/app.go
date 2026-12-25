package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/look"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/poke-ai-alternative-source-code/web"
)

func newEngine(a *platform.App) *engine {
	gap := 300 * time.Second
	if n, err := strconv.Atoi(os.Getenv("LOOK_GAP_SECONDS")); err == nil && n >= 1 {
		gap = time.Duration(n) * time.Second
	}
	bots := strings.TrimRight(os.Getenv("TELEGRAM_API_BASE"), "/")
	if bots == "" {
		bots = "https://api.telegram.org"
	}
	return &engine{a: a, db: a.DB, ask: newClient(a.DB, a.Cfg.AllowPrivateNet, gap), bots: bots, looks: make(chan struct{}, 8), posts: make(chan struct{}, 8), now: time.Now}
}

// Setup adds the product to the platform.
func Setup(ctx context.Context, a *platform.App) error {
	e := newEngine(a)
	if err := e.setup(); err != nil {
		return err
	}
	e.start(ctx)
	return nil
}

func (e *engine) setup() error {
	a := e.a
	if _, err := a.DB.Exec(tables); err != nil {
		return err
	}
	if err := e.modules(); err != nil {
		return err
	}
	a.Dashboard = func(c *platform.Ctx) (string, Row, error) {
		d, err := e.thread(c)
		d["Title"] = "Thread"
		return "thread", d, err
	}
	a.Starter = func(ws, owner int64) error { return e.welcome(ws, owner) }
	e.pages()
	e.api()
	return e.phone()
}

func (e *engine) welcome(ws, uid int64) error {
	return e.inTx(func(t tx) error {
		_, err := line(t, Row{"workspace_id": ws, "user_id": uid}, "reply", "Hello, I am Elbow. I watch things for you and only speak up when something is worth it. Send me an address to begin, or open Recipes.\n\n"+help, "", 0, -1)
		return err
	})
}

func (e *engine) modules() error {
	a := e.a
	rhythms := []string{}
	for _, s := range steps {
		rhythms = append(rhythms, strconv.FormatInt(s, 10))
	}
	err := a.AddResource(&platform.Resource{Key: "recipes", Title: "Recipes", Singular: "recipe", Desc: "Good watchers that everyone in the workspace can copy. A recipe never contains keys.", Icon: "book", Write: "editor",
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "about", Label: "What it is good for", Type: "textarea", List: true},
			{Name: "kind", Label: "Watches", Type: "select", Options: Kinds, Default: "page", Required: true, List: true},
			{Name: "url", Label: "Address", Type: "url", Help: "Leave empty when everyone has an own address."},
			{Name: "part", Label: "Part of the page", Type: "text", Help: "For example #price or main .news"},
			{Name: "words", Label: "Only with these words", Type: "text", Help: "Separated by commas. @name uses a word list."},
			{Name: "ignore_words", Label: "Ignore lines with", Type: "text"},
			{Name: "path", Label: "Place of the value", Type: "text", Help: "For JSON, for example rates.USD"},
			{Name: "op", Label: "Condition", Type: "select", Options: look.Ops, Default: "changes"},
			{Name: "want", Label: "Compare with", Type: "text"},
			{Name: "repeat", Label: "Repeats", Type: "select", Options: Repeats, Default: "once"},
			{Name: "reason", Label: "Reason for a message", Type: "text", Required: true},
			{Name: "every", Label: "Minutes between looks", Type: "select", Options: rhythms, Default: "60"},
		},
		Check: func(_ *platform.Ctx, r Row) error {
			if _, err := look.Selector(r.S("part")); err != nil {
				return fail("Part of the page: " + err.Error() + ".")
			}
			if u := r.S("url"); u != "" {
				if _, err := address(u); err != nil {
					return err
				}
				if _, cut := share(u); len(cut) > 0 {
					return fail("Everyone in the workspace can read a recipe. Remove these parts from the address first: " + strings.Join(cut, ", ") + ".")
				}
			}
			return nil
		},
		Show: func(c *platform.Ctx, r Row) error {
			return c.Render("recipe", Row{"Title": r.S("name"), "Rec": r, "Write": c.Can("editor")})
		},
	})
	if err != nil {
		return err
	}
	return a.AddResource(&platform.Resource{Key: "wordlists", Title: "Word lists", Singular: "word list", Desc: "Words that several watchers use. Write @name in a watcher to use a list.", Icon: "file", Write: "editor",
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true, Help: "One word, for example prices. Watchers use it as @prices."},
			{Name: "words", Label: "Words", Type: "textarea", Required: true, List: true, Help: "Separated by commas or line breaks."},
		},
		Check: func(_ *platform.Ctx, r Row) error {
			if strings.ContainsAny(r.S("name"), " ,@") {
				return fail("Use one word as the name, without spaces, commas or @.")
			}
			if strings.Contains(r.S("words"), "@") {
				return fail("A word list cannot contain another list.")
			}
			return nil
		},
	})
}

// clocked adds a local time to rows.
func clocked(rs []Row, loc *time.Location, keys ...string) []Row {
	for _, r := range rs {
		for _, k := range keys {
			if n := r.I(k); n > 0 {
				t, f := time.Unix(n, 0).In(loc), "2 Jan, 15:04"
				if t.Year() != time.Now().In(loc).Year() {
					f = "2 Jan 2006, 15:04"
				}
				r[k+"_text"] = t.Format(f)
			}
		}
	}
	return rs
}

// thread collects what the first page shows.
func (e *engine) thread(c *platform.Ctx) (Row, error) {
	ws, uid, now := c.WSID(), c.UID(), e.now()
	calm := e.calm(ws, uid)
	before := int64(1) << 60
	if n, err := strconv.ParseInt(c.R.URL.Query().Get("before"), 10, 64); err == nil && n > 0 {
		before = n
	}
	rs, err := e.db.All("SELECT * FROM lines WHERE workspace_id=? AND user_id=? AND id<? ORDER BY id DESC LIMIT 40", ws, uid, before)
	if err != nil {
		return Row{}, err
	}
	slices.Reverse(rs)
	label, _ := calm.tonight(now)
	day := ""
	for _, l := range rs {
		t := time.Unix(l.I("created_at"), 0).In(calm.Loc)
		l["clock"] = t.Format("15:04")
		if d := t.Format("Monday, 2 January"); d != day {
			day = d
			l["day"] = d
		}
		if l.S("kind") == "bundle" || l.S("kind") == "digest" || l.S("kind") == "nudge" {
			evs, _ := e.db.All("SELECT v.*,w.name watcher,w.reason,w.status wstatus FROM events v JOIN watchers w ON w.id=v.watcher_id WHERE v.line_id=? ORDER BY v.id LIMIT 100", l.I("id"))
			for _, ev := range evs {
				ev["hunks"], ev["items"] = facts(ev)
			}
			l["events"] = evs
		}
	}
	d := Row{"Lines": rs, "Tonight": label, "Quiet": calm.Quiet(now), "Calm": Row{"from": calm.From, "to": calm.To, "digest": calm.Digest, "max": calm.Max}, "Zone": calm.Loc.String(), "Clock": now.In(calm.Loc).Format("15:04")}
	if d["Quiet"].(bool) {
		d["Opens"] = said(calm.Opens(now), now, calm.Loc)
	}
	if len(rs) == 40 {
		d["Older"] = rs[0].I("id")
	}
	count := func(q string, args ...any) int64 {
		return e.db.Int(q, append([]any{ws, uid}, args...)...)
	}
	d["Today"] = count("SELECT COUNT(*) FROM lines WHERE workspace_id=? AND user_id=? AND kind IN ('nudge','bundle') AND created_at>=?", calm.Day(now).Unix())
	d["Held"] = count("SELECT COUNT(*) FROM events WHERE workspace_id=? AND user_id=? AND state='held'")
	d["Digest"] = count("SELECT COUNT(*) FROM events WHERE workspace_id=? AND user_id=? AND state='digest'")
	d["Active"] = count("SELECT COUNT(*) FROM watchers WHERE workspace_id=? AND user_id=? AND status='active'")
	d["Looks"] = count("SELECT COALESCE(SUM(times),0) FROM journal WHERE workspace_id=? AND user_id=? AND what IN ('look','found') AND updated_at>=?", calm.Day(now).Unix())
	bad, _ := e.db.All("SELECT id,name,error FROM watchers WHERE workspace_id=? AND user_id=? AND status='active' AND error<>'' ORDER BY id LIMIT 5", ws, uid)
	rem, _ := e.db.All("SELECT id,text,due_at FROM reminders WHERE workspace_id=? AND user_id=? AND done=0 ORDER BY due_at LIMIT 8", ws, uid)
	d["Bad"], d["Reminders"] = bad, clocked(rem, calm.Loc, "due_at")
	return d, nil
}

// decode reads a JSON body into a lookup function.
func decode(c *platform.Ctx) (func(string) string, error) {
	m := map[string]any{}
	d := json.NewDecoder(http.MaxBytesReader(c.W, c.R.Body, 64<<10))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		return nil, fail("Send a JSON object.")
	}
	return func(k string) string {
		switch v := m[k].(type) {
		case nil:
			return ""
		case string:
			return strings.TrimSpace(v)
		default:
			return strings.TrimSpace(fmt.Sprint(v))
		}
	}, nil
}

func (e *engine) list(ws, uid int64) []Row {
	rs, _ := e.db.All("SELECT id,name,kind,url,part,words,ignore_words,path,op,want,due_date,due_time,repeat,reason,every,urgent,mode,max_day,status,next_at,last_at,fails,error,created_at,header<>'' AS has_header FROM watchers WHERE workspace_id=? AND user_id=? ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'paused' THEN 1 ELSE 2 END,name", ws, uid)
	return rs
}

func (e *engine) log(ws, uid, watcher int64, what string, page int64) []Row {
	q, args := "SELECT j.*,w.name FROM journal j LEFT JOIN watchers w ON w.id=j.watcher_id WHERE j.workspace_id=? AND j.user_id=?", []any{ws, uid}
	if watcher > 0 {
		q, args = q+" AND j.watcher_id=?", append(args, watcher)
	}
	if ks, ok := logKinds[what]; ok {
		q += " AND j.what IN ('" + strings.Join(ks, "','") + "')"
	}
	rs, _ := e.db.All(q+" ORDER BY j.updated_at DESC,j.id DESC LIMIT 51 OFFSET ?", append(args, max(0, min(page, 10000))*50)...)
	return rs
}

var logKinds = map[string][]string{"told": {"told", "sent"}, "quiet": {"held", "digest", "dropped", "muted"}, "problems": {"failed", "model"}, "looks": {"look", "found"}}

// api adds the REST routes. A key acts for the person who made it.
func (e *engine) api() {
	a := e.a
	own := func(c *platform.Ctx) (Row, error) { return e.one(c, c.ID("id")) }
	public := func(c *platform.Ctx, id int64) error {
		for _, r := range e.list(c.WSID(), c.UID()) {
			if r.I("id") == id {
				return c.JSON(200, r)
			}
		}
		return platform.ErrNotFound
	}
	a.API("GET /api/v1/watchers", "viewer", func(c *platform.Ctx) error {
		return c.JSON(200, Row{"data": e.list(c.WSID(), c.UID())})
	})
	a.API("GET /api/v1/watchers/{id}", "viewer", func(c *platform.Ctx) error { return public(c, c.ID("id")) })
	a.API("POST /api/v1/watchers", "editor", func(c *platform.Ctx) error {
		f, err := decode(c)
		if err != nil {
			return err
		}
		w, err := e.check(c, f, nil)
		if err != nil {
			return err
		}
		token := ""
		if w.S("kind") == "hook" {
			token = platform.Token(24)
			w["hook"] = platform.Hash(token)
		}
		id, err := e.create(c.WSID(), c.UID(), w)
		if err != nil {
			return err
		}
		c.Audit("watcher.create", w.S("kind"))
		out := Row{"id": id}
		if token != "" {
			out["send_to"] = a.Cfg.BaseURL + "/hook/" + token
		}
		return c.JSON(201, out)
	})
	a.API("POST /api/v1/watchers/{id}/look", "editor", func(c *platform.Ctx) error {
		w, err := own(c)
		if err != nil {
			return err
		}
		if w.S("kind") == "hook" || w.S("status") != "active" {
			return fail("Only a running watcher can look, and this kind waits for requests.")
		}
		return c.JSON(200, Row{"result": e.try(c.R.Context(), w.I("id"))})
	})
	a.API("POST /api/v1/watchers/{id}/{do}", "editor", func(c *platform.Ctx) error {
		w, err := own(c)
		if err != nil {
			return err
		}
		text, err := e.turn(w, c.R.PathValue("do"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"result": text})
	})
	a.API("GET /api/v1/thread", "viewer", func(c *platform.Ctx) error {
		d, err := e.thread(c)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, l := range d["Lines"].([]Row) {
			o := Row{"id": l.I("id"), "kind": l.S("kind"), "title": l.S("title"), "text": l.S("body"), "created_at": l.I("created_at")}
			evs := []Row{}
			if x, ok := l["events"].([]Row); ok {
				for _, ev := range x {
					evs = append(evs, Row{"id": ev.I("id"), "watcher": ev.S("watcher"), "title": ev.S("title"), "text": ev.S("body"), "facts": json.RawMessage(ev.S("facts")), "reason": ev.S("reason"), "why": ev.S("why"), "link": ev.S("link"), "answer": ev.S("answer")})
				}
			}
			o["events"] = evs
			out = append(out, o)
		}
		return c.JSON(200, Row{"data": out, "waiting": Row{"quiet": d["Held"], "summary": d["Digest"]}})
	})
	a.API("POST /api/v1/thread", "editor", func(c *platform.Ctx) error {
		f, err := decode(c)
		if err != nil {
			return err
		}
		r, err := e.say(c.WSID(), c.UID(), c.Role, f("text"), 0)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"reply": r})
	})
	a.API("POST /api/v1/events/{id}/{do}", "editor", func(c *platform.Ctx) error {
		r, err := e.answer(c.WSID(), c.UID(), c.ID("id"), c.R.PathValue("do"), 0)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"reply": r})
	})
	a.API("GET /api/v1/why", "viewer", func(c *platform.Ctx) error {
		q := c.R.URL.Query()
		w, _ := strconv.ParseInt(q.Get("watcher"), 10, 64)
		p, _ := strconv.ParseInt(q.Get("page"), 10, 64)
		out := []Row{}
		for _, r := range e.log(c.WSID(), c.UID(), w, q.Get("show"), max(p-1, 0)) {
			out = append(out, Row{"id": r.I("id"), "watcher_id": r.I("watcher_id"), "watcher": r.S("name"), "event_id": r.I("event_id"), "what": r.S("what"), "text": r.S("text"), "times": r.I("times"), "created_at": r.I("created_at"), "updated_at": r.I("updated_at")})
		}
		return c.JSON(200, Row{"data": out[:min(len(out), 50)]})
	})
}

const manifest = `{"id":"/app","name":"Elbow","short_name":"Elbow","description":"A nudge when it matters","start_url":"/app","scope":"/","display":"standalone","background_color":"#fff3ec","theme_color":"#1d2452","icons":[{"src":"/static/icon-192.png","sizes":"192x192","type":"image/png"},{"src":"/static/icon-512.png","sizes":"512x512","type":"image/png"},{"src":"/static/icon-512.png","sizes":"512x512","type":"image/png","purpose":"maskable"}]}`

// phone serves what a browser needs to put the thread on a home screen.
func (e *engine) phone() error {
	worker, err := fs.ReadFile(web.FS, "static/sw.js")
	if err != nil {
		return err
	}
	e.a.Mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		_, _ = w.Write([]byte(manifest))
	})
	e.a.Mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(worker)
	})
	return nil
}
