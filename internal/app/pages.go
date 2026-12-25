package app

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/look"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

var tokenRe = regexp.MustCompile(`^\d{5,15}:[A-Za-z0-9_-]{20,80}$`)

func (e *engine) pages() {
	a := e.a
	// the thread
	a.Member("GET /app/thread", "viewer", func(c *platform.Ctx) error {
		d, err := e.thread(c)
		if err != nil {
			return err
		}
		return c.Render("bubbles", d)
	})
	a.Member("POST /app/thread", "viewer", func(c *platform.Ctx) error {
		if _, err := e.say(c.WSID(), c.UID(), c.Role, c.F("text"), 0); err != nil {
			return err
		}
		return c.Go("/app#end", "")
	})
	a.Member("POST /app/thread/{id}/{do}", "viewer", func(c *platform.Ctx) error {
		if _, err := e.answer(c.WSID(), c.UID(), c.ID("id"), c.R.PathValue("do"), 0); err != nil {
			return err
		}
		return c.Go("/app#end", "")
	})
	a.Member("POST /app/reminders/{id}/delete", "viewer", func(c *platform.Ctx) error {
		n, err := a.DB.Changed("DELETE FROM reminders WHERE id=? AND workspace_id=? AND user_id=? AND done=0", c.ID("id"), c.WSID(), c.UID())
		if err == nil && n == 0 {
			err = platform.ErrNotFound
		}
		if err != nil {
			return err
		}
		return c.Go("/app", "Reminder removed.")
	})

	// watchers
	a.Member("GET /app/watch", "viewer", func(c *platform.Ctx) error {
		rs := e.list(c.WSID(), c.UID())
		for _, r := range rs {
			r["rhythm"] = rhythm(r.I("every"))
		}
		return c.Render("watch", Row{"Title": "Watchers", "Rows": clocked(rs, zone(c.User.S("timezone")), "next_at", "last_at"), "Used": a.DB.Int("SELECT COUNT(*) FROM watchers WHERE workspace_id=?", c.WSID()), "Limit": a.PlanOf(c.WS).Limits["watchers"]})
	})
	a.Member("GET /app/watch/add", "editor", func(c *platform.Ctx) error {
		w := Row{"kind": c.F("kind"), "every": int64(60), "max_day": int64(3), "op": "changes", "repeat": "once", "due_time": "09:00"}
		if id, err := strconv.ParseInt(c.F("recipe"), 10, 64); err == nil {
			r, err := a.Record("recipes", c.WSID(), id)
			if err != nil {
				return err
			}
			w = recipe(r)
			if w.S("due_time") == "" {
				w["due_time"] = "09:00"
			}
		}
		if w.S("kind") == "" {
			return c.Render("watch_add", Row{"Title": "What should I watch?"})
		}
		return e.form(c, w, "New watcher", "/app/watch/add")
	})
	a.Member("POST /app/watch/add", "editor", func(c *platform.Ctx) error {
		w, err := e.check(c, c.F, nil)
		token := ""
		if err == nil && w.S("kind") == "hook" {
			token = platform.Token(24)
			w["hook"] = platform.Hash(token)
		}
		id := int64(0)
		if err == nil {
			id, err = e.create(c.WSID(), c.UID(), w)
		}
		if ue, ok := err.(platform.UserError); ok { // keep what was typed
			back := Row{}
			for k := range c.R.PostForm {
				if k != "header_value" {
					back[k] = c.F(k)
				}
			}
			back["every"], back["max_day"], back["urgent"] = num(c.F("every")), num(c.F("max_day")), num(c.F("urgent"))
			c.W.WriteHeader(422)
			return e.form(c, back, "New watcher", "/app/watch/add", ue.Error())
		} else if err != nil {
			return err
		}
		c.Audit("watcher.create", w.S("kind"))
		switch w.S("kind") {
		case "hook":
			return e.address(c, id, w.S("name"), token)
		case "date":
			return c.Go(fmt.Sprintf("/app/watch/%d", id), "Saved.")
		}
		return c.Go(fmt.Sprintf("/app/watch/%d", id), e.try(c.R.Context(), id))
	})
	a.Member("GET /app/watch/{id}", "viewer", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		calm := e.calm(c.WSID(), c.UID())
		d := Row{"Title": w.S("name"), "W": w, "Rhythm": rhythm(w.I("every")), "Log": clocked(e.log(c.WSID(), c.UID(), w.I("id"), "", 0), calm.Loc, "updated_at"), "Zone": calm.Loc.String(), "HasHeader": w.S("header") != ""}
		clocked([]Row{w}, calm.Loc, "next_at", "last_at")
		switch w.S("kind") {
		case "page":
			st := look.PageState{}
			_ = json.Unmarshal([]byte(w.S("state")), &st)
			d["PageTitle"], d["Seen"], d["Noise"], d["Lines"] = st.Title, st.Lines[:min(len(st.Lines), 14)], st.Noise, len(st.Lines)
		case "json", "hook":
			st := look.ValueState{}
			_ = json.Unmarshal([]byte(w.S("state")), &st)
			d["Value"], d["HasValue"] = st.Last, st.Seen
		}
		evs, _ := a.DB.All("SELECT * FROM events WHERE watcher_id=? ORDER BY id DESC LIMIT 5", w.I("id"))
		for _, ev := range evs {
			ev["hunks"], ev["items"] = facts(ev)
		}
		d["Events"] = clocked(evs, calm.Loc, "created_at")
		return c.Render("watch_show", d)
	})
	a.Member("GET /app/watch/{id}/edit", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		return e.form(c, w, "Change "+w.S("name"), fmt.Sprintf("/app/watch/%d/edit", w.I("id")))
	})
	a.Member("POST /app/watch/{id}/edit", "editor", func(c *platform.Ctx) error {
		old, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		w, err := e.check(c, c.F, old)
		if err == nil {
			err = e.change(old, w)
		}
		if ue, ok := err.(platform.UserError); ok {
			return c.Fail(fmt.Sprintf("/app/watch/%d/edit", old.I("id")), ue.Error())
		} else if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/watch/%d", old.I("id")), "Saved.")
	})
	a.Member("POST /app/watch/{id}/look", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		to := fmt.Sprintf("/app/watch/%d", w.I("id"))
		if w.S("status") != "active" {
			return c.Fail(to, "Start the watcher first.")
		}
		if w.S("kind") == "hook" {
			return c.Fail(to, "This watcher waits for requests.")
		}
		return c.Go(to, e.try(c.R.Context(), w.I("id")))
	})
	a.Member("POST /app/watch/{id}/do/{do}", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		text, err := e.turn(w, c.R.PathValue("do"))
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/watch/%d", w.I("id")), text)
	})
	a.Member("POST /app/watch/{id}/listen", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		st := look.PageState{}
		_ = json.Unmarshal([]byte(w.S("state")), &st)
		if _, ok := st.Noise[c.F("place")]; !ok {
			return platform.ErrNotFound
		}
		delete(st.Noise, c.F("place"))
		b, _ := json.Marshal(st)
		n, err := a.DB.Changed("UPDATE watchers SET state=?,rev=rev+1 WHERE id=? AND rev=? AND state=?", string(b), w.I("id"), w.I("rev"), w.S("state"))
		if err != nil {
			return err
		}
		to := fmt.Sprintf("/app/watch/%d", w.I("id"))
		if n == 0 {
			return c.Fail(to, "I was looking at the page at this moment. Press again.")
		}
		return c.Go(to, "I listen to this place again.")
	})
	a.Member("POST /app/watch/{id}/address", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		if w.S("kind") != "hook" {
			return platform.ErrNotFound
		}
		token := platform.Token(24)
		if _, err := a.DB.Run("UPDATE watchers SET hook=? WHERE id=?", platform.Hash(token), w.I("id")); err != nil {
			return err
		}
		return e.address(c, w.I("id"), w.S("name"), token)
	})
	a.Member("POST /app/watch/{id}/delete", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		err = e.inTx(func(t tx) error {
			const its = " IN (SELECT id FROM events WHERE watcher_id=?)"
			for _, q := range []string{"DELETE FROM journal WHERE event_id" + its, "DELETE FROM journal WHERE watcher_id=?", "DELETE FROM reminders WHERE event_id" + its, "DELETE FROM lines WHERE event_id" + its, "DELETE FROM lines WHERE id IN (SELECT line_id FROM events v WHERE v.watcher_id=?1 AND NOT EXISTS(SELECT 1 FROM events o WHERE o.line_id=v.line_id AND o.watcher_id<>?1))", "DELETE FROM watchers WHERE id=?"} {
				if _, err := t.Exec(q, w.I("id")); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		c.Audit("watcher.delete", w.S("kind"))
		return c.Go("/app/watch", "Watcher deleted.")
	})

	// recipes
	a.Member("GET /app/watch/{id}/share", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		clean, cut := share(w.S("url"))
		return c.Render("watch_share", Row{"Title": "Share as a recipe", "W": w, "Clean": clean, "Cut": strings.Join(cut, ", "), "HasHeader": w.S("header") != ""})
	})
	a.Member("POST /app/watch/{id}/share", "editor", func(c *platform.Ctx) error {
		w, err := e.one(c, c.ID("id"))
		if err != nil {
			return err
		}
		to := fmt.Sprintf("/app/watch/%d/share", w.I("id"))
		addr := c.F("url")
		if addr != "" {
			if _, err := address(addr); err != nil {
				return c.Fail(to, err.Error())
			}
			if _, cut := share(addr); len(cut) > 0 {
				return c.Fail(to, "Everyone in the workspace can read a recipe. Remove these parts from the address first: "+strings.Join(cut, ", ")+".")
			}
		}
		if c.F("name") == "" || c.F("reason") == "" {
			return c.Fail(to, "Enter a name and a reason.")
		}
		r := Row{"workspace_id": c.WSID(), "created_by": c.UID(), "created_at": platform.Now(), "updated_at": platform.Now(), "name": platform.Trunc(80, c.F("name")), "about": platform.Trunc(500, c.F("about")), "reason": platform.Trunc(300, c.F("reason")), "url": addr, "every": strconv.FormatInt(w.I("every"), 10)}
		for _, k := range []string{"kind", "part", "words", "ignore_words", "path", "op", "want", "repeat"} {
			r[k] = w.S(k)
		}
		id, err := a.DB.Insert("recipes", r)
		if err != nil {
			return err
		}
		c.Audit("recipe.share", r.S("name"))
		return c.Go(fmt.Sprintf("/app/recipes/%d", id), "Shared. Your keys stay with you.")
	})

	// the log
	a.Member("GET /app/why", "viewer", func(c *platform.Ctx) error {
		w, _ := strconv.ParseInt(c.F("watcher"), 10, 64)
		p, _ := strconv.ParseInt(c.F("page"), 10, 64)
		rs := e.log(c.WSID(), c.UID(), w, c.F("show"), max(p, 0))
		more := len(rs) > 50
		return c.Render("why", Row{"Title": "Why log", "Rows": clocked(rs[:min(len(rs), 50)], zone(c.User.S("timezone")), "updated_at"), "Show": c.F("show"), "Watcher": w, "Watchers": e.list(c.WSID(), c.UID()), "More": more, "Next": p + 1})
	})

	// calm rules
	a.Member("GET /app/calm", "viewer", func(c *platform.Ctx) error {
		calm, now := e.calm(c.WSID(), c.UID()), e.now()
		return c.Render("calm", Row{"Title": "Calm rules", "Calm": calm, "Zone": c.User.S("timezone"), "Clock": now.In(calm.Loc).Format("15:04"), "Hush": calm.Hush > now.Unix(), "HushText": said(time.Unix(calm.Hush, 0), now, calm.Loc), "Model": e.model(c.WSID()).Ready()})
	})
	a.Member("POST /app/calm", "viewer", func(c *platform.Ctx) error {
		e.calm(c.WSID(), c.UID())
		for _, k := range []string{"digest_at", "evening"} {
			if _, ok := minutes(c.F(k)); !ok {
				return c.Fail("/app/calm", "Write times like 07:30.")
			}
		}
		from, to := c.F("quiet_from"), c.F("quiet_to")
		if c.F("no_quiet") != "" {
			from, to = "", ""
		} else {
			_, ok1 := minutes(from)
			_, ok2 := minutes(to)
			if !ok1 || !ok2 {
				return c.Fail("/app/calm", "Write times like 07:30.")
			}
		}
		n, err := strconv.ParseInt(c.F("max_day"), 10, 64)
		if err != nil || n < 0 || n > 100 {
			return c.Fail("/app/calm", "The limit must be a number from 0 to 100.")
		}
		if _, err := time.LoadLocation(c.F("timezone")); err != nil || c.F("timezone") == "" || c.F("timezone") == "Local" {
			return c.Fail("/app/calm", "Enter a time zone such as Asia/Dhaka.")
		}
		phrase := 0
		if c.F("phrase") != "" {
			phrase = 1
		}
		_, err = a.DB.Run("UPDATE calm SET quiet_from=?,quiet_to=?,digest_at=?,evening=?,max_day=?,phrase=? WHERE workspace_id=? AND user_id=?", from, to, c.F("digest_at"), c.F("evening"), n, phrase, c.WSID(), c.UID())
		if err != nil {
			return err
		}
		if err := e.move(c.UID(), c.F("timezone")); err != nil {
			return err
		}
		return c.Go("/app/calm", "Saved.")
	})
	a.Member("POST /app/calm/zone", "viewer", func(c *platform.Ctx) error {
		if _, err := time.LoadLocation(c.F("timezone")); err != nil || c.F("timezone") == "" || c.F("timezone") == "Local" {
			return c.Fail("/app", "This time zone is not known.")
		}
		if err := e.move(c.UID(), c.F("timezone")); err != nil {
			return err
		}
		return c.Go("/app", "Your clock is set to "+c.F("timezone")+".")
	})
	a.Member("POST /app/calm/speak", "viewer", func(c *platform.Ctx) error {
		e.calm(c.WSID(), c.UID())
		if _, err := a.DB.Run("UPDATE calm SET hush_until=0 WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID()); err != nil {
			return err
		}
		return c.Go("/app/calm", "The extra pause is over.")
	})
	e.channels()
	a.Mux.HandleFunc("POST /hook/{token}", e.hear)
}

func num(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

// move changes the clock of a person. Date watchers keep their time on the wall.
func (e *engine) move(uid int64, name string) error {
	if e.db.Int("SELECT COUNT(*) FROM users WHERE id=? AND timezone=?", uid, name) > 0 {
		return nil
	}
	if _, err := e.db.Run("UPDATE users SET timezone=? WHERE id=?", name, uid); err != nil {
		return err
	}
	rs, err := e.db.All("SELECT * FROM watchers WHERE user_id=? AND kind='date' AND status='active'", uid)
	for _, r := range rs {
		if t, ok := occurs(zone(name), r.S("due_date"), r.S("due_time"), r.S("repeat"), e.now()); ok {
			_, _ = e.db.Run("UPDATE watchers SET next_at=?,rev=rev+1 WHERE id=?", t.Unix(), r.I("id"))
		}
	}
	return err
}

func (e *engine) form(c *platform.Ctx, w Row, title, to string, problem ...string) error {
	known := false
	for _, k := range Kinds {
		known = known || k == w.S("kind")
	}
	if !known {
		return platform.ErrNotFound
	}
	every := []Row{}
	for _, s := range steps {
		every = append(every, Row{"n": s, "text": rhythm(s)})
	}
	head, _, _ := strings.Cut(e.a.Open(w.S("header")), ":")
	return c.Render("watch_form", Row{"Title": title, "W": w, "To": to, "Every": every, "Ops": look.Ops, "Repeats": Repeats, "HeaderName": head, "HasHeader": w.S("header") != "", "Problem": strings.Join(problem, " "), "Zone": c.User.S("timezone")})
}

func (e *engine) address(c *platform.Ctx, id int64, name, token string) error {
	return c.Render("watch_address", Row{"Title": name, "Id": id, "Address": e.a.Cfg.BaseURL + "/hook/" + token})
}

func (e *engine) channels() {
	a := e.a
	a.Member("GET /app/channels", "viewer", func(c *platform.Ctx) error {
		rs, err := a.DB.All("SELECT id,kind,name,status,error,code,created_at FROM pipes WHERE workspace_id=? AND user_id=? ORDER BY id", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		return c.Render("channels", Row{"Title": "Channels", "Rows": rs, "Public": strings.HasPrefix(a.Cfg.BaseURL, "https://")})
	})
	add := func(c *platform.Ctx, p Row) (int64, error) {
		if a.DB.Int("SELECT COUNT(*) FROM pipes WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID()) >= 5 {
			return 0, fail("Five channels are the limit. Remove one first.")
		}
		p["workspace_id"], p["user_id"], p["slug"], p["created_at"] = c.WSID(), c.UID(), platform.Token(12), platform.Now()
		return a.DB.Insert("pipes", p)
	}
	a.Member("POST /app/channels/telegram", "editor", func(c *platform.Ctx) error {
		token := c.F("token")
		if !tokenRe.MatchString(token) {
			return c.Fail("/app/channels", "This does not look like a bot token. BotFather shows it after you create a bot.")
		}
		if !a.Allow(fmt.Sprintf("bot:%d", c.UID()), 10, time.Hour) {
			return c.Fail("/app/channels", "Too many attempts. Try again in an hour.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM pipes WHERE token_hash=?", platform.Hash(token)) > 0 {
			return c.Fail("/app/channels", "This bot is already connected on this server. Create another one for this thread.")
		}
		var me struct {
			Username string `json:"username"`
		}
		if r := e.bot(c.R.Context(), token, "getMe", Row{}, &me); !r.ok {
			return c.Fail("/app/channels", r.text)
		}
		public, secret := strings.HasPrefix(a.Cfg.BaseURL, "https://"), platform.Token(24)
		polls := 1
		if public {
			polls = 0
		}
		id, err := add(c, Row{"kind": "telegram", "name": "@" + platform.Trunc(60, me.Username), "token": a.Seal(token), "token_hash": platform.Hash(token), "secret": platform.Hash(secret), "code": platform.Token(8), "polls": polls})
		if ue, ok := err.(platform.UserError); ok {
			return c.Fail("/app/channels", ue.Error())
		} else if err != nil {
			return err
		}
		p, _ := a.DB.One("SELECT slug FROM pipes WHERE id=?", id)
		r := sent{}
		if public {
			r = e.bot(c.R.Context(), token, "setWebhook", Row{"url": a.Cfg.BaseURL + "/telegram/" + p.S("slug"), "secret_token": secret, "allowed_updates": []string{"message", "callback_query"}, "drop_pending_updates": true}, nil)
		} else {
			r = e.bot(c.R.Context(), token, "deleteWebhook", Row{"drop_pending_updates": true}, nil)
		}
		if !r.ok {
			_, _ = a.DB.Run("DELETE FROM pipes WHERE id=?", id)
			return c.Fail("/app/channels", r.text)
		}
		c.Audit("channel.add", "telegram")
		return c.Go("/app/channels", "The bot answers. One step is left: link your chat.")
	})
	a.Member("POST /app/channels/web", "editor", func(c *platform.Ctx) error {
		u, err := address(c.F("url"))
		if err != nil {
			return c.Fail("/app/channels", err.Error())
		}
		key := platform.Token(24)
		_, err = add(c, Row{"kind": "web", "name": u.Hostname(), "token": a.Seal(u.String()), "secret": a.Seal(key), "status": "active"})
		if ue, ok := err.(platform.UserError); ok {
			return c.Fail("/app/channels", ue.Error())
		} else if err != nil {
			return err
		}
		c.Audit("channel.add", "web request")
		return c.Render("channel_key", Row{"Title": "Your signing key", "Key": key, "Name": u.Hostname()})
	})
	one := func(c *platform.Ctx) (Row, error) {
		p, err := a.DB.One("SELECT * FROM pipes WHERE id=? AND workspace_id=? AND user_id=?", c.ID("id"), c.WSID(), c.UID())
		if err == nil && p == nil {
			err = platform.ErrNotFound
		}
		return p, err
	}
	a.Member("POST /app/channels/{id}/test", "editor", func(c *platform.Ctx) error {
		p, err := one(c)
		if err != nil {
			return err
		}
		if p.S("status") != "active" {
			return c.Fail("/app/channels", "Link the channel first.")
		}
		if !a.Allow(fmt.Sprintf("test:%d", c.UID()), 6, time.Minute) {
			return c.Fail("/app/channels", "That was a lot of tests. Wait a minute.")
		}
		s := Row{"kind": "reply", "title": "This is a test from Elbow. The channel works.", "chat": p.S("chat"), "token": p.S("token"), "secret": p.S("secret"), "line": int64(0), "created_at": platform.Now(), "workspace_id": c.WSID(), "user_id": c.UID()}
		r := sent{}
		if p.S("kind") == "telegram" {
			r = e.telegram(c.R.Context(), s)
		} else {
			r = e.web(c.R.Context(), s)
		}
		_, _ = a.DB.Run("UPDATE pipes SET error=? WHERE id=?", r.text, p.I("id"))
		if !r.ok {
			return c.Fail("/app/channels", r.text)
		}
		return c.Go("/app/channels", "The test message was accepted.")
	})
	a.Member("POST /app/channels/{id}/delete", "editor", func(c *platform.Ctx) error {
		p, err := one(c)
		if err != nil {
			return err
		}
		if p.S("kind") == "telegram" && p.I("polls") == 0 {
			e.bot(c.R.Context(), a.Open(p.S("token")), "deleteWebhook", Row{}, nil)
		}
		if _, err := a.DB.Run("DELETE FROM pipes WHERE id=?", p.I("id")); err != nil {
			return err
		}
		c.Audit("channel.delete", p.S("kind"))
		return c.Go("/app/channels", "Channel removed.")
	})
	a.Mux.HandleFunc("POST /telegram/{slug}", func(w http.ResponseWriter, r *http.Request) {
		p, _ := a.DB.One("SELECT id,secret FROM pipes WHERE slug=? AND kind='telegram' AND polls=0", r.PathValue("slug"))
		if got := platform.Hash(r.Header.Get("X-Telegram-Bot-Api-Secret-Token")); p == nil || subtle.ConstantTimeCompare([]byte(got), []byte(p.S("secret"))) != 1 {
			w.WriteHeader(403)
			return
		}
		var u update
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&u); err != nil {
			w.WriteHeader(400)
			return
		}
		e.receive(r.Context(), p.I("id"), u)
		w.WriteHeader(200)
	})
}
