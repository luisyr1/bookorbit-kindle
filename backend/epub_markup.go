package main

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"path"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Keep book typography under the reader's control. Unknown wrappers keep text
// but contribute no attributes, styles or behavior.
const epubElements = "|a|abbr|address|article|aside|b|bdi|bdo|blockquote|br|caption|cite|code|col|colgroup|dd|del|dfn|div|dl|dt|em|figcaption|figure|footer|h1|h2|h3|h4|h5|h6|header|hr|i|img|ins|kbd|li|main|mark|nav|ol|p|pre|q|rp|rt|ruby|s|samp|section|small|span|strong|sub|sup|table|tbody|td|tfoot|th|thead|time|tr|u|ul|var|wbr|"
const epubVoidElements = "|br|col|hr|img|wbr|"
const epubDropElements = "|applet|audio|base|canvas|embed|frame|frameset|head|iframe|link|meta|noscript|object|script|select|source|style|template|textarea|video|"

func epubAttr(token html.Token, key string) string {
	for _, a := range token.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func localEPUBReference(raw string) (*url.URL, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\\\x00\r\n\t") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.RawQuery != "" ||
		strings.HasPrefix(u.Path, "/") || strings.ContainsAny(u.Path, "\\\x00\r\n\t") {
		return nil, false
	}
	return u, true
}

func epubRasterExtension(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	}
	return false
}

// An allowlist serializer, rather than re-emitting a modified book DOM, keeps
// publisher HTML, external links and remote resources out of the reader.
func (ep *openedEpub) sanitizeChapter(raw []byte, chapterIndex int, assetPrefix, assetSuffix string) (string, error) {
	z := html.NewTokenizer(bytes.NewReader(raw))
	z.SetMaxBuf(1 << 20)
	chapterDir := path.Dir(ep.meta.Spine[chapterIndex].Href)
	spineByPath := make(map[string]int, len(ep.meta.Spine))
	for _, chapter := range ep.meta.Spine {
		spineByPath[chapter.Href] = chapter.Index
	}
	var out strings.Builder
	attr := func(key, val string) {
		out.WriteByte(' ')
		out.WriteString(key)
		out.WriteString("=\"")
		out.WriteString(stdhtml.EscapeString(val))
		out.WriteByte('"')
	}
	localImage := func(ref string) (string, bool) {
		u, ok := localEPUBReference(ref)
		if !ok || u.Path == "" || u.Fragment != "" {
			return "", false
		}
		resolved := resolveEpubPath(chapterDir, u.EscapedPath())
		return assetPrefix + urlPathEscapeSegments(resolved) + assetSuffix, epubRasterExtension(resolved) && ep.byName[resolved] != nil
	}
	// Drop unsupported namespaces and keep only a simple stack of allowlisted
	// wrappers. Never render parser output directly in the browser.
	var open []string
	var blocked string
	var blockedDepth, svgDepth int
	closeTo := func(i int) {
		for j := len(open) - 1; j >= i; j-- {
			out.WriteString("</" + open[j] + ">")
		}
		open = open[:i]
	}
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if err := z.Err(); err != io.EOF {
				return "", fmt.Errorf("capítulo EPUB no legible: %w", err)
			}
			closeTo(0)
			return out.String(), nil
		}
		if tt == html.CommentToken || tt == html.DoctypeToken {
			continue
		}
		n := z.Token()
		tag := n.Data
		if blockedDepth > 0 {
			if tag == blocked {
				if tt == html.StartTagToken {
					blockedDepth++
				} else if tt == html.EndTagToken {
					blockedDepth--
				}
			}
			continue
		}
		if tag == "svg" && tt != html.TextToken {
			if tt == html.StartTagToken {
				svgDepth++
			} else if tt == html.EndTagToken && svgDepth > 0 {
				svgDepth--
			}
			continue
		}
		if svgDepth > 0 {
			// A common Calibre EPUB cover wraps a local raster in SVG.
			// Emit only the raster, never inline SVG markup.
			if tag == "image" && (tt == html.StartTagToken || tt == html.SelfClosingTagToken) {
				href := epubAttr(n, "href")
				if href == "" {
					href = epubAttr(n, "xlink:href")
				}
				if src, ok := localImage(href); ok {
					out.WriteString("<img")
					attr("src", src)
					out.WriteByte('>')
				}
			}
			continue
		}
		if tt == html.TextToken {
			out.WriteString(stdhtml.EscapeString(tag))
			continue
		}
		if tt == html.EndTagToken {
			for i := len(open) - 1; i >= 0; i-- {
				if open[i] == tag {
					closeTo(i)
					break
				}
			}
			continue
		}
		if strings.Contains(epubDropElements, "|"+tag+"|") {
			if tt == html.StartTagToken && !strings.Contains("|base|embed|frame|link|meta|source|", "|"+tag+"|") {
				blocked, blockedDepth = tag, 1
			}
			continue
		}
		allowed := strings.Contains(epubElements, "|"+tag+"|")
		if allowed {
			if tag == "img" {
				src, ok := localImage(epubAttr(n, "src"))
				if !ok {
					out.WriteString(stdhtml.EscapeString(epubAttr(n, "alt")))
					continue
				}
				out.WriteString("<img")
				attr("src", src)
			} else {
				out.WriteByte('<')
				out.WriteString(tag)
			}
			id := epubAttr(n, "id")
			if id == "" && tag == "a" {
				id = epubAttr(n, "name")
			}
			if id != "" {
				attr("id", "epub-anchor-"+id)
			}
			for _, name := range []string{"lang", "title", "aria-label", "alt", "dir"} {
				if v := epubAttr(n, name); v != "" {
					attr(name, v)
				}
			}
			if tag == "td" || tag == "th" || tag == "ol" || tag == "li" {
				for _, name := range []string{"colspan", "rowspan", "start", "value"} {
					if v, err := strconv.Atoi(epubAttr(n, name)); err == nil && v >= 0 && v <= 10000 {
						attr(name, strconv.Itoa(v))
					}
				}
			}
			if tag == "a" {
				if u, ok := localEPUBReference(epubAttr(n, "href")); ok {
					idx := chapterIndex
					if u.Path != "" {
						idx, ok = spineByPath[resolveEpubPath(chapterDir, u.EscapedPath())]
					}
					if ok {
						attr("href", "#")
						attr("data-epub-spine", strconv.Itoa(idx))
						attr("data-epub-frag", u.Fragment)
					}
				}
			}
			out.WriteByte('>')
			if strings.Contains(epubVoidElements, "|"+tag+"|") {
				continue
			}
			if tt == html.SelfClosingTagToken {
				out.WriteString("</" + tag + ">")
				continue
			}
			if len(open) >= 256 {
				return "", fmt.Errorf("capítulo EPUB excede la profundidad admitida")
			}
			open = append(open, tag)
		}
	}
}
