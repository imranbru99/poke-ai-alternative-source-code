package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

// later label: after the evening time, “tonight” means tomorrow.
func (c Calm) tonight(now time.Time) (string, time.Time) {
	min, ok := minutes(c.Evening)
	if !ok {
		min = 19 * 60
	}
	if t := at(c.Loc, now.In(c.Loc), min); t.After(now.Add(10 * time.Minute)) {
		return "Remind me tonight", t
	}
	l := now.In(c.Loc)
	return "Remind me tomorrow evening", at(c.Loc, time.Date(l.Year(), l.Month(), l.Day()+1, 12, 0, 0, 0, c.Loc), min)
}

var steps = []int64{15, 30, 60, 180, 360, 720, 1440, 10080}

func rhythm(m int64) string {
	switch {
	case m == 10080:
		return "once a week"
	case m == 1440:
		return "once a day"
	case m == 60:
		return "every hour"
	case m > 60 && m%60 == 0:
		return fmt.Sprintf("every %d hours", m/60)
	}
	return fmt.Sprintf("every %d minutes", m)
}

// answer carries out what a person pressed under a message. pipe is the channel it came from, 0 for the web.
func (e *engine) answer(ws, uid, id int64, what string, pipe int64) (string, error) {
	ev, err := e.db.One("SELECT * FROM events WHERE id=? AND workspace_id=? AND user_id=?", id, ws, uid)
	if err != nil {
		return "", err
	}
	if ev == nil || ev.S("state") != "told" {
		return "", platform.ErrNotFound
	}
	c, now := e.calm(ws, uid), e.now()
	label, text := "", ""
	err = e.inTx(func(t tx) error {
		wid := ev.I("watcher_id")
		name, kind, mode, status, every := "", "", "", "", int64(0)
		if err := t.QueryRow("SELECT name,kind,mode,status,every FROM watchers WHERE id=?", wid).Scan(&name, &kind, &mode, &status, &every); err != nil {
			return platform.ErrNotFound
		}
		switch what {
		case "tonight":
			var when time.Time
			label, when = c.tonight(now)
			when = c.Opens(when)
			if t.one("SELECT COUNT(*) FROM reminders WHERE event_id=? AND done=0", id) > 0 {
				text = "The reminder is already set."
				break
			}
			if _, err := t.Exec("INSERT INTO reminders(workspace_id,user_id,event_id,text,due_at,created_at) VALUES(?,?,?,?,?,?)", ws, uid, id, ev.S("title"), when.Unix(), now.Unix()); err != nil {
				return err
			}
			text = "I remind you " + said(when, now, c.Loc) + "."
		case "less":
			label = "Less of this"
			up := every
			for _, s := range steps {
				if s > every {
					up = s
					break
				}
			}
			switch {
			case status == "stopped" || status == "done":
				text = "“" + name + "” does not run any more."
			case mode == "nudge":
				mode = "digest"
				text = "From now on “" + name + "” only appears in your daily summary at " + c.Digest + "."
			case kind != "date" && kind != "hook" && up > every:
				text = "I now look at “" + name + "” " + rhythm(up) + ", and it stays in the daily summary."
				every = up
			default:
				text = "“" + name + "” is already as quiet as it gets. Press stop to end it."
			}
			if _, err := t.Exec("UPDATE watchers SET mode=?,every=?,next_at=CASE WHEN kind IN ('date','hook') THEN next_at ELSE MAX(next_at,last_at+?*60) END WHERE id=?", mode, every, every, wid); err != nil {
				return err
			}
		case "stop":
			label = "Stop"
			text = "I stopped “" + name + "”. You can start it again on its page."
			if status == "stopped" {
				text = "“" + name + "” was already stopped."
			}
			if _, err := t.Exec("UPDATE watchers SET status='stopped',rev=rev+1 WHERE id=?", wid); err != nil {
				return err
			}
		default:
			return platform.ErrNotFound
		}
		if _, err := t.Exec("UPDATE events SET answer=? WHERE id=?", what, id); err != nil {
			return err
		}
		if err := note(t, ev, wid, id, "answer", "You pressed “"+label+"”. "+text); err != nil {
			return err
		}
		return e.talk(t, ev, label, text, pipe)
	})
	if err == nil {
		e.touch(uid)
	}
	return text, err
}

// talk writes a person's words and the reply into the thread. The reply goes back to the channel it came from.
func (e *engine) talk(t tx, o Row, me, reply string, pipe int64) error {
	if _, err := line(t, o, "me", me, "", 0, -1); err != nil {
		return err
	}
	if pipe == 0 {
		pipe = -1
	}
	_, err := line(t, o, "reply", reply, "", 0, pipe)
	return err
}

const help = "I understand a few plain sentences:\n“Remind me tomorrow at 9 to call Anna”\n“Watch https://example.com/tickets every 3 hours for balcony”\n“Quiet for 2 hours” or “Quiet until 14:00”, and “Speak again”\n“What are you watching?” and “Why?”"

// say answers a sentence in the thread.
func (e *engine) say(ws, uid int64, role string, s string, pipe int64) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", platform.UserError("Write something first.")
	}
	if len([]rune(s)) > 600 {
		return "", platform.UserError("Please keep it under 600 characters.")
	}
	if !e.a.Allow(fmt.Sprintf("say:%d", uid), 30, time.Minute) {
		return "", platform.UserError("That was a lot at once. Try again in a minute.")
	}
	c, now, o := e.calm(ws, uid), e.now(), Row{"workspace_id": ws, "user_id": uid}
	a, reply := understand(s, now, c), help
	var then func(tx) error
	created := int64(0)
	switch a.Do {
	case "remind":
		if e.db.Int("SELECT COUNT(*) FROM reminders WHERE workspace_id=? AND user_id=? AND done=0", ws, uid) >= 200 {
			reply = "You already have 200 open reminders. That is my limit."
			break
		}
		at := c.Opens(a.At)
		reply = "I remind you " + said(at, now, c.Loc) + ": " + a.Text
		if at.Sub(a.At) > time.Minute {
			reply = "That is in your quiet time, so I remind you " + said(at, now, c.Loc) + ": " + a.Text
		}
		then = func(t tx) error {
			_, err := t.Exec("INSERT INTO reminders(workspace_id,user_id,text,due_at,created_at) VALUES(?,?,?,?,?)", ws, uid, a.Text, at.Unix(), now.Unix())
			return err
		}
	case "when":
		reply = "When, and about what? For example: “Remind me tomorrow at 9 to call Anna” or “Remind me in 20 minutes to check the oven”."
	case "quiet":
		reply = "I stay quiet and speak again " + said(c.with(a.At).Opens(a.At), now, c.Loc) + ". Urgent watchers may still reach you."
		then = func(t tx) error {
			_, err := t.Exec("UPDATE calm SET hush_until=? WHERE workspace_id=? AND user_id=?", a.At.Unix(), ws, uid)
			return err
		}
	case "speak":
		reply = "I am back."
		if c.Hush = 0; c.Quiet(now) {
			reply = "The extra pause is over. Your quiet hours still last until " + c.To + "."
		}
		then = func(t tx) error {
			_, err := t.Exec("UPDATE calm SET hush_until=0 WHERE workspace_id=? AND user_id=?", ws, uid)
			return err
		}
	case "list":
		rs, _ := e.db.All("SELECT name,kind,every,mode,error FROM watchers WHERE workspace_id=? AND user_id=? AND status='active' ORDER BY name LIMIT 40", ws, uid)
		out := []string{}
		for _, r := range rs {
			l := "• " + r.S("name")
			if r.S("kind") != "date" && r.S("kind") != "hook" {
				l += ", " + rhythm(r.I("every"))
			}
			if r.S("mode") == "digest" {
				l += ", in the summary"
			}
			if r.S("error") != "" {
				l += ", has a problem"
			}
			out = append(out, l)
		}
		if reply = "I am watching:\n" + strings.Join(out, "\n"); len(out) == 0 {
			reply = "Nothing at the moment. Send me an address, or open Recipes."
		}
	case "why":
		rs, _ := e.db.All("SELECT j.text,j.updated_at,w.name FROM journal j LEFT JOIN watchers w ON w.id=j.watcher_id WHERE j.workspace_id=? AND j.user_id=? AND j.what IN ('told','held','digest','dropped') ORDER BY j.id DESC LIMIT 5", ws, uid)
		out := []string{}
		for _, r := range rs {
			out = append(out, time.Unix(r.I("updated_at"), 0).In(c.Loc).Format("15:04")+" "+r.S("name")+": "+r.S("text"))
		}
		if reply = "My last decisions:\n" + strings.Join(out, "\n"); len(out) == 0 {
			reply = "I have not had to decide anything yet."
		}
	case "watch":
		if role == "viewer" {
			reply = "With the viewer role you can read recipes, but not start watchers. Ask a manager for the editor role."
			break
		}
		every := steps[len(steps)-1]
		for _, s := range steps {
			if s >= int64(a.Every) {
				every = s
				break
			}
		}
		u, err := address(a.URL)
		if err != nil {
			reply = err.Error()
			break
		}
		w := Row{"kind": "page", "url": a.URL, "name": strings.TrimPrefix(u.Hostname(), "www."), "words": a.Words, "every": every, "reason": "You asked me to watch this page.", "op": "changes", "repeat": "once", "max_day": int64(3)}
		if a.Words != "" {
			w["reason"] = "You asked me to tell you about: " + a.Words
		}
		id, err := e.create(ws, uid, w)
		if err != nil {
			ue, ok := err.(platform.UserError)
			if !ok {
				return "", err
			}
			reply = ue.Error()
			break
		}
		created = id
		reply = "I look at " + w.S("name") + " " + rhythm(every) + " and tell you when the text changes."
		if a.Words != "" {
			reply = "I look at " + w.S("name") + " " + rhythm(every) + " and tell you when a change is about: " + a.Words + "."
		}
	}
	err := e.inTx(func(t tx) error {
		if then != nil {
			if err := then(t); err != nil {
				return err
			}
		}
		return e.talk(t, o, s, reply, pipe)
	})
	if err != nil {
		return "", err
	}
	e.touch(uid)
	if created > 0 {
		guard(func() { _, _ = e.look(context.Background(), created) })
	}
	return reply, nil
}

func (c Calm) with(t time.Time) Calm { c.Hush = t.Unix(); return c }
