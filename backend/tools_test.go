package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestReadingTools(t *testing.T) {
	if got := excerpt(chapterText("<p>Mi <em>ár</em>bol</p><p>azul</p>"), "árbol azul"); got != "Mi árbol azul" {
		t.Fatal(got)
	}
	if excerpt("ca\u00adsa", "casa") != "casa" {
		t.Fatal("soft hyphen")
	}
	defs := definitions("<dl><dt>1</dt><dd>Una <a>casa</a><script>noise</script><ul><li>Extra</li></ul></dd></dl>")
	if len(defs) != 1 || defs[0] != "Una casa" {
		t.Fatal(defs)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Regular.ttf"), []byte("test"), 0600)
	os.Symlink("/etc/hosts", filepath.Join(dir, "link.otf"))
	if names := fontFiles(dir); len(names) != 1 || names[0] != "Regular.ttf" {
		t.Fatal(names)
	}
}

func TestSynopsisIsPlainText(t *testing.T) {
	for raw, want := range map[string]string{
		"": "",
		"Sin etiquetas.\nDos líneas, 2 < 3 y 5 > 4": "Sin etiquetas. Dos líneas, 2 < 3 y 5 > 4",
		"<div><p style=\"font-weight: 600\">Uno &amp; dos.</p><p>Tres<br/>cuatro&nbsp;&#8212; <em>cin</em>co</p></div>": "Uno & dos. Tres cuatro — cinco",
	} {
		s := fakeSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{"id": 1, "title": "Libro", "description": raw})
		})
		w := httptest.NewRecorder()
		s.handleBookDetail(w, httptest.NewRequest(http.MethodGet, "/api/book/1", nil), 1)
		var got struct{ Book EnrichedBook }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Book.Description != want {
			t.Errorf("got %q, want %q (%v)", got.Book.Description, want, err)
		}
	}
}
