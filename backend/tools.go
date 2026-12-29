package main

import (
	"context"
	"fmt"
	"golang.org/x/net/html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const fontFolder = "/mnt/us/fonts"

func fontFiles(root string) []string {
	files, _ := os.ReadDir(root)
	names := []string{}
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.Name()))
		if ext != ".ttf" && ext != ".otf" {
			continue
		}
		info, err := f.Info()
		if err == nil && info.Mode().IsRegular() && info.Size() <= 8<<20 {
			names = append(names, f.Name())
		}
	}
	return names
}

var wordPattern = regexp.MustCompile(`^[\pL\pM-]{1,60}$`)

func (s *Server) handleTools(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch q.Get("op") {
	case "fonts":
		writeJSON(w, 200, fontFiles(fontFolder))
	case "font":
		for _, name := range fontFiles(fontFolder) {
			if q.Get("name") == name {
				raw, err := os.ReadFile(filepath.Join(fontFolder, name))
				if err == nil {
					writeJSON(w, 200, map[string]any{"bytes": raw})
					return
				}
			}
		}
		writeErr(w, 404, "Fuente no encontrada")
	case "dictionary":
		word := strings.ToLower(q.Get("word"))
		if !wordPattern.MatchString(word) {
			writeErr(w, 400, "Revisa la palabra")
			return
		}
		var out struct {
			Parse struct {
				Text string `json:"text"`
			}
		}
		path := "https://es.wiktionary.org/w/api.php?action=parse&format=json&formatversion=2&redirects=1&prop=text&page=" + url.QueryEscape(word)
		if s.publicJSON(r, path, &out) != nil {
			writeErr(w, 502, "No se pudo consultar Wikcionario")
			return
		}
		writeJSON(w, 200, definitions(out.Parse.Text))
	case "find":
		s.findText(w, r)
	default:
		writeErr(w, 400, "Acción inválida")
	}
}

func definitions(raw string) []string {
	doc, _ := html.Parse(strings.NewReader(raw))
	defs := []string{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil || len(defs) >= 5 {
			return
		}
		if n.Type == html.ElementNode && n.Data == "dd" && n.Parent != nil && n.Parent.Data == "dl" {
			var line strings.Builder
			var collect func(*html.Node)
			collect = func(t *html.Node) {
				if t.Type == html.TextNode {
					line.WriteString(t.Data)
					return
				}
				if t.Data == "ul" || t.Data == "dl" || t.Data == "sup" || t.Data == "script" || t.Data == "style" {
					return
				}
				for c := t.FirstChild; c != nil; c = c.NextSibling {
					collect(c)
				}
			}
			collect(n)
			if text := strings.Join(strings.Fields(line.String()), " "); text != "" {
				defs = append(defs, text)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return defs
}

func excerpt(raw, q string) string {
	text := strings.Join(strings.Fields(strings.ReplaceAll(raw, "\u00ad", "")), " ")
	lower := strings.ToLower(text)
	at := strings.Index(lower, q)
	if at < 0 {
		return ""
	}
	start := len([]rune(lower[:at]))
	chars := []rune(text)
	return string(chars[max(0, start-28):min(len(chars), start+len([]rune(q))+55)])
}
func chapterText(raw string) string {
	z := html.NewTokenizer(strings.NewReader(raw))
	var text strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			return text.String()
		case html.TextToken:
			text.Write(z.Text())
		case html.EndTagToken, html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "p", "br", "div", "h1", "h2", "h3", "li":
				text.WriteString(" ")
			}
		}
	}
}

// BookOrbit may return a synopsis as HTML. The interface shows it as plain text.
func plainText(raw string) string {
	return strings.Join(strings.Fields(chapterText(raw)), " ")
}

// Search in short batches so the reader can cancel without indexing an entire book.
func (s *Server) findText(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	id, _ := strconv.Atoi(params.Get("file"))
	pos, _ := strconv.Atoi(params.Get("start"))
	q := strings.ToLower(strings.Join(strings.Fields(params.Get("q")), " "))
	b, ok := s.state.GetLocalBook(id)
	if !ok || pos < 0 || len(q) < 1 || len(q) > 256 {
		writeErr(w, 400, "Revisa la búsqueda")
		return
	}
	hits := []map[string]any{}
	total := 0
	hit := func(i int, label, raw string) {
		if snippet := excerpt(raw, q); snippet != "" {
			hits = append(hits, map[string]any{"index": i, "label": label, "snippet": snippet})
		}
	}
	switch b.Format {
	case "epub", "kepub":
		ep, err := s.epub.Open(id, b.FilePath)
		if err != nil {
			writeErr(w, 500, "No se pudo abrir el libro")
			return
		}
		total = len(ep.meta.Spine)
		for end := pos + 6; pos < total && pos < end && r.Context().Err() == nil; pos++ {
			ch, err := ep.getChapter(pos, "", "")
			if err != nil {
				writeErr(w, 500, "No se pudo leer el capítulo")
				return
			}
			hit(pos, ch.Title, chapterText(ch.HTML))
		}
	case "pdf":
		meta, err := s.pdf.GetMeta(id, b.FilePath)
		if err != nil {
			writeErr(w, 500, "No se pudo abrir el PDF")
			return
		}
		total = meta.PageCount
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if pos < total {
			end := min(total, pos+10)
			raw, err := s.pdf.mutoolCmd(ctx, "draw", "-F", "txt", "-o", "-", b.FilePath, fmt.Sprintf("%d-%d", pos+1, end)).Output()
			if err != nil {
				writeErr(w, 500, "No se pudo extraer el texto del PDF")
				return
			}
			for i, page := range strings.Split(string(raw), "\f") {
				if pos+i >= end {
					break
				}
				hit(pos+i, fmt.Sprintf("Página %d", pos+i+1), page)
			}
			pos = end
		}
	}
	writeJSON(w, 200, map[string]any{"hits": hits, "next": pos, "total": total})
}
