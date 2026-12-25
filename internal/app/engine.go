package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/look"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

// engine looks, decides and speaks.
type engine struct {
	a      *platform.App
	db     *platform.DB
	ask    *client
	bots   string // address of the Telegram Bot API
	looks  chan struct{}
	posts  chan struct{}
	doing  sync.Map // events that are being decided
	polled sync.Map // bots that are being asked for messages
	now    func() time.Time
}

const alive = " JOIN members m ON m.workspace_id=w.workspace_id AND m.user_id=w.user_id JOIN users u ON u.id=w.user_id AND u.status='active' JOIN workspaces s ON s.id=w.workspace_id AND s.status='active' "

func (e *engine) start(ctx context.Context) {
	// A message that was on its way when the server stopped: web requests carry a number and may be repeated,
	// a chat message may not, because nobody can tell whether it arrived.
	_, _ = e.db.Run("UPDATE sends SET status=CASE WHEN (SELECT kind FROM pipes WHERE id=pipe_id)='web' THEN 'queued' ELSE 'unsure' END WHERE status='sending'")
	_, _ = e.db.Run("UPDATE watchers SET busy_until=0")
	e.a.Every(ctx, time.Second, e.due)
	e.a.Every(ctx, time.Second, e.post)
	e.a.Every(ctx, 2*time.Second, e.sweep)
	e.a.Every(ctx, 3*time.Second, e.release)
	e.a.Every(ctx, 3*time.Second, e.digests)
	e.a.Every(ctx, 2*time.Second, e.remind)
	e.a.Every(ctx, 4*time.Second, e.poll)
	e.a.Every(ctx, time.Hour, e.tidy)
}

// guard runs fn in the background and survives a panic.
func guard(fn func()) {
	go func() {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("background task", "value", v)
			}
		}()
		fn()
	}()
}

// due starts the looks whose time has come.
func (e *engine) due(ctx context.Context) {
	now := e.now().Unix()
	rs, err := e.db.All("SELECT w.id FROM watchers w"+alive+"WHERE w.status='active' AND w.kind<>'hook' AND w.next_at<=? AND w.busy_until<? ORDER BY w.next_at LIMIT 20", now, now)
	if err != nil {
		return
	}
	for _, r := range rs {
		select {
		case e.looks <- struct{}{}:
		default:
			return
		}
		guard(func() {
			defer func() { <-e.looks }()
			_, _ = e.look(ctx, r.I("id"))
		})
	}
}

var errBusy = platform.UserError("I am looking at it right now.")

// look visits one watcher and returns what happened in words.
func (e *engine) look(ctx context.Context, id int64) (string, error) {
	now := e.now()
	n, err := e.db.Changed("UPDATE watchers SET busy_until=? WHERE id=? AND status='active' AND busy_until<?", now.Add(2*time.Minute).Unix(), id, now.Unix())
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", errBusy
	}
	defer func() { _, _ = e.db.Run("UPDATE watchers SET busy_until=0 WHERE id=?", id) }()
	w, err := e.db.One("SELECT * FROM watchers WHERE id=?", id)
	if err != nil || w == nil {
		return "", platform.ErrNotFound
	}
	if w.S("kind") == "date" {
		return e.ring(w, now)
	}
	every := time.Duration(w.I("every")) * time.Minute
	wait := func(until time.Time) {
		_, _ = e.db.Run("UPDATE watchers SET next_at=? WHERE id=? AND rev=?", until.Unix(), id, w.I("rev"))
	}
	if err := e.a.Spend(w.I("workspace_id"), "looks", 1); err != nil {
		wait(now.Add(max(every, 6*time.Hour)))
		text := "I did not look: " + err.Error()
		_ = e.inTx(func(t tx) error { return note(t, w, id, 0, "look", text) })
		return text, nil
	}
	head := ""
	if v := w.S("header"); v != "" {
		if head = e.a.Open(v); head == "" {
			return e.failed(w, now, trouble{text: "the stored key could not be opened. Enter it again"})
		}
	}
	g, err := e.ask.get(ctx, w, head)
	var l later
	if errors.As(err, &l) {
		e.a.Meter(w.I("workspace_id"), "looks", -1)
		if w.I("next_at") < l.At.Unix() {
			wait(l.At)
		}
		return "This address was asked a moment ago. I look again " + said(l.At.Add(time.Minute), now, e.calm(w.I("workspace_id"), w.I("user_id")).Loc) + ".", nil
	}
	if err != nil {
		return e.failed(w, now, err)
	}
	if g.Same {
		return e.save(w, now, w.S("state"), g, look.Outcome{Why: "Nothing changed (the site said so)."}, found{})
	}
	out, f, state, err := e.compare(w, g, now)
	if err != nil {
		return e.failed(w, now, err)
	}
	return e.save(w, now, state, g, out, f)
}

// found is the content of a message before anyone decided about it.
type found struct {
	Key, Title, Link string
	Facts            any
}

// lists replaces @names by the words of shared word lists.
func (e *engine) lists(ws int64, s string) string {
	out := []string{}
	for _, x := range strings.Split(s, ",") {
		x = strings.TrimSpace(x)
		if n, ok := strings.CutPrefix(x, "@"); ok {
			r, _ := e.db.One("SELECT words FROM wordlists WHERE workspace_id=? AND LOWER(name)=LOWER(?)", ws, n)
			if x = r.S("words"); r == nil {
				continue
			}
		}
		out = append(out, strings.ReplaceAll(x, "\n", ","))
	}
	return strings.Join(out, ",")
}

// compare reads an answer and holds it against what is remembered.
func (e *engine) compare(w Row, g got, now time.Time) (out look.Outcome, f found, state string, err error) {
	words, ignore := e.lists(w.I("workspace_id"), w.S("words")), e.lists(w.I("workspace_id"), w.S("ignore_words"))
	if len(look.Words(w.S("words"))) > 0 && len(look.Words(words)) == 0 {
		return out, f, "", trouble{text: "the word list “" + w.S("words") + "” is empty or gone"}
	}
	f.Title, f.Link = w.S("name"), w.S("url")
	pack := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	switch w.S("kind") {
	case "page":
		st := look.PageState{}
		_ = json.Unmarshal([]byte(w.S("state")), &st)
		p, err := look.Read(g.Body, g.Type, w.S("part"))
		if err != nil {
			return out, f, "", trouble{text: err.Error()}
		}
		if len(p.Lines) == 0 {
			return out, f, "", trouble{text: "the page has no text that I can read. It may be built by scripts in the browser"}
		}
		out = look.Compare(&st, p, look.Rules{Words: words, Ignore: ignore, Exact: w.S("part") != ""}, now.Unix())
		f.Facts = out.Hunks
		return out, f, pack(st), nil
	case "feed":
		st := look.FeedState{}
		_ = json.Unmarshal([]byte(w.S("state")), &st)
		_, items, err := look.Feed(g.Body, g.Final)
		if err != nil {
			return out, f, "", trouble{text: err.Error()}
		}
		fresh, why := look.News(&st, items, words, ignore)
		out = look.Outcome{Told: len(fresh) > 0, Why: why}
		if len(fresh) == 1 {
			f.Title = fresh[0].Title
			if fresh[0].Link != "" {
				f.Link = fresh[0].Link
			}
		} else if len(fresh) > 1 {
			f.Title = strconv.Itoa(len(fresh)) + " new in " + w.S("name")
		}
		f.Facts = fresh[:min(len(fresh), 10)]
		return out, f, pack(st), nil
	case "json":
		v, err := look.Parse(g.Body)
		if err != nil {
			return out, f, "", trouble{text: err.Error()}
		}
		return e.value(w, v, f)
	}
	return out, f, "", trouble{text: "I do not know how to watch this"}
}

func (e *engine) value(w Row, v any, f found) (look.Outcome, found, string, error) {
	cur, ok := look.Get(v, w.S("path"))
	if !ok {
		return look.Outcome{}, f, "", trouble{text: "there is no value at “" + w.S("path") + "”. I can see: " + platform.Trunc(200, strings.Join(look.Paths(v, 12), ", "))}
	}
	st := look.ValueState{}
	_ = json.Unmarshal([]byte(w.S("state")), &st)
	out, err := look.Test(&st, w.S("op"), w.S("want"), cur)
	if err != nil {
		return out, f, "", trouble{text: err.Error()}
	}
	b, _ := json.Marshal(st)
	f.Facts = out.Hunks
	return out, f, string(b), nil
}

// save stores the new state and the event in one step, so that a change is found exactly once, also when the server stops in between.
func (e *engine) save(w Row, now time.Time, state string, g got, out look.Outcome, f found) (string, error) {
	id, ev := w.I("id"), int64(0)
	next := now.Add(time.Duration(w.I("every")) * time.Minute)
	if w.S("kind") == "page" && w.S("state") == "" { // a second look soon after the first finds out what changes by itself
		next = now.Add(max(e.ask.gap+time.Second, time.Second))
	}
	err := e.inTx(func(t tx) error {
		n, err := t.do("UPDATE watchers SET state=?,etag=?,modified=?,last_at=?,next_at=?,fails=0,error='',seq=seq+1 WHERE id=? AND rev=? AND status='active'", state, g.Etag, g.Modified, now.Unix(), next.Unix(), id, w.I("rev"))
		if err != nil {
			return err
		}
		if n == 0 {
			return platform.UserError("The watcher was changed while I looked. I look again with the new settings.")
		}
		if out.Muted != "" {
			if err := note(t, w, id, 0, "muted", "This place changes all the time, so I ignore it from now on: “"+out.Muted+"”"); err != nil {
				return err
			}
		}
		if !out.Told {
			return note(t, w, id, 0, "look", out.Why)
		}
		if f.Key == "" {
			f.Key = "n" + strconv.FormatInt(w.I("seq")+1, 10)
		}
		ev, err = event(t, w, f, out.Why)
		return err
	})
	if err != nil {
		return "", err
	}
	if ev > 0 {
		e.decide(ev)
		r, _ := e.db.One("SELECT why FROM events WHERE id=?", ev)
		return out.Why + " " + r.S("why"), nil
	}
	return out.Why, nil
}

// event records something worth deciding about. A key that is known gives 0.
func event(t tx, w Row, f found, why string) (int64, error) {
	b, err := json.Marshal(f.Facts)
	if err != nil {
		return 0, err
	}
	n, err := t.do("INSERT INTO events(workspace_id,user_id,watcher_id,key,title,facts,link,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(watcher_id,key) DO NOTHING", w.I("workspace_id"), w.I("user_id"), w.I("id"), f.Key, platform.Trunc(300, f.Title), string(b), f.Link, platform.Now())
	if err != nil || n == 0 {
		return 0, err
	}
	id := t.one("SELECT id FROM events WHERE watcher_id=? AND key=?", w.I("id"), f.Key)
	return id, note(t, w, w.I("id"), id, "found", why)
}

// failed remembers a problem, waits longer each time and speaks about it once.
func (e *engine) failed(w Row, now time.Time, err error) (string, error) {
	text := err.Error()
	var t0 trouble
	if !errors.As(err, &t0) {
		slog.Error("look", "watcher", w.I("id"), "error", err)
		text = "something went wrong on this server"
	}
	fails := w.I("fails") + 1
	wait := max(time.Duration(w.I("every"))*time.Minute, t0.Wait, min(10*time.Minute<<min(fails-1, 8), 24*time.Hour))
	ev := int64(0)
	err = e.inTx(func(t tx) error {
		n, err := t.do("UPDATE watchers SET fails=?,error=?,last_at=?,next_at=? WHERE id=? AND rev=? AND status='active'", fails, platform.Trunc(300, text), now.Unix(), now.Add(wait).Unix(), w.I("id"), w.I("rev"))
		if err != nil || n == 0 {
			return err
		}
		if err := note(t, w, w.I("id"), 0, "look", "It did not work: "+text+"."); err != nil || fails != 5 {
			return err
		}
		ev, err = event(t, w, found{Key: "trouble" + strconv.FormatInt(w.I("seq"), 10), Title: "I cannot check “" + w.S("name") + "” at the moment", Link: w.S("url"), Facts: []look.Hunk{{After: []string{strings.ToUpper(text[:1]) + text[1:] + ". I keep trying, but less often."}}}}, "Five looks in a row did not work.")
		return err
	})
	if ev > 0 {
		e.decide(ev)
	}
	return "It did not work: " + text + ".", err
}

// ring handles a date watcher.
func (e *engine) ring(w Row, now time.Time) (string, error) {
	c := e.calm(w.I("workspace_id"), w.I("user_id"))
	due := time.Unix(w.I("next_at"), 0)
	if w.I("next_at") == 0 || due.After(now) {
		return "The date has not come yet.", nil
	}
	next, more := occurs(c.Loc, w.S("due_date"), w.S("due_time"), w.S("repeat"), now)
	status := "active"
	if !more {
		status = "done"
	}
	ev := int64(0)
	err := e.inTx(func(t tx) error {
		n, err := t.do("UPDATE watchers SET next_at=?,status=?,last_at=?,seq=seq+1 WHERE id=? AND rev=? AND next_at=?", next.Unix(), status, now.Unix(), w.I("id"), w.I("rev"), w.I("next_at"))
		if err != nil || n == 0 {
			return err
		}
		ev, err = event(t, w, found{Key: "d" + due.In(c.Loc).Format("2006-01-02T15:04"), Title: w.S("name"), Facts: []look.Hunk{}}, "The date came: "+due.In(c.Loc).Format("Monday, 2 January 2006, 15:04")+".")
		return err
	})
	if ev > 0 {
		e.decide(ev)
	}
	return "The date came.", err
}

// sweep decides about events that were found but not decided, for example because the server stopped.
func (e *engine) sweep(context.Context) {
	rs, _ := e.db.All("SELECT id FROM events WHERE state='new' ORDER BY id LIMIT 50")
	for _, r := range rs {
		if _, busy := e.doing.Load(r.I("id")); !busy {
			guard(func() { e.decide(r.I("id")) })
		}
	}
}

// decide applies the calm rules to one event. The rules run in one transaction, so a burst cannot pass a limit.
func (e *engine) decide(id int64) {
	if _, busy := e.doing.LoadOrStore(id, true); busy {
		return
	}
	defer e.doing.Delete(id)
	ev, _ := e.db.One("SELECT * FROM events WHERE id=? AND state='new'", id)
	if ev == nil {
		return
	}
	w, _ := e.db.One("SELECT * FROM watchers WHERE id=?", ev.I("watcher_id"))
	if w == nil {
		return
	}
	c := e.calm(ev.I("workspace_id"), ev.I("user_id"))
	body, worth, slip := "", 0, ""
	if c.Phrase && w.S("status") != "stopped" && !strings.HasPrefix(ev.S("key"), "trouble") {
		body, worth, slip = e.phrase(ev, w)
	}
	now := e.now()
	err := e.inTx(func(t tx) error {
		status, mode, urgent := "", "", int64(0)
		if err := t.QueryRow("SELECT status,mode,urgent FROM watchers WHERE id=?", w.I("id")).Scan(&status, &mode, &urgent); err != nil {
			return err
		}
		day := c.Day(now).Unix()
		state, why := "told", "I told you at once."
		mine := t.one("SELECT COUNT(*) FROM events v JOIN lines l ON l.id=v.line_id AND l.kind='nudge' WHERE v.watcher_id=? AND l.created_at>=?", w.I("id"), day)
		all := t.one("SELECT COUNT(*) FROM lines WHERE workspace_id=? AND user_id=? AND kind IN ('nudge','bundle') AND created_at>=?", ev.I("workspace_id"), ev.I("user_id"), day)
		switch {
		case status == "paused" || status == "stopped":
			state, why = "dropped", "I said nothing, because the watcher is "+status+"."
		case mode == "digest":
			state, why = "digest", "It waits for the daily summary, because you wanted less of this."
		case worth > 0 && worth <= 2 && urgent == 0:
			state, why = "digest", fmt.Sprintf("It waits for the daily summary, because the model rated it %d of 5 for your reason.", worth)
		case mine >= w.I("max_day"):
			state, why = "digest", fmt.Sprintf("It waits for the daily summary, because this watcher may speak %d times a day.", w.I("max_day"))
		case all >= c.Max:
			state, why = "digest", fmt.Sprintf("It waits for the daily summary, because your limit of %d messages a day is reached.", c.Max)
		case c.Quiet(now) && urgent == 0:
			state, why = "held", "It waits for the end of your quiet time, "+said(c.Opens(now), now, c.Loc)+"."
		case c.Quiet(now):
			why = "I told you during your quiet time, because the watcher is urgent."
		}
		if slip != "" {
			if err := note(t, ev, w.I("id"), id, "model", slip); err != nil {
				return err
			}
		}
		n, err := t.do("UPDATE events SET state=?,why=?,body=? WHERE id=? AND state='new'", state, why, body, id)
		if err != nil || n == 0 {
			return err
		}
		if state == "told" {
			l, err := line(t, ev, "nudge", ev.S("title"), body, id, 0)
			if err != nil {
				return err
			}
			if _, err = t.Exec("UPDATE events SET line_id=? WHERE id=?", l, id); err != nil {
				return err
			}
		}
		return note(t, ev, w.I("id"), id, state, why)
	})
	if err != nil {
		slog.Error("decide", "event", id, "error", err)
		return
	}
	e.touch(ev.I("user_id"))
}

// touch tells open pages of a person to refresh.
func (e *engine) touch(uid int64) { e.a.Hub.Publish(fmt.Sprintf("user:%d", uid), "thread", Row{}) }

// waiting returns people who have events in a state.
func (e *engine) waiting(state string) []Row {
	rs, _ := e.db.All("SELECT DISTINCT w.workspace_id,w.user_id FROM events w"+alive+"WHERE w.state=?", state)
	return rs
}

// gather puts several waiting events into one message.
func (e *engine) gather(o Row, state, kind string, before int64, title func(int64) string) {
	err := e.inTx(func(t tx) error {
		ws, uid := o.I("workspace_id"), o.I("user_id")
		// what a stopped watcher left behind is not worth a message
		if _, err := t.Exec("UPDATE events SET state='dropped',why='I said nothing, because you stopped the watcher.' WHERE workspace_id=? AND user_id=? AND state=? AND watcher_id IN (SELECT id FROM watchers WHERE status='stopped')", ws, uid, state); err != nil {
			return err
		}
		n := t.one("SELECT COUNT(*) FROM events WHERE workspace_id=? AND user_id=? AND state=? AND created_at<?", ws, uid, state, before)
		if n == 0 {
			return nil
		}
		if n == 1 && kind == "bundle" {
			kind = "nudge"
		}
		id, t1 := t.one("SELECT MIN(id) FROM events WHERE workspace_id=? AND user_id=? AND state=? AND created_at<?", ws, uid, state, before), title(n)
		body := ""
		if kind == "nudge" {
			if err := t.QueryRow("SELECT title,body FROM events WHERE id=?", id).Scan(&t1, &body); err != nil {
				return err
			}
		} else {
			id = 0
		}
		l, err := line(t, o, kind, t1, body, id, 0)
		if err != nil {
			return err
		}
		if _, err = t.Exec("INSERT INTO journal(workspace_id,user_id,watcher_id,event_id,what,text,created_at,updated_at) SELECT workspace_id,user_id,watcher_id,id,'told',?,?,? FROM events WHERE workspace_id=? AND user_id=? AND state=? AND created_at<?", map[bool]string{true: "I told you after your quiet time.", false: "I told you in the daily summary."}[state == "held"], platform.Now(), platform.Now(), ws, uid, state, before); err != nil {
			return err
		}
		_, err = t.Exec("UPDATE events SET state='told',line_id=? WHERE workspace_id=? AND user_id=? AND state=? AND created_at<?", l, ws, uid, state, before)
		return err
	})
	if err != nil {
		slog.Error("gather", "error", err)
		return
	}
	e.touch(o.I("user_id"))
}

// release speaks after quiet time: one message, however much happened.
func (e *engine) release(context.Context) {
	now := e.now()
	for _, o := range e.waiting("held") {
		if c := e.calm(o.I("workspace_id"), o.I("user_id")); !c.Quiet(now) {
			e.gather(o, "held", "bundle", now.Unix()+1, func(n int64) string { return fmt.Sprintf("While it was quiet: %d things", n) })
		}
	}
}

// digests sends the daily summary. It holds what was found before the chosen time, and it is not sent when there is nothing.
func (e *engine) digests(context.Context) {
	now := e.now()
	for _, o := range e.waiting("digest") {
		c := e.calm(o.I("workspace_id"), o.I("user_id"))
		min, ok := minutes(c.Digest)
		if !ok {
			min = 17*60 + 30
		}
		if cut := at(c.Loc, now.In(c.Loc), min); c.Quiet(now) {
			continue
		} else if cut.After(now) {
			e.summary(o, cut.AddDate(0, 0, -1))
		} else {
			e.summary(o, cut)
		}
	}
}

func (e *engine) summary(o Row, cut time.Time) {
	if e.db.Int("SELECT COUNT(*) FROM events WHERE workspace_id=? AND user_id=? AND state='digest' AND created_at<?", o.I("workspace_id"), o.I("user_id"), cut.Unix()) == 0 {
		return
	}
	e.gather(o, "digest", "digest", cut.Unix(), func(n int64) string {
		if n == 1 {
			return "Your summary: one thing that could wait"
		}
		return fmt.Sprintf("Your summary: %d things that could wait", n)
	})
}

// remind sends reminders that are due.
func (e *engine) remind(context.Context) {
	now := e.now()
	rs, _ := e.db.All("SELECT w.* FROM reminders w"+alive+"WHERE w.done=0 AND w.due_at<=? LIMIT 50", now.Unix())
	for _, r := range rs {
		c := e.calm(r.I("workspace_id"), r.I("user_id"))
		if c.Quiet(now) {
			_, _ = e.db.Run("UPDATE reminders SET due_at=? WHERE id=?", c.Opens(now).Unix(), r.I("id"))
			continue
		}
		err := e.inTx(func(t tx) error {
			n, err := t.do("UPDATE reminders SET done=1 WHERE id=? AND done=0", r.I("id"))
			if err != nil || n == 0 {
				return err
			}
			_, err = line(t, r, "reminder", r.S("text"), "", r.I("event_id"), 0)
			return err
		})
		if err != nil {
			slog.Error("remind", "error", err)
		}
		e.touch(r.I("user_id"))
	}
}

// tidy forgets old details.
func (e *engine) tidy(context.Context) {
	old := e.now().AddDate(0, 0, -90).Unix()
	for _, q := range []string{"DELETE FROM journal WHERE updated_at<?", "DELETE FROM events WHERE created_at<? AND state IN ('told','dropped')", "DELETE FROM lines WHERE created_at<?", "DELETE FROM reminders WHERE done=1 AND due_at<?", "DELETE FROM addresses WHERE last_at<?"} {
		if _, err := e.db.Run(q, old); err != nil {
			slog.Error("tidy", "error", err)
		}
	}
}
