package app

import (
	"encoding/json"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/look"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

// Seed fills the demo workspace. All addresses end in .example, a name that never exists.
func Seed(a *platform.App, ws, owner int64) error {
	e := newEngine(a)
	now := time.Now()
	ago := func(d time.Duration) int64 { return now.Add(-d).Unix() }
	// the next 19:00, as the demo thread says
	day := now.UTC()
	evening := time.Date(day.Year(), day.Month(), day.Day(), 19, 0, 0, 0, time.UTC)
	if !evening.After(now) {
		evening = evening.AddDate(0, 0, 1)
	}
	e.calm(ws, owner)
	if _, err := a.DB.Run("UPDATE calm SET quiet_from='',quiet_to='',max_day=6 WHERE user_id=?", owner); err != nil {
		return err
	}
	for _, r := range [][]string{
		{"Ticket sale opens", "Watches the page of a venue and speaks up when tickets are mentioned.", "page", "", "main", "tickets, on sale, presale", "", "", "changes", "", "I want seats before they are gone", "180"},
		{"Price drops below", "One number from a shop or a bank that answers with JSON.", "json", "", "", "", "", "price", "below", "100", "Then it is worth buying", "360"},
		{"New release notes", "Tells you about new versions of the tools that you depend on.", "feed", "https://releases.example/feed.xml", "", "@releases", "beta, nightly", "", "changes", "", "We have to plan the update", "720"},
		{"Backup finished", "Your backup script sends one request. You hear about it when it reports a problem.", "hook", "", "", "failed, error, warning", "", "", "changes", "", "A broken backup cannot wait", "60"},
		{"Bin night", "A friendly reminder that comes back every week.", "date", "", "", "", "", "", "changes", "", "The truck comes early", "1440"},
	} {
		rec := Row{"workspace_id": ws, "created_by": owner, "created_at": ago(200 * time.Hour), "updated_at": ago(200 * time.Hour), "repeat": "once"}
		for i, k := range []string{"name", "about", "kind", "url", "part", "words", "ignore_words", "path", "op", "want", "reason", "every"} {
			rec[k] = r[i]
		}
		if r[2] == "date" {
			rec["repeat"] = "weekly"
		}
		if _, err := a.DB.Insert("recipes", rec); err != nil {
			return err
		}
	}
	for _, r := range [][2]string{{"releases", "release, version, security, breaking change"}, {"counters", "visitors, views, people online, cookies"}} {
		if _, err := a.DB.Insert("wordlists", Row{"workspace_id": ws, "created_by": owner, "created_at": ago(150 * time.Hour), "updated_at": ago(150 * time.Hour), "name": r[0], "words": r[1]}); err != nil {
			return err
		}
	}
	page := look.PageState{Title: "Harbour Hall: spring programme", Lines: []string{"Spring programme", "Lena Voss Quartet", "Friday 9 May, 20:00", "Tickets on sale now, 28.00", "Night of the Organ", "Saturday 24 May, 19:30", "Tickets from 1 March"}, Noise: map[string]string{"3f0a": "Seats checked by 214 people today", "77c1": "Weather at the harbour: light rain, 9 °C"}, Seen: true, At: ago(40 * time.Minute)}
	pack := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	far := now.Add(200 * 24 * time.Hour).Unix()
	next := now.Add(8 * time.Hour).Unix()
	add := func(w Row) (int64, error) {
		base := Row{"workspace_id": ws, "user_id": owner, "kind": "page", "op": "changes", "every": int64(60), "last_at": ago(40 * time.Minute), "next_at": next, "created_at": ago(300 * time.Hour)}
		for k, v := range w {
			base[k] = v
		}
		return a.DB.Insert("watchers", base)
	}
	ids := map[string]int64{}
	for _, w := range []Row{
		{"name": "Harbour Hall tickets", "url": "https://harbour-hall.example/spring", "part": "main", "words": "tickets", "reason": "I want two seats for the quartet", "every": int64(180), "state": pack(page), "seq": 4},
		{"name": "Kiln price", "kind": "json", "url": "https://studio-supply.example/api/kiln-60.json", "path": "offer.price", "op": "below", "want": "900", "reason": "Below 900 it fits our budget", "every": int64(360), "state": pack(look.ValueState{Last: "879", On: true, Seen: true}), "header": a.Seal("Authorization: demo"), "seq": 9},
		{"name": "Framework releases", "kind": "feed", "url": "https://releases.example/feed.xml", "words": "@releases", "ignore_words": "beta", "reason": "We plan updates on Mondays", "every": int64(720), "mode": "digest", "state": pack(look.FeedState{Seen: true}), "seq": 12},
		{"name": "Night backup", "kind": "hook", "hook": platform.Hash(platform.Token(24)), "words": "failed, error", "reason": "A broken backup cannot wait", "urgent": 1, "seq": 31, "next_at": far},
		{"name": "Renew the workshop insurance", "kind": "date", "due_date": now.UTC().AddDate(0, 0, 200).Format("2006-01-02"), "due_time": "09:00", "repeat": "yearly", "reason": "The price goes up when we are late", "next_at": time.Date(now.Year(), now.Month(), now.Day()+200, 9, 0, 0, 0, time.UTC).Unix(), "last_at": 0},
		{"name": "Library opening hours", "url": "https://library.example/hours", "reason": "I return books on Saturdays", "every": int64(1440), "status": "paused", "state": pack(look.PageState{Seen: true, Title: "Opening hours", Lines: []string{"Saturday 10:00 to 16:00"}})},
	} {
		id, err := add(w)
		if err != nil {
			return err
		}
		ids[w.S("name")] = id
	}
	type found struct {
		w, title, body, state, why, answer, link string
		facts                                    any
		at                                       time.Duration
	}
	event := func(f found, n int, lineID int64) (int64, error) {
		return a.DB.Insert("events", Row{"workspace_id": ws, "user_id": owner, "watcher_id": ids[f.w], "key": "demo" + string(rune('a'+n)), "title": f.title, "body": f.body, "facts": pack(f.facts), "link": f.link, "state": f.state, "why": f.why, "answer": f.answer, "line_id": lineID, "created_at": ago(f.at)})
	}
	add2 := func(kind, title, body string, ev int64, at time.Duration) (int64, error) {
		return a.DB.Insert("lines", Row{"workspace_id": ws, "user_id": owner, "kind": kind, "title": title, "body": body, "event_id": ev, "created_at": ago(at)})
	}
	n := 0
	say := func(f found) error {
		id, err := event(f, n, 0)
		if err != nil {
			return err
		}
		l, err := add2("nudge", f.title, f.body, id, f.at)
		if err != nil {
			return err
		}
		n++
		_, err = a.DB.Run("UPDATE events SET line_id=? WHERE id=?", l, id)
		return err
	}
	at := "I told you at once."
	if _, err := add2("me", "Remind me tomorrow at 9 to order glaze", "", 0, 27*time.Hour); err != nil {
		return err
	}
	if _, err := add2("reply", "I remind you tomorrow at 09:00: order glaze", "", 0, 27*time.Hour); err != nil {
		return err
	}
	digest, err := add2("digest", "Your summary: 3 things that could wait", "", 0, 22*time.Hour)
	if err != nil {
		return err
	}
	for _, f := range []found{
		{w: "Framework releases", title: "Version 4.2 with faster builds", link: "https://releases.example/4-2", facts: []look.Item{{Title: "Version 4.2 with faster builds", Link: "https://releases.example/4-2"}}, at: 26 * time.Hour},
		{w: "Framework releases", title: "Security release 4.1.9", link: "https://releases.example/4-1-9", facts: []look.Item{{Title: "Security release 4.1.9", Link: "https://releases.example/4-1-9"}}, at: 24 * time.Hour},
		{w: "Library opening hours", title: "Library opening hours", link: "https://library.example/hours", facts: []look.Hunk{{Before: []string{"Saturday 10:00 to 14:00"}, After: []string{"Saturday 10:00 to 16:00"}}}, at: 23 * time.Hour},
	} {
		f.state, f.why = "told", "It waited for the daily summary, because you wanted less of this."
		if _, err := event(f, n, digest); err != nil {
			return err
		}
		n++
	}
	if _, err := add2("reminder", "order glaze", "", 0, 5*time.Hour); err != nil {
		return err
	}
	if err := say(found{w: "Kiln price", title: "Kiln price", state: "told", why: at, link: "https://studio-supply.example/api/kiln-60.json", facts: []look.Hunk{{Before: []string{"949"}, After: []string{"879"}}}, answer: "tonight", at: 190 * time.Minute}); err != nil {
		return err
	}
	if _, err := add2("me", "Remind me tonight", "", 0, 188*time.Minute); err != nil {
		return err
	}
	if _, err := add2("reply", "I remind you at 19:00.", "", 0, 188*time.Minute); err != nil {
		return err
	}
	if err := say(found{w: "Harbour Hall tickets", title: "Harbour Hall tickets", state: "told", why: at, link: "https://harbour-hall.example/spring", facts: []look.Hunk{{Before: []string{"Tickets from 1 March"}, After: []string{"Tickets on sale now, 28.00"}}}, at: 40 * time.Minute}); err != nil {
		return err
	}
	if _, err := event(found{w: "Framework releases", title: "Version 4.3 is out", state: "digest", why: "It waits for the daily summary, because you wanted less of this.", facts: []look.Item{{Title: "Version 4.3 is out"}}, at: 20 * time.Minute}, n, 0); err != nil {
		return err
	}
	if _, err := a.DB.Insert("reminders", Row{"workspace_id": ws, "user_id": owner, "text": "Kiln price", "due_at": evening.Unix(), "created_at": ago(188 * time.Minute)}); err != nil {
		return err
	}
	for _, j := range []struct {
		w, what, text string
		times         int
		at            time.Duration
	}{
		{"Harbour Hall tickets", "muted", "This place changes all the time, so I ignore it from now on: “Seats checked by 214 people today”", 1, 70 * time.Hour},
		{"Framework releases", "digest", "It waits for the daily summary, because you wanted less of this.", 1, 24 * time.Hour},
		{"Library opening hours", "digest", "It waits for the daily summary, because your limit of 6 messages a day is reached.", 1, 23 * time.Hour},
		{"Night backup", "look", "A request came in, but none of your words is in it.", 9, 9 * time.Hour},
		{"Kiln price", "look", "949: the condition is not met.", 14, 7 * time.Hour},
		{"Kiln price", "found", "The condition is met.", 1, 190 * time.Minute},
		{"Kiln price", "told", at, 1, 190 * time.Minute},
		{"Kiln price", "answer", "You pressed “Remind me tonight”. I remind you at 19:00.", 1, 188 * time.Minute},
		{"Harbour Hall tickets", "look", "The page changed, but none of your words is in the changed text.", 2, 160 * time.Minute},
		{"Harbour Hall tickets", "found", "1 place changed.", 1, 40 * time.Minute},
		{"Harbour Hall tickets", "told", at, 1, 40 * time.Minute},
		{"Framework releases", "digest", "It waits for the daily summary, because you wanted less of this.", 1, 20 * time.Minute},
	} {
		if _, err := a.DB.Insert("journal", Row{"workspace_id": ws, "user_id": owner, "watcher_id": ids[j.w], "what": j.what, "text": j.text, "times": j.times, "created_at": ago(j.at), "updated_at": ago(j.at)}); err != nil {
			return err
		}
	}
	rs, _ := a.DB.All("SELECT user_id FROM members WHERE workspace_id=? AND user_id<>?", ws, owner)
	for _, r := range rs {
		if err := e.welcome(ws, r.I("user_id")); err != nil {
			return err
		}
	}
	a.Meter(ws, "looks", 214)
	_, err = a.DB.Insert("posts", Row{"slug": "quiet-is-the-normal-case", "title": "Quiet is the normal case", "summary": "Why Elbow treats a needless message as a bug.", "body": "A tool that watches something for you has two ways to fail. It can miss the thing, or it can tell you so often that you stop reading.\n\nMost tools only guard against the first one. Elbow treats both as bugs.\n\n## Three rules that help\n\n- Give each watcher a reason in your own words. When you cannot find one, you do not need the watcher.\n- Let everything that can wait go into the daily summary.\n- Press “less of this” early. It takes one second and it lasts.\n", "created_at": ago(96 * time.Hour), "published": 1})
	return err
}
