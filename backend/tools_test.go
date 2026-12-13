package main

import (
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
