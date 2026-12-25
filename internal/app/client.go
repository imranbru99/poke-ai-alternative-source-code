package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/poke-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/look"
	"github.com/imranbru99/poke-ai-alternative-source-code/internal/platform"
)

const (
	agentName = "ElbowWatcher"
	agentText = "ElbowWatcher/1.0 (self-hosted change watcher; follows robots.txt)"
	maxBody   = 2 << 20
	slowest   = 20 * time.Second
)

// later says that an address may not be asked yet.
type later struct{ At time.Time }

func (l later) Error() string { return "this address was asked a moment ago" }

// trouble is a problem in words that a person may read. Wait is how long the site asked us to stay away.
type trouble struct {
	text string
	Wait time.Duration
}

func (t trouble) Error() string { return t.text }

// got is the answer of a site.
type got struct {
	Body           []byte
	Type, Final    string
	Etag, Modified string
	Same           bool // the site said that nothing is new
	at             time.Time
}

type rules struct {
	r    look.Robots
	at   time.Time
	fail bool
}

// client asks other sites, politely.
type client struct {
	db     *platform.DB
	http   *http.Client
	gap    time.Duration // least time between two requests to one address
	mu     sync.Mutex
	locks  map[string]*sync.Mutex
	copies map[string]got
	robots map[string]rules
	hosts  map[string]time.Time
}

func newClient(db *platform.DB, private bool, gap time.Duration) *client {
	h := agent.Client(private, slowest)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client{db: db, http: h, gap: gap, locks: map[string]*sync.Mutex{}, copies: map[string]got{}, robots: map[string]rules{}, hosts: map[string]time.Time{}}
}

// address checks what a person typed.
func address(s string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || len(s) > 2000 {
		return nil, platform.UserError("Enter a full address that starts with http:// or https://.")
	}
	if u.User != nil {
		return nil, platform.UserError("Leave names and passwords out of the address.")
	}
	return u, nil
}

// get asks an address. header is an optional “Name: value” that only the first host receives.
func (c *client) get(ctx context.Context, w platform.Row, header string) (got, error) {
	key := platform.Hash(w.S("url") + "\n" + header + "\n" + strconv.FormatBool(w.S("kind") == "page"))
	c.mu.Lock()
	l := c.locks[key]
	if l == nil {
		if len(c.locks) > 5000 {
			c.locks = map[string]*sync.Mutex{}
		}
		l = &sync.Mutex{}
		c.locks[key] = l
	}
	c.mu.Unlock()
	l.Lock()
	defer l.Unlock()
	now := time.Now()
	c.mu.Lock()
	g, ok := c.copies[key]
	c.mu.Unlock()
	if ok && now.Sub(g.at) < c.gap && (g.Body != nil || g.Etag+g.Modified == w.S("etag")+w.S("modified")) {
		return g, nil
	}
	sec := int64(c.gap / time.Second)
	n, err := c.db.Changed("INSERT INTO addresses(key,last_at,wait_until) VALUES(?1,?2,0) ON CONFLICT(key) DO UPDATE SET last_at=?2 WHERE last_at<=?2-?3 AND wait_until<=?2", key, now.Unix(), sec)
	if err != nil {
		return got{}, err
	}
	if n == 0 {
		r, _ := c.db.One("SELECT MAX(last_at+?,wait_until) t FROM addresses WHERE key=?", sec, key)
		return got{}, later{time.Unix(r.I("t"), 0)}
	}
	ctx, stop := context.WithTimeout(ctx, slowest)
	defer stop()
	g, err = c.hops(ctx, w, header)
	if err != nil {
		var t trouble
		var lt later
		if errors.As(err, &t) && t.Wait > 0 {
			_, _ = c.db.Run("UPDATE addresses SET wait_until=? WHERE key=?", now.Add(t.Wait).Unix(), key)
		} else if errors.As(err, &lt) { // only the host was busy: the address itself was not asked
			_, _ = c.db.Run("UPDATE addresses SET last_at=0 WHERE key=?", key)
		}
		return got{}, err
	}
	g.at = now
	c.mu.Lock()
	for k, o := range c.copies {
		if now.Sub(o.at) >= c.gap || len(c.copies) >= 40 {
			delete(c.copies, k)
		}
	}
	c.copies[key] = g
	c.mu.Unlock()
	return g, nil
}

func (c *client) hops(ctx context.Context, w platform.Row, header string) (got, error) {
	u, err := address(w.S("url"))
	if err != nil {
		return got{}, err
	}
	first := u.Scheme + "://" + u.Host
	for range 6 {
		if w.S("kind") == "page" {
			if err := c.allowed(ctx, u); err != nil {
				return got{}, err
			}
		}
		if err := c.pace(ctx, u.Scheme+"://"+u.Host); err != nil {
			return got{}, err
		}
		rq, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if err != nil {
			return got{}, trouble{text: "the address is not valid"}
		}
		rq.Header.Set("User-Agent", agentText)
		rq.Header.Set("Accept", map[string]string{"json": "application/json", "feed": "application/rss+xml, application/atom+xml, application/xml;q=0.9, */*;q=0.5"}[w.S("kind")])
		if w.S("kind") == "page" {
			rq.Header.Set("Accept", "text/html, text/plain;q=0.9, */*;q=0.5")
		}
		if v := w.S("etag"); v != "" {
			rq.Header.Set("If-None-Match", v)
		}
		if v := w.S("modified"); v != "" {
			rq.Header.Set("If-Modified-Since", v)
		}
		if k, v, ok := strings.Cut(header, ":"); ok && first == u.Scheme+"://"+u.Host {
			rq.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
		}
		rs, err := c.http.Do(rq)
		if err != nil {
			return got{}, plainly(err)
		}
		if rs.StatusCode == 304 && w.S("etag")+w.S("modified") != "" {
			rs.Body.Close()
			return got{Same: true, Etag: w.S("etag"), Modified: w.S("modified"), Final: u.String()}, nil
		}
		if rs.StatusCode >= 300 && rs.StatusCode < 400 {
			rs.Body.Close()
			to, err := u.Parse(rs.Header.Get("Location"))
			if err != nil || rs.Header.Get("Location") == "" {
				return got{}, trouble{text: "the site forwards to an address that does not work"}
			}
			if to, err = address(to.String()); err != nil {
				return got{}, trouble{text: "the site forwards to an address that I do not open"}
			}
			u = to
			continue
		}
		defer rs.Body.Close()
		if rs.StatusCode < 200 || rs.StatusCode > 299 {
			return got{}, status(rs)
		}
		if rs.ContentLength > maxBody {
			return got{}, trouble{text: "the answer is larger than 2 MB"}
		}
		b, err := io.ReadAll(io.LimitReader(rs.Body, maxBody+1))
		if err != nil {
			return got{}, plainly(err)
		}
		if len(b) > maxBody {
			return got{}, trouble{text: "the answer is larger than 2 MB"}
		}
		return got{Body: b, Type: rs.Header.Get("Content-Type"), Final: u.String(), Etag: platform.Trunc(300, rs.Header.Get("ETag")), Modified: platform.Trunc(100, rs.Header.Get("Last-Modified"))}, nil
	}
	return got{}, trouble{text: "the site forwards in circles"}
}

// status turns an error code into words.
func status(rs *http.Response) error {
	t := trouble{text: "the site answered with error " + strconv.Itoa(rs.StatusCode)}
	switch rs.StatusCode {
	case 401, 403:
		t.text = "the site does not let me in (error " + strconv.Itoa(rs.StatusCode) + ")"
	case 404, 410:
		t.text = "there is nothing at this address any more (error " + strconv.Itoa(rs.StatusCode) + ")"
	case 429:
		t.text, t.Wait = "the site asked me to come less often (error 429)", 30*time.Minute
	}
	if v := rs.Header.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			t.Wait = time.Duration(min(n, 86400)) * time.Second
		} else if d, err := http.ParseTime(v); err == nil && time.Until(d) > 0 {
			t.Wait = min(time.Until(d), 24*time.Hour)
		}
	}
	return t
}

// plainly hides technical details of a failed request.
func plainly(err error) error {
	switch m := err.Error(); {
	case strings.Contains(m, "private and local addresses"):
		return trouble{text: "private and local addresses are blocked on this server"}
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(m, "Client.Timeout") || strings.Contains(m, "timeout"):
		return trouble{text: "the site did not answer in time"}
	case strings.Contains(m, "no such host"):
		return trouble{text: "there is no site with this name"}
	case strings.Contains(m, "certificate") || strings.Contains(m, "x509"):
		return trouble{text: "the certificate of the site is not valid"}
	}
	return trouble{text: "the site could not be reached"}
}

// pace keeps some distance between requests to one host.
func (c *client) pace(ctx context.Context, host string) error {
	gap := min(2*time.Second, c.gap/4)
	c.mu.Lock()
	if r, ok := c.robots[host]; ok && r.r.Delay > gap {
		gap = min(r.r.Delay, 10*time.Minute)
	}
	now := time.Now()
	from := c.hosts[host]
	if from.Before(now) {
		from = now
	}
	if from.Sub(now) > 8*time.Second {
		c.mu.Unlock()
		return later{from}
	}
	if len(c.hosts) > 5000 {
		c.hosts = map[string]time.Time{}
	}
	c.hosts[host] = from.Add(gap)
	c.mu.Unlock()
	select {
	case <-time.After(time.Until(from)):
		return nil
	case <-ctx.Done():
		return trouble{text: "the site did not answer in time"}
	}
}

// allowed asks robots.txt whether a page may be read. The answer is kept for twelve hours.
func (c *client) allowed(ctx context.Context, u *url.URL) error {
	host := u.Scheme + "://" + u.Host
	c.mu.Lock()
	r, ok := c.robots[host]
	c.mu.Unlock()
	if !ok || time.Since(r.at) > 12*time.Hour || r.fail && time.Since(r.at) > 10*time.Minute {
		r = rules{at: time.Now()}
		at := host + "/robots.txt"
	hop:
		for range 5 {
			rq, err := http.NewRequestWithContext(ctx, "GET", at, nil)
			if err != nil {
				break
			}
			rq.Header.Set("User-Agent", agentText)
			rs, err := c.http.Do(rq)
			if err != nil {
				return plainly(err)
			}
			b, _ := io.ReadAll(io.LimitReader(rs.Body, 500<<10))
			rs.Body.Close()
			switch {
			case rs.StatusCode >= 500 || rs.StatusCode == 429:
				r.fail = true
			case rs.StatusCode >= 300 && rs.StatusCode < 400:
				if to, err := rq.URL.Parse(rs.Header.Get("Location")); err == nil && (to.Scheme == "http" || to.Scheme == "https") {
					at = to.String()
					continue
				}
			case rs.StatusCode < 300:
				r.r = look.ParseRobots(string(b), agentName)
			}
			break hop
		}
		c.mu.Lock()
		if len(c.robots) > 5000 {
			c.robots = map[string]rules{}
		}
		c.robots[host] = r
		c.mu.Unlock()
	}
	if r.fail {
		return trouble{text: "the site could not tell me its rules for programs (robots.txt)"}
	}
	if !r.r.Allowed(u.RequestURI()) {
		return trouble{text: "the site does not want programs on this page (robots.txt)"}
	}
	return nil
}
