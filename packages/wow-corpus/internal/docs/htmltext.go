package docs

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var skipTags = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Iframe: true,
	atom.Svg: true, atom.Button: true, atom.Form: true, atom.Nav: true,
}

var blockTags = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Br: true, atom.Li: true, atom.Tr: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Blockquote: true, atom.Pre: true, atom.Table: true, atom.Ul: true, atom.Ol: true,
	atom.Section: true, atom.Article: true, atom.Td: true, atom.Th: true,
}

var spaces = regexp.MustCompile(`[ \t ]+`)
var blankLines = regexp.MustCompile(`\n\s*\n+`)

// HTMLText turns an HTML fragment into plain text: one line per block, no
// scripts, and (skipQuotes) no quoted posts (Discourse's aside.quote), which
// are other documents' text.
func HTMLText(fragment string, skipQuotes bool) string {
	n, err := html.Parse(strings.NewReader("<body>" + fragment + "</body>"))
	if err != nil {
		return ""
	}
	return nodeText(n, skipQuotes)
}

// NodeText is HTMLText for a parsed node.
func NodeText(n *html.Node) string { return nodeText(n, false) }

func nodeText(n *html.Node, skipQuotes bool) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
			return
		case html.ElementNode:
			if skipTags[n.DataAtom] {
				return
			}
			if skipQuotes && n.DataAtom == atom.Aside && HasClass(n, "quote") {
				return
			}
			if blockTags[n.DataAtom] {
				b.WriteByte('\n')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && blockTags[n.DataAtom] {
			b.WriteByte('\n')
		}
	}
	walk(n)
	var lines []string
	for _, l := range strings.Split(b.String(), "\n") {
		lines = append(lines, strings.TrimSpace(spaces.ReplaceAllString(l, " ")))
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n"))
}

// HasClass reports whether n's class attribute lists c.
func HasClass(n *html.Node, c string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, f := range strings.Fields(a.Val) {
				if f == c {
					return true
				}
			}
		}
	}
	return false
}

// Find returns the first element under n for which match is true.
func Find(n *html.Node, match func(*html.Node) bool) *html.Node {
	if n.Type == html.ElementNode && match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := Find(c, match); f != nil {
			return f
		}
	}
	return nil
}
