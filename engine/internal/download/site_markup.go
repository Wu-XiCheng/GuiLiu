package download

import (
	"bytes"
	"io"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

var cssLink = regexp.MustCompile(`(?i)\burl\(\s*(?:"([^"]*)"|'([^']*)'|([^'")]*))\s*\)|(@import\s+)["']([^"']+)["']`)

const offlineCSP = "default-src 'none'; img-src file: data:; style-src file: 'unsafe-inline'; font-src file: data:; media-src file:; base-uri 'none'; form-action 'none'"

func (c *siteCapture) processLinks(item *siteResource, data []byte, rewrite bool) []byte {
	link := func(raw string, page bool) string {
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "#") {
			return raw
		}
		address, fragment := c.resolve(item.address, raw)
		if raw == "" || address == nil {
			return ""
		}
		if !rewrite {
			depth := item.depth
			if page {
				depth++
			}
			c.enqueue(item.address, raw, depth, page)
			return raw
		}
		if saved := c.saved[address.String()]; saved != nil {
			if fragment != "" {
				return saved.name + "#" + fragment
			}
			return saved.name
		}
		return ""
	}
	if strings.HasSuffix(item.name, ".css") {
		return []byte(rewriteCSS(string(data), link))
	}
	if !strings.HasSuffix(item.name, ".html") {
		return data
	}
	var reader io.Reader = bytes.NewReader(data)
	if decoded, err := charset.NewReader(reader, item.header); err == nil {
		reader = decoded
	}
	root, err := html.Parse(reader)
	if err != nil {
		return []byte("<!doctype html><p>Invalid page</p>")
	}
	cleanOffline(root, link)
	var out bytes.Buffer
	_ = html.Render(&out, root)
	return out.Bytes()
}

func rewriteCSS(css string, link func(string, bool) string) string {
	return cssLink.ReplaceAllStringFunc(css, func(match string) string {
		groups := cssLink.FindStringSubmatch(match)
		if groups[4] != "" {
			if address := link(groups[5], false); address != "" {
				return `@import "` + address + `"`
			}
			return "@import \"data:text/css,\""
		}
		for _, candidate := range groups[1:4] {
			if candidate != "" {
				if address := link(candidate, false); address != "" {
					return `url("` + address + `")`
				}
			}
		}
		return `url("data:,")`
	})
}

func cleanOffline(node *html.Node, link func(string, bool) string) {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type == html.ElementNode && (child.Namespace != "" || blockedMarkup(child.Data)) {
			node.RemoveChild(child)
		} else {
			if child.Type == html.ElementNode {
				rewriteMarkupAttrs(child, link)
			}
			cleanOffline(child, link)
		}
		child = next
	}
	if node.Type != html.ElementNode {
		return
	}
	switch node.Data {
	case "head":
		meta := func(attrs ...html.Attribute) *html.Node {
			return &html.Node{Type: html.ElementNode, Data: "meta", Attr: attrs}
		}
		node.InsertBefore(meta(html.Attribute{Key: "http-equiv", Val: "Content-Security-Policy"},
			html.Attribute{Key: "content", Val: offlineCSP}), node.FirstChild)
		node.InsertBefore(meta(html.Attribute{Key: "charset", Val: "utf-8"}), node.FirstChild)
	case "style":
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.TextNode {
				child.Data = rewriteCSS(child.Data, link)
			}
		}
	}
}

func blockedMarkup(name string) bool {
	switch name {
	case "meta", "script", "iframe", "frame", "frameset", "object", "embed", "applet",
		"noscript", "template", "base", "portal", "fencedframe":
		return true
	default:
		return false
	}
}

func rewriteMarkupAttrs(node *html.Node, link func(string, bool) string) {
	relevantLink := false
	if node.Data == "link" {
		for _, a := range node.Attr {
			for _, value := range strings.Fields(strings.ToLower(a.Val)) {
				if a.Key == "rel" && (value == "stylesheet" || value == "icon") {
					relevantLink = true
				}
			}
		}
	}
	attrs := node.Attr[:0]
	for _, a := range node.Attr {
		if a.Namespace != "" || strings.HasPrefix(a.Key, "on") {
			continue
		}
		switch a.Key {
		case "href":
			page := node.Data == "a" || node.Data == "area"
			if !page && !relevantLink {
				continue
			}
			a.Val = link(a.Val, page)
		case "src", "poster", "background":
			switch node.Data {
			case "img", "audio", "video", "source", "track", "body", "input", "table", "td":
				a.Val = link(a.Val, false)
			default:
				continue
			}
		case "srcset":
			if node.Data != "img" && node.Data != "source" {
				continue
			}
			var candidates []string
			for _, option := range strings.Split(a.Val, ",") {
				fields := strings.Fields(option)
				if len(fields) == 0 {
					continue
				}
				resolved := link(fields[0], false)
				if resolved != "" {
					candidates = append(candidates, strings.Join(append([]string{resolved}, fields[1:]...), " "))
				}
			}
			a.Val = strings.Join(candidates, ", ")
		case "style":
			a.Val = rewriteCSS(a.Val, link)
		case "action", "formaction", "ping", "cite", "target", "manifest", "srcdoc", "data", "integrity", "crossorigin":
			continue
		default:
			attrs = append(attrs, a)
			continue
		}
		if a.Val != "" {
			attrs = append(attrs, a)
		}
	}
	if node.Data == "form" {
		node.Data, node.DataAtom = "div", 0
	}
	node.Attr = attrs
}
