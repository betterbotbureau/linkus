package node

import (
	"bytes"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// PageText turns an HTML page into readable text for an AI agent: the
// visible text with line breaks at blocks, then the page's links (on the
// same node as plain paths, so the agent can ask for them next). Scripts,
// styles and hidden form fields are dropped. Nothing in it runs.
func PageText(page []byte, base *url.URL) (title, text string, links []string) {
	z := html.NewTokenizer(bytes.NewReader(page))
	var b strings.Builder
	skip := 0
	inTitle := false
	seen := map[string]bool{}
	pendingSpace := false
	space := func() {
		if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, " ") {
			b.WriteByte(' ')
		}
	}
	newline := func() {
		s := b.String()
		if s != "" && !strings.HasSuffix(s, "\n") {
			b.WriteByte('\n')
		}
	}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return strings.TrimSpace(title), tidyLines(b.String()), links
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			switch tag {
			case "script", "style", "noscript", "template", "svg":
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
				continue
			case "title":
				inTitle = tt == html.StartTagToken
				continue
			case "p", "div", "br", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "section", "article",
				"header", "footer", "nav", "main", "form", "table", "ul", "ol", "blockquote", "pre", "hr", "label":
				newline()
				pendingSpace = false
				if tt != html.EndTagToken && strings.HasPrefix(tag, "h") && len(tag) == 2 {
					b.WriteString(strings.Repeat("#", int(tag[1]-'0')) + " ")
				}
			}
			if tt == html.EndTagToken {
				switch tag {
				case "a", "span", "td", "th", "dt", "dd", "button", "em", "strong", "b", "i", "small", "time", "cite", "figcaption":
					pendingSpace = true // "<a>Menu</a><a>Hours</a>" reads as two words
				}
				continue
			}
			if !hasAttr || skip > 0 {
				continue
			}
			var href, typ, alt, placeholder string
			for {
				k, v, more := z.TagAttr()
				switch string(k) {
				case "href":
					href = string(v)
				case "type":
					typ = strings.ToLower(string(v))
				case "alt":
					alt = string(v)
				case "placeholder":
					placeholder = string(v)
				}
				if !more {
					break
				}
			}
			switch tag {
			case "a":
				if l := linkFor(href, base); l != "" && !seen[l] && len(links) < 200 {
					seen[l] = true
					links = append(links, l)
				}
			case "img":
				if alt != "" {
					space()
					b.WriteString("[image: " + alt + "]")
					pendingSpace = true
				}
			case "input":
				if typ != "hidden" {
					space()
					b.WriteString("[" + strings.TrimSpace(typ+" field "+placeholder) + "]")
					pendingSpace = true
				}
			}
		case html.TextToken:
			if skip > 0 {
				continue
			}
			t := string(z.Text())
			if inTitle {
				title += t
				continue
			}
			if f := strings.Join(strings.Fields(t), " "); f != "" {
				lead := strings.TrimLeft(t, " \t\r\n") != t
				if (lead || pendingSpace) && !strings.ContainsAny(f[:1], ".,;:!?)]") {
					space()
				}
				b.WriteString(f)
				pendingSpace = strings.TrimRight(t, " \t\r\n") != t
			} else if t != "" {
				pendingSpace = true
			}
		}
	}
}

// linkFor is a link as the agent should see it: a path on the same node,
// or a full address elsewhere; "" for what isn't a page (mailto:, #top).
func linkFor(href string, base *url.URL) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	if base != nil && u.Host == base.Host {
		p := u.EscapedPath()
		if u.Fragment != "" && strings.HasPrefix(u.Fragment, "/") && (p == "" || p == "/") {
			p = u.Fragment // the shell's own form: /#/photos/
		}
		return p
	}
	u.Fragment = ""
	return u.String()
}

func tidyLines(s string) string {
	var out []string
	blank := false
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
