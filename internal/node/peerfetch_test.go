package node

import (
	"strings"
	"testing"
)

func TestParseNodeRef(t *testing.T) {
	for in, want := range map[string][2]string{
		"58310427":                               {"58310427", ""},
		"58310427.mdoc.us":                       {"58310427", ""},
		"https://58310427.mdoc.us/":              {"58310427", ""},
		"https://58310427.mdoc.us/menu.html?x=1": {"58310427", "/menu.html"},
		"https://58310427.mdoc.us/#/photos/":     {"58310427", "/photos/"},
		"ABCD1234.mdoc.us/x":                     {"abcd1234", "/x"},
	} {
		id, p, err := ParseNodeRef(in)
		if err != nil || id != want[0] || p != want[1] {
			t.Errorf("%q: %q %q %v, want %q %q", in, id, p, err, want[0], want[1])
		}
	}
	for _, bad := range []string{"", "1234567", "ilo12345", "https://example.com/", "58310427@evil"} {
		if _, _, err := ParseNodeRef(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPageText(t *testing.T) {
	title, text, links := PageText([]byte(`<html><head><title>Fern &amp; Crumb</title><style>x{}</style></head>
<body><h1>Menu</h1><p>Bread <b>daily</b>.</p><script>alert(1)</script>
<a href="/hours.html">Hours</a> <a href="https://example.com/x#y">out</a> <a href="mailto:a@b">mail</a>
<input type="hidden" name="t"><input type="email" placeholder="you@example.com"></body></html>`), nil)
	if title != "Fern & Crumb" || !strings.Contains(text, "# Menu") || !strings.Contains(text, "Bread daily.") ||
		strings.Contains(text, "alert") || strings.Contains(text, "x{}") || !strings.Contains(text, "[email field you@example.com]") {
		t.Fatalf("title %q text:\n%s", title, text)
	}
	if strings.Join(links, " ") != "https://example.com/x" { // no base: relative links can't be resolved
		t.Fatalf("links %q", links)
	}
}
