// Package look turns web pages, feeds and JSON answers into small comparable
// pieces and says what changed. It makes no requests itself.
package look

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
)

// MaxLines is the longest page that is compared.
const MaxLines = 6000

// Page is the readable text of a web page.
type Page struct {
	Title string
	Lines []string
}

// step is one part of a selector such as main .price or tr#total.
type step struct{ tag, id, class string }

var stepRe = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9-]*)?([#.])?([\w-]+)?$`)

// Selector checks a part of a page, written as tag, #id, .class, tag.class or several of them with spaces.
func Selector(s string) ([]step, error) {
	out := []step{}
	for _, f := range strings.Fields(s) {
		m := stepRe.FindStringSubmatch(f)
		if m == nil || (m[2] == "") != (m[3] == "") {
			return nil, errors.New("write the part like #price, .news or main .price")
		}
		x := step{tag: strings.ToLower(m[1])}
		if m[2] == "#" {
			x.id = m[3]
		} else {
			x.class = m[3]
		}
		out = append(out, x)
	}
	return out, nil
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func (x step) fits(n *html.Node) bool {
	return n.Type == html.ElementNode && (x.tag == "" || n.Data == x.tag) && (x.id == "" || attr(n, "id") == x.id) && (x.class == "" || slices.Contains(strings.Fields(attr(n, "class")), x.class))
}

func fits(n *html.Node, sel []step) bool {
	if !sel[len(sel)-1].fits(n) {
		return false
	}
	i := len(sel) - 2
	for p := n.Parent; p != nil && i >= 0; p = p.Parent {
		if sel[i].fits(p) {
			i--
		}
	}
	return i < 0
}

var blocks = map[atom.Atom]bool{}

func init() {
	for _, a := range []atom.Atom{atom.P, atom.Div, atom.Br, atom.Li, atom.Ul, atom.Ol, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Tr, atom.Table, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Main, atom.Aside, atom.Dl, atom.Dt, atom.Dd, atom.Pre, atom.Blockquote, atom.Figure, atom.Figcaption, atom.Hr, atom.Form, atom.Fieldset, atom.Option, atom.Button, atom.Details, atom.Summary} {
		blocks[a] = true
	}
}

func hidden(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Svg, atom.Iframe, atom.Object, atom.Head, atom.Nav, atom.Footer, atom.Canvas, atom.Video, atom.Audio, atom.Select, atom.Textarea:
		return true
	}
	for _, a := range n.Attr {
		v := strings.ToLower(strings.ReplaceAll(a.Val, " ", ""))
		if a.Key == "hidden" && v != "until-found" || a.Key == "aria-hidden" && v == "true" || a.Key == "style" && (strings.Contains(v, "display:none") || strings.Contains(v, "visibility:hidden")) {
			return true
		}
	}
	return false
}

// ErrPart says that the chosen part of a page is missing.
var ErrPart = errors.New("the chosen part is not on the page")

var spaces = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")

// Read returns the visible text of an HTML or plain text answer, line by line.
func Read(b []byte, ctype, part string) (Page, error) {
	sel, err := Selector(part)
	if err != nil {
		return Page{}, err
	}
	low := strings.ToLower(ctype)
	isHTML := strings.Contains(low, "html") || strings.HasPrefix(strings.TrimSpace(string(b[:min(len(b), 200)])), "<")
	if !isHTML && low != "" && !strings.HasPrefix(low, "text/") && !strings.Contains(low, "json") && !strings.Contains(low, "xml") {
		return Page{}, errors.New("this address answers with a file, not with a page")
	}
	r, err := charset.NewReader(bytes.NewReader(b), ctype)
	if err != nil {
		return Page{}, errors.New("the page could not be read")
	}
	if !isHTML {
		t, err := io.ReadAll(r)
		if err != nil {
			return Page{}, errors.New("the page could not be read")
		}
		return Page{Lines: tidy(string(t))}, nil
	}
	doc, err := html.Parse(r)
	if err != nil {
		return Page{}, errors.New("the page could not be read")
	}
	p := Page{}
	var find func(*html.Node, atom.Atom) *html.Node
	find = func(n *html.Node, a atom.Atom) *html.Node {
		if n.DataAtom == a {
			return n
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if x := find(c, a); x != nil {
				return x
			}
		}
		return nil
	}
	if h := find(doc, atom.Head); h != nil {
		if t := find(h, atom.Title); t != nil && t.FirstChild != nil {
			p.Title = clipTo(strings.Join(strings.Fields(t.FirstChild.Data), " "), 200)
		}
	}
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(spaces.Replace(n.Data))
			return
		}
		if n.Type == html.ElementNode && hidden(n) {
			return
		}
		block := blocks[n.DataAtom]
		if block {
			sb.WriteByte('\n')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.DataAtom == atom.Td || n.DataAtom == atom.Th {
			sb.WriteString("  ")
		}
		if block {
			sb.WriteByte('\n')
		}
	}
	if len(sel) == 0 {
		walk(doc)
	} else {
		hit := false
		var pick func(*html.Node)
		pick = func(n *html.Node) {
			if fits(n, sel) {
				hit = true
				sb.WriteByte('\n')
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
				sb.WriteByte('\n')
				return
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				pick(c)
			}
		}
		pick(doc)
		if !hit {
			return p, ErrPart
		}
	}
	p.Lines = tidy(sb.String())
	return p, nil
}

// tidy splits text into clean lines without invisible characters.
func tidy(s string) []string {
	out := []string{}
	for _, l := range strings.Split(strings.ToValidUTF8(s, "\uFFFD"), "\n") {
		l = strings.Map(func(r rune) rune {
			switch {
			case r == '\u00a0' || r == '\t' || r == '\r':
				return ' '
			case r < ' ' || r == 0x7f || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2060 && r <= 0x2069 || r == 0xfeff || r == 0xad:
				return -1
			}
			return r
		}, l)
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			if len(l) > 2000 {
				l = l[:2000]
				for !utf8.ValidString(l) {
					l = l[:len(l)-1]
				}
			}
			if out = append(out, l); len(out) == MaxLines {
				break
			}
		}
	}
	return out
}

func clipTo(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
