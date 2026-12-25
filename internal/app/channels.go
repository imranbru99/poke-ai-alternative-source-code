package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

// sent is the result of one delivery.
type sent struct {
	ok, last bool // last: trying again makes no sense
	text     string
	wait     time.Duration
}

// bot calls the Telegram Bot API. The address contains the token, so no error text of the request leaves this function.
func (e *engine) bot(ctx context.Context, token, method string, in any, out any) sent {
	b, _ := json.Marshal(in)
	rq, err := http.NewRequestWithContext(ctx, "POST", e.bots+"/bot"+token+"/"+method, bytes.NewReader(b))
	if err != nil {
		return sent{last: true, text: "The bot token is not valid."}
	}
	rq.Header.Set("Content-Type", "application/json")
	rs, err := agent.Client(e.a.Cfg.AllowPrivateNet, 15*time.Second).Do(rq)
	if err != nil {
		return sent{text: "Telegram could not be reached."}
	}
	defer rs.Body.Close()
	var a struct {
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
		Parameters struct {
			After int `json:"retry_after"`
		} `json:"parameters"`
	}
	raw, _ := io.ReadAll(io.LimitReader(rs.Body, 2<<20))
	_ = json.Unmarshal(raw, &a)
	switch {
	case rs.StatusCode == 200 && a.OK:
		if out != nil && json.Unmarshal(a.Result, out) != nil {
			return sent{text: "Telegram gave an answer that I cannot read."}
		}
		return sent{ok: true}
	case rs.StatusCode == 401 || rs.StatusCode == 404:
		return sent{last: true, text: "Telegram does not accept the bot token."}
	case rs.StatusCode == 403:
		return sent{last: true, text: "Telegram does not let the bot write to you. Open the chat and start the bot again."}
	case rs.StatusCode == 429:
		return sent{text: "Telegram asked me to slow down.", wait: time.Duration(min(max(a.Parameters.After, 1), 3600)) * time.Second}
	case rs.StatusCode >= 500:
		return sent{text: "Telegram has a problem at the moment."}
	}
	return sent{last: true, text: fmt.Sprintf("Telegram did not accept the message (error %d).", rs.StatusCode)}
}

// Signature signs a request body together with its time.
func Signature(key, stamp string, body []byte) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(stamp + "."))
	m.Write(body)
	return "v1=" + hex.EncodeToString(m.Sum(nil))
}

// post delivers queued messages. Each channel gets one message at a time, in order.
func (e *engine) post(ctx context.Context) {
	rs, err := e.db.All("SELECT MIN(s.id) id FROM sends s WHERE s.status='queued' AND s.next_at<=? AND NOT EXISTS(SELECT 1 FROM sends x WHERE x.pipe_id=s.pipe_id AND x.status='sending') GROUP BY s.pipe_id LIMIT 30", e.now().Unix())
	if err != nil {
		return
	}
	for _, r := range rs {
		select {
		case e.posts <- struct{}{}:
		default:
			return
		}
		if n, err := e.db.Changed("UPDATE sends SET status='sending',tries=tries+1 WHERE id=? AND status='queued'", r.I("id")); err != nil || n == 0 {
			<-e.posts
			continue
		}
		guard(func() {
			defer func() { <-e.posts }()
			e.deliver(ctx, r.I("id"))
		})
	}
}

func (e *engine) deliver(ctx context.Context, id int64) {
	s, _ := e.db.One("SELECT s.id,s.tries,l.id line,l.kind,l.title,l.body,l.event_id,l.created_at,l.workspace_id,l.user_id,p.id pipe,p.kind channel,p.name,p.token,p.secret,p.chat,p.status pstatus FROM sends s JOIN lines l ON l.id=s.line_id JOIN pipes p ON p.id=s.pipe_id WHERE s.id=?", id)
	if s == nil {
		return
	}
	res := sent{last: true, text: "The channel is switched off."}
	if s.S("pstatus") == "active" {
		if s.S("channel") == "telegram" {
			res = e.telegram(ctx, s)
		} else {
			res = e.web(ctx, s)
		}
	}
	if ctx.Err() != nil && !res.ok {
		return // the server is stopping: the start decides what happens
	}
	status, next := "sent", int64(0)
	if !res.ok {
		if status = "failed"; !res.last && s.I("tries") < 6 {
			status = "queued"
			next = e.now().Add(max(res.wait, 20*time.Second<<(2*min(s.I("tries")-1, 5)))).Unix()
		}
	}
	err := e.inTx(func(t tx) error {
		if _, err := t.Exec("UPDATE sends SET status=?,next_at=? WHERE id=?", status, next, id); err != nil {
			return err
		}
		if _, err := t.Exec("UPDATE pipes SET error=? WHERE id=?", res.text, s.I("pipe")); err != nil {
			return err
		}
		switch status {
		case "sent":
			if s.S("kind") == "reply" {
				return nil
			}
			return note(t, s, 0, s.I("event_id"), "sent", "Sent to “"+s.S("name")+"”: "+s.S("title"))
		case "failed":
			return note(t, s, 0, s.I("event_id"), "failed", "Not sent to “"+s.S("name")+"”. "+res.text+" The message is in the thread.")
		}
		return nil
	})
	if err != nil {
		slog.Error("deliver", "error", err)
	}
}

// parts returns the events that belong to a message.
func (e *engine) parts(s Row) []Row {
	if s.S("kind") == "nudge" {
		rs, _ := e.db.All("SELECT v.*,w.name watcher,w.reason FROM events v JOIN watchers w ON w.id=v.watcher_id WHERE v.id=?", s.I("event_id"))
		return rs
	}
	if s.S("kind") == "bundle" || s.S("kind") == "digest" {
		rs, _ := e.db.All("SELECT v.*,w.name watcher,w.reason FROM events v JOIN watchers w ON w.id=v.watcher_id WHERE v.line_id=? ORDER BY v.id LIMIT 100", s.I("line"))
		return rs
	}
	return nil
}

func (e *engine) telegram(ctx context.Context, s Row) sent {
	evs, text := e.parts(s), s.S("title")
	in := Row{"chat_id": json.Number(s.S("chat")), "link_preview_options": Row{"is_disabled": true}}
	switch s.S("kind") {
	case "reminder":
		text = "Reminder: " + text
	case "nudge":
		if s.S("body") != "" {
			text += "\n" + s.S("body")
		}
		if len(evs) == 1 {
			ev := evs[0]
			if f := plainFacts(ev, 12); f != "" {
				text += "\n\n" + f
			}
			text = platform.Trunc(3000, text) + "\n\nWhy: " + ev.S("reason")
			if ev.S("link") != "" {
				text += "\n" + platform.Trunc(600, ev.S("link"))
			}
			label, _ := e.calm(s.I("workspace_id"), s.I("user_id")).tonight(e.now())
			id := strconv.FormatInt(ev.I("id"), 10)
			in["reply_markup"] = Row{"inline_keyboard": [][]Row{{{"text": label, "callback_data": "tonight:" + id}}, {{"text": "Less of this", "callback_data": "less:" + id}, {"text": "Stop", "callback_data": "stop:" + id}}}}
		}
	case "bundle", "digest":
		for _, ev := range evs {
			l := ev.S("title")
			if ev.S("body") != "" {
				l = ev.S("body")
			}
			text += "\n• " + platform.Trunc(160, l)
		}
	}
	in["text"] = platform.Trunc(3900, text)
	return e.bot(ctx, e.a.Open(s.S("token")), "sendMessage", in, nil)
}

func (e *engine) web(ctx context.Context, s Row) sent {
	items := []Row{}
	for _, ev := range e.parts(s) {
		items = append(items, Row{"watcher": ev.S("watcher"), "title": ev.S("title"), "text": ev.S("body"), "facts": json.RawMessage(ev.S("facts")), "reason": ev.S("reason"), "link": ev.S("link")})
	}
	b, _ := json.Marshal(Row{"id": s.I("line"), "kind": s.S("kind"), "title": s.S("title"), "text": s.S("body"), "items": items, "created_at": s.I("created_at")})
	rq, err := http.NewRequestWithContext(ctx, "POST", e.a.Open(s.S("token")), bytes.NewReader(b))
	if err != nil {
		return sent{last: true, text: "The address of the channel is not valid."}
	}
	stamp := strconv.FormatInt(e.now().Unix(), 10)
	rq.Header.Set("Content-Type", "application/json")
	rq.Header.Set("User-Agent", "Elbow/1.0")
	rq.Header.Set("X-Elbow-Id", strconv.FormatInt(s.I("line"), 10))
	rq.Header.Set("X-Elbow-Time", stamp)
	rq.Header.Set("X-Elbow-Signature", Signature(e.a.Open(s.S("secret")), stamp, b))
	c := agent.Client(e.a.Cfg.AllowPrivateNet, 15*time.Second)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	rs, err := c.Do(rq)
	if err != nil {
		t := plainly(err).Error()
		return sent{last: strings.Contains(t, "blocked"), text: strings.ToUpper(t[:1]) + t[1:] + "."}
	}
	rs.Body.Close()
	switch {
	case rs.StatusCode >= 200 && rs.StatusCode < 300:
		return sent{ok: true}
	case rs.StatusCode == 408 || rs.StatusCode == 429 || rs.StatusCode >= 500:
		r := sent{text: fmt.Sprintf("The receiver answered with error %d.", rs.StatusCode)}
		if n, err := strconv.Atoi(rs.Header.Get("Retry-After")); err == nil && n > 0 {
			r.wait = time.Duration(min(n, 86400)) * time.Second
		}
		return r
	}
	return sent{last: true, text: fmt.Sprintf("The receiver did not accept the request (error %d).", rs.StatusCode)}
}

// update is the part of a Telegram update that is used.
type update struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		Text string `json:"text"`
		Chat chat   `json:"chat"`
	} `json:"message"`
	Press *struct {
		ID      string `json:"id"`
		Data    string `json:"data"`
		From    chat   `json:"from"`
		Message *struct {
			Chat chat `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

type chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

// receive handles one update of a person's bot. Only the linked private chat is heard.
func (e *engine) receive(ctx context.Context, pipe int64, u update) {
	n, err := e.db.Changed("UPDATE pipes SET last_update=? WHERE id=? AND last_update<?", u.ID, pipe, u.ID)
	if err != nil || n == 0 {
		return
	}
	p, _ := e.db.One("SELECT w.*,m.role FROM pipes w"+alive+"WHERE w.id=?", pipe)
	if p == nil {
		return
	}
	ws, uid, token := p.I("workspace_id"), p.I("user_id"), e.a.Open(p.S("token"))
	if m := u.Message; m != nil && m.Chat.Type == "private" {
		id := strconv.FormatInt(m.Chat.ID, 10)
		if p.S("status") == "waiting" {
			code, ok := strings.CutPrefix(strings.TrimSpace(m.Text), "/start ")
			if !ok || p.S("code") == "" || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(code)), []byte(p.S("code"))) != 1 {
				return
			}
			if n, _ := e.db.Changed("UPDATE pipes SET chat=?,code='',status='active',error='' WHERE id=? AND status='waiting'", id, pipe); n == 1 {
				e.bot(ctx, token, "sendMessage", Row{"chat_id": m.Chat.ID, "text": "Connected. I write here when something is worth it.\n\n" + help}, nil)
				e.touch(uid)
			}
			return
		}
		if p.S("status") != "active" || id != p.S("chat") || strings.HasPrefix(m.Text, "/start") {
			return
		}
		if _, err := e.say(ws, uid, p.S("role"), m.Text, pipe); err != nil {
			text := "That did not work."
			if ue, ok := err.(platform.UserError); ok {
				text = ue.Error()
			}
			e.bot(ctx, token, "sendMessage", Row{"chat_id": m.Chat.ID, "text": text}, nil)
		}
		return
	}
	if q := u.Press; q != nil && q.Message != nil && p.S("status") == "active" {
		if id := p.S("chat"); strconv.FormatInt(q.From.ID, 10) != id || strconv.FormatInt(q.Message.Chat.ID, 10) != id {
			return
		}
		what, num, _ := strings.Cut(q.Data, ":")
		ev, _ := strconv.ParseInt(num, 10, 64)
		text, err := e.answer(ws, uid, ev, what, pipe)
		if err != nil {
			text = "This message is not there any more."
		}
		e.bot(ctx, token, "answerCallbackQuery", Row{"callback_query_id": q.ID, "text": platform.Trunc(190, text)}, nil)
	}
}

// poll asks Telegram for messages when this server has no public https address.
func (e *engine) poll(ctx context.Context) {
	rs, _ := e.db.All("SELECT w.id,w.token,w.last_update FROM pipes w" + alive + "WHERE w.kind='telegram' AND w.polls=1 AND w.status IN ('active','waiting')")
	for _, r := range rs {
		if _, busy := e.polled.LoadOrStore(r.I("id"), true); busy {
			continue
		}
		guard(func() {
			defer e.polled.Delete(r.I("id"))
			var us []update
			res := e.bot(ctx, e.a.Open(r.S("token")), "getUpdates", Row{"offset": r.I("last_update") + 1, "timeout": 0, "allowed_updates": []string{"message", "callback_query"}}, &us)
			if !res.ok {
				_, _ = e.db.Run("UPDATE pipes SET error=? WHERE id=?", res.text, r.I("id"))
				time.Sleep(20 * time.Second)
				return
			}
			for _, u := range us {
				e.receive(ctx, r.I("id"), u)
			}
		})
	}
}
