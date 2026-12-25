package look

import (
	"strconv"
	"strings"
	"time"
)

// Robots holds the rules of a robots.txt file for one program.
type Robots struct {
	allow, deny []string
	Delay       time.Duration
}

// ParseRobots reads the group for agent, or the group for everyone.
func ParseRobots(text, agent string) Robots {
	agent = strings.ToLower(agent)
	groups := map[string]*Robots{}
	cur, open := []string{}, false
	for i, l := range strings.Split(strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r", "\n"), "\n") {
		if i > 20000 {
			break
		}
		l, _, _ = strings.Cut(l, "#")
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		if k == "user-agent" {
			if !open {
				cur = nil
			}
			open = true
			n := strings.ToLower(v)
			cur = append(cur, n)
			if groups[n] == nil {
				groups[n] = &Robots{}
			}
			continue
		}
		open = false
		for _, n := range cur {
			g := groups[n]
			switch k {
			case "allow":
				if v != "" {
					g.allow = append(g.allow, v)
				}
			case "disallow":
				if v != "" {
					g.deny = append(g.deny, v)
				}
			case "crawl-delay":
				if s, err := strconv.ParseFloat(v, 64); err == nil && s > 0 {
					g.Delay = time.Duration(min(s, 86400) * float64(time.Second))
				}
			}
		}
	}
	best := "*"
	for n := range groups {
		if n != "*" && n != "" && strings.HasPrefix(agent, n) && (best == "*" || len(n) > len(best)) {
			best = n
		}
	}
	if g := groups[best]; g != nil {
		return *g
	}
	return Robots{}
}

// Allowed reports whether a path with its query may be read. The longest rule wins, and allow wins a tie.
func (r Robots) Allowed(path string) bool {
	if path == "" {
		path = "/"
	}
	longest := func(rs []string) int {
		n := -1
		for _, p := range rs {
			if len(p) > n && matches(p, path) {
				n = len(p)
			}
		}
		return n
	}
	return longest(r.allow) >= longest(r.deny)
}

func matches(rule, path string) bool {
	end := strings.HasSuffix(rule, "$")
	ps := strings.Split(strings.TrimSuffix(rule, "$"), "*")
	if !strings.HasPrefix(path, ps[0]) {
		return false
	}
	rest := path[len(ps[0]):]
	for i, p := range ps[1:] {
		if end && i == len(ps)-2 {
			return strings.HasSuffix(rest, p)
		}
		at := strings.Index(rest, p)
		if at < 0 {
			return false
		}
		rest = rest[at+len(p):]
	}
	return !end || rest == ""
}
