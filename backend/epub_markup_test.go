package main

import (
	"archive/zip"
	"strings"
	"testing"
)

func TestSanitizeChapterPreservesEInkContent(t *testing.T) {
	ep := &openedEpub{
		meta: EpubMeta{Spine: []EpubSpineItem{
			{Index: 0, Href: "OPS/text/chapter.xhtml"},
			{Index: 1, Href: "OPS/text/notes.xhtml"},
		}},
		byName: map[string]*zip.File{"OPS/images/weather map.png": {}},
	}
	book := `<!doctype html><html><head><title>Metadato</title></head><body>
<h1 id="title" class="chapter" style="text-align:center">Lluvia &amp; sol</h1>
<p>Texto con <em>cursiva</em>, <strong>negrita</strong> y <ruby>雨<rt>lluvia</rt></ruby>.</p>
<a href="notes.xhtml#nota%201">Nota</a><a href="#title">Inicio</a>
<a name="ancla-vieja">Ancla</a>
<img src="../images/weather%20map.png" alt="Mapa &quot;norte&quot;">
<svg><image xlink:href="../images/weather%20map.png"/></svg>
<picture><source srcset="../images/weather%20map.png"><img src="../images/weather%20map.png"></picture>
<a href="https://example.test/poetry">Web del autor</a>
<img src="https://example.test/illustration.png" alt="Ilustración externa">
<img src="//example.test/back-cover.png" alt="Contraportada externa">
<table><tr><td colspan="2">Dos columnas</td></tr></table>
</body></html>`
	got, err := ep.sanitizeChapter([]byte(book), 0, "http://127.0.0.1:4242/api/local/1/epub/asset/", "?session=test")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<h1 id="epub-anchor-title">Lluvia &amp; sol</h1>`, "<em>cursiva</em>", "<strong>negrita</strong>",
		`data-epub-spine="1" data-epub-frag="nota 1"`, `data-epub-spine="0" data-epub-frag="title"`, `id="epub-anchor-ancla-vieja"`,
		`src="http://127.0.0.1:4242/api/local/1/epub/asset/OPS/images/weather%20map.png?session=test"`, "Mapa &#34;norte&#34;",
		"<a>Web del autor</a>", "Ilustración externa", "Contraportada externa", `<td colspan="2">Dos columnas</td>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	for _, not := range []string{"Metadato", "example.test", "style=", "class=", "srcset=", "<svg", "<picture"} {
		if strings.Contains(got, not) {
			t.Errorf("unexpected %q in %s", not, got)
		}
	}
	if strings.Count(got, "<img ") != 3 {
		t.Fatalf("local images not preserved as expected: %s", got)
	}
}
