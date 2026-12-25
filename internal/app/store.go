package app

import (
	"database/sql"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

// Row is one database record.
type Row = platform.Row

const tables = `
CREATE TABLE IF NOT EXISTS watchers(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, kind TEXT NOT NULL, url TEXT NOT NULL DEFAULT '', part TEXT NOT NULL DEFAULT '', words TEXT NOT NULL DEFAULT '', ignore_words TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '', op TEXT NOT NULL DEFAULT 'changes', want TEXT NOT NULL DEFAULT '', header TEXT NOT NULL DEFAULT '', hook TEXT NOT NULL DEFAULT '', due_date TEXT NOT NULL DEFAULT '', due_time TEXT NOT NULL DEFAULT '', repeat TEXT NOT NULL DEFAULT 'once', reason TEXT NOT NULL, every INTEGER NOT NULL DEFAULT 60, urgent INTEGER NOT NULL DEFAULT 0, mode TEXT NOT NULL DEFAULT 'nudge', max_day INTEGER NOT NULL DEFAULT 3, status TEXT NOT NULL DEFAULT 'active', rev INTEGER NOT NULL DEFAULT 1, seq INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT '', etag TEXT NOT NULL DEFAULT '', modified TEXT NOT NULL DEFAULT '', next_at INTEGER NOT NULL DEFAULT 0, last_at INTEGER NOT NULL DEFAULT 0, busy_until INTEGER NOT NULL DEFAULT 0, fails INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS watchers_due ON watchers(status,next_at);
CREATE INDEX IF NOT EXISTS watchers_own ON watchers(workspace_id,user_id);
CREATE UNIQUE INDEX IF NOT EXISTS watchers_hook ON watchers(hook) WHERE hook<>'';
CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, watcher_id INTEGER NOT NULL REFERENCES watchers(id) ON DELETE CASCADE, key TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '', facts TEXT NOT NULL DEFAULT '[]', link TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT 'new', why TEXT NOT NULL DEFAULT '', answer TEXT NOT NULL DEFAULT '', line_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, UNIQUE(watcher_id,key));
CREATE INDEX IF NOT EXISTS events_state ON events(state,created_at);
CREATE INDEX IF NOT EXISTS events_line ON events(line_id);
CREATE TABLE IF NOT EXISTS lines(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, kind TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', body TEXT NOT NULL DEFAULT '', event_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS lines_own ON lines(workspace_id,user_id,id);
CREATE TABLE IF NOT EXISTS reminders(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, event_id INTEGER NOT NULL DEFAULT 0, text TEXT NOT NULL, due_at INTEGER NOT NULL, done INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS reminders_due ON reminders(done,due_at);
CREATE TABLE IF NOT EXISTS calm(workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, quiet_from TEXT NOT NULL DEFAULT '22:00', quiet_to TEXT NOT NULL DEFAULT '07:00', digest_at TEXT NOT NULL DEFAULT '17:30', evening TEXT NOT NULL DEFAULT '19:00', max_day INTEGER NOT NULL DEFAULT 6, hush_until INTEGER NOT NULL DEFAULT 0, phrase INTEGER NOT NULL DEFAULT 1, PRIMARY KEY(workspace_id,user_id));
CREATE TABLE IF NOT EXISTS pipes(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, kind TEXT NOT NULL, name TEXT NOT NULL, slug TEXT NOT NULL UNIQUE, token TEXT NOT NULL DEFAULT '', token_hash TEXT NOT NULL DEFAULT '', secret TEXT NOT NULL DEFAULT '', chat TEXT NOT NULL DEFAULT '', code TEXT NOT NULL DEFAULT '', polls INTEGER NOT NULL DEFAULT 0, last_update INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'waiting', error TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS pipes_token ON pipes(token_hash) WHERE token_hash<>'';
CREATE TABLE IF NOT EXISTS sends(id INTEGER PRIMARY KEY, line_id INTEGER NOT NULL REFERENCES lines(id) ON DELETE CASCADE, pipe_id INTEGER NOT NULL REFERENCES pipes(id) ON DELETE CASCADE, status TEXT NOT NULL DEFAULT 'queued', tries INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL, UNIQUE(line_id,pipe_id));
CREATE INDEX IF NOT EXISTS sends_due ON sends(status,next_at);
CREATE TABLE IF NOT EXISTS journal(id INTEGER PRIMARY KEY, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, watcher_id INTEGER NOT NULL DEFAULT 0, event_id INTEGER NOT NULL DEFAULT 0, what TEXT NOT NULL, text TEXT NOT NULL, times INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS journal_own ON journal(workspace_id,user_id,updated_at);
CREATE INDEX IF NOT EXISTS journal_watcher ON journal(watcher_id,id);
CREATE TABLE IF NOT EXISTS addresses(key TEXT PRIMARY KEY, last_at INTEGER NOT NULL, wait_until INTEGER NOT NULL DEFAULT 0);
`

// tx is a transaction with small helpers. Nothing inside may use the database directly.
type tx struct{ *sql.Tx }

func (t tx) one(q string, args ...any) (n int64) {
	var v sql.NullInt64
	if t.QueryRow(q, args...).Scan(&v) == nil {
		n = v.Int64
	}
	return n
}

func (t tx) do(q string, args ...any) (int64, error) {
	r, err := t.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (t tx) add(q string, args ...any) (int64, error) {
	r, err := t.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// inTx runs fn in one transaction. Everything it wrote is kept, or nothing.
func (e *engine) inTx(fn func(tx) error) error {
	t, err := e.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx{t}); err != nil {
		_ = t.Rollback()
		return err
	}
	return t.Commit()
}

// note writes to the log. The same result several times in a row becomes one entry with a counter.
func note(t tx, o Row, watcher, event int64, what, text string) error {
	now := platform.Now()
	text = platform.Trunc(400, text)
	if what == "look" {
		n, err := t.do("UPDATE journal SET times=times+1,updated_at=? WHERE id=(SELECT MAX(id) FROM journal WHERE watcher_id=?) AND what='look' AND text=?", now, watcher, text)
		if n > 0 || err != nil {
			return err
		}
	}
	_, err := t.Exec("INSERT INTO journal(workspace_id,user_id,watcher_id,event_id,what,text,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)", o.I("workspace_id"), o.I("user_id"), watcher, event, what, text, now, now)
	return err
}

// line adds a message to the thread and queues it for the person's channels.
// to is 0 for all channels, -1 for the web only, or the number of one channel.
func line(t tx, o Row, kind, title, body string, event, to int64) (int64, error) {
	now := platform.Now()
	id, err := t.add("INSERT INTO lines(workspace_id,user_id,kind,title,body,event_id,created_at) VALUES(?,?,?,?,?,?,?)", o.I("workspace_id"), o.I("user_id"), kind, title, body, event, now)
	if err != nil || to < 0 {
		return id, err
	}
	_, err = t.Exec("INSERT INTO sends(line_id,pipe_id,next_at) SELECT ?1,id,?2 FROM pipes WHERE workspace_id=?3 AND user_id=?4 AND status='active' AND (?5=0 OR id=?5)", id, now, o.I("workspace_id"), o.I("user_id"), to)
	return id, err
}

func (e *engine) calm(ws, uid int64) Calm {
	_, _ = e.db.Run("INSERT INTO calm(workspace_id,user_id) VALUES(?,?) ON CONFLICT DO NOTHING", ws, uid)
	r, _ := e.db.One("SELECT c.*,u.timezone FROM calm c JOIN users u ON u.id=c.user_id WHERE c.workspace_id=? AND c.user_id=?", ws, uid)
	if r == nil {
		r = Row{}
	}
	return Calm{From: r.S("quiet_from"), To: r.S("quiet_to"), Digest: r.S("digest_at"), Evening: r.S("evening"), Max: r.I("max_day"), Hush: r.I("hush_until"), Phrase: r.I("phrase") == 1, Loc: zone(r.S("timezone"))}
}
