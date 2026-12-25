package look

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Item is one entry of a feed.
type Item struct {
	ID    string `json:"-"`
	Title string `json:"title"`
	Link  string `json:"link,omitempty"`
	Text  string `json:"text,omitempty"`
}

// Feed reads RSS, RDF and Atom. It reads token by token, so nesting and size stay harmless,
// and it knows no entities apart from the standard ones.
func Feed(b []byte, base string) (string, []Item, error) {
	bad := errors.New("this is not a feed that I can read")
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false // many feeds have a stray & or a sloppy attribute
	d.CharsetReader = charset.NewReaderLabel
	d.Entity = xml.HTMLEntity
	title, items := "", []Item{}
	var it *Item
	stack := []string{}
	var text strings.Builder
	root := false
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(items) > 0 {
				break // a cut or damaged end: keep what was complete
			}
			return "", nil, bad
		}
		switch x := t.(type) {
		case xml.StartElement:
			n := strings.ToLower(x.Name.Local)
			if !root {
				if n != "rss" && n != "feed" && n != "rdf" {
					return "", nil, bad
				}
				root = true
			}
			if stack = append(stack, n); len(stack) > 200 {
				return "", nil, bad
			}
			if n == "item" || n == "entry" {
				it = &Item{}
			}
			if it != nil && n == "link" {
				href, rel := "", ""
				for _, a := range x.Attr {
					if a.Name.Local == "href" {
						href = a.Value
					} else if a.Name.Local == "rel" {
						rel = a.Value
					}
				}
				if href != "" && (rel == "" || rel == "alternate") {
					it.Link = href
				}
			}
			text.Reset()
		case xml.CharData:
			if text.Len() < 20000 {
				text.Write(x[:min(len(x), 20000)])
			}
		case xml.EndElement:
			n, up := "", ""
			if len(stack) > 0 {
				n = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
			if len(stack) > 0 {
				up = stack[len(stack)-1]
			}
			v := strings.TrimSpace(text.String())
			text.Reset()
			switch {
			case it != nil && (n == "item" || n == "entry"):
				if it.ID == "" {
					it.ID = it.Link + "|" + it.Title
				}
				it.Link = safeLink(it.Link, base)
				if it.Title == "" {
					it.Title = clip(it.Text)
				}
				if it.Title == "" {
					it.Title = it.Link
				}
				if it.Title != "" {
					items = append(items, *it)
				}
				if it = nil; len(items) == 300 {
					return title, items, nil
				}
			case it != nil && (up == "item" || up == "entry"):
				switch n {
				case "title":
					it.Title = clipTo(plain(v), 300)
				case "guid", "id":
					it.ID = v
				case "link":
					if v != "" {
						it.Link = v
					}
				case "description", "summary", "content", "encoded":
					if it.Text == "" {
						it.Text = clipTo(plain(v), 400)
					}
				}
			case it == nil && n == "title" && (up == "channel" || up == "feed") && title == "":
				title = clipTo(plain(v), 200)
			}
		}
	}
	if !root {
		return "", nil, bad
	}
	return title, items, nil
}

func plain(s string) string {
	if strings.ContainsAny(s, "<&") {
		z, out, skip := html.NewTokenizer(strings.NewReader(s)), strings.Builder{}, false
		for {
			t := z.Next()
			if t == html.ErrorToken {
				break
			}
			switch t {
			case html.TextToken:
				if !skip {
					out.WriteString(html.UnescapeString(string(z.Text())))
				}
			case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
				if n, _ := z.TagName(); string(n) == "script" || string(n) == "style" {
					skip = t == html.StartTagToken
				}
				out.WriteByte(' ')
			}
		}
		s = out.String()
	}
	return strings.Join(tidy(spaces.Replace(s)), " ")
}

func safeLink(l, base string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ""
	}
	u, err := b.Parse(strings.TrimSpace(l))
	if err != nil || l == "" || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return u.String()
}

// FeedState remembers which entries were there.
type FeedState struct {
	Known []string `json:"known"`
	Seen  bool     `json:"seen"`
}

// News returns the entries that were not there before. An entry is known when its number or its title with link is known.
func News(st *FeedState, items []Item, words, ignore string) ([]Item, string) {
	known := map[string]bool{}
	for _, k := range st.Known {
		known[k] = true
	}
	marks := func(i Item) []string { return []string{place("id", i.ID), place(i.Title, i.Link)} }
	fresh, add := []Item{}, []string{}
	for _, i := range items {
		m := marks(i)
		if !known[m[0]] && !known[m[1]] {
			fresh = append(fresh, i)
		}
		for _, k := range m {
			if !known[k] {
				known[k] = true
				add = append(add, k)
			}
		}
	}
	first := !st.Seen
	st.Seen = true
	st.Known = append(add, st.Known...)
	if keep := max(1000, 4*len(items)); len(st.Known) > keep { // entries that are still in the feed are never forgotten
		now := map[string]bool{}
		for _, i := range items {
			for _, k := range marks(i) {
				now[k] = true
			}
		}
		n := 0
		st.Known = slices.DeleteFunc(st.Known, func(k string) bool { n++; return n > keep && !now[k] })
	}
	if first {
		return nil, "First look: " + itoa(len(items)) + " entries are there. I tell you about new ones."
	}
	if len(fresh) == 0 {
		return nil, "No new entry."
	}
	n := len(fresh)
	fresh = slices.DeleteFunc(fresh, func(i Item) bool {
		t := i.Title + "\n" + i.Text
		return !Has(words, t) || len(Words(ignore)) > 0 && Has(ignore, t)
	})
	if len(fresh) == 0 {
		return nil, "New: " + itoa(n) + ", but none fits your words."
	}
	if len(fresh) == 1 {
		return fresh, "1 new entry."
	}
	return fresh, itoa(len(fresh)) + " new entries."
}
