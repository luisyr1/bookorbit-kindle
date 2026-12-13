package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdate(t *testing.T) {
	if !newer("v1.10.0", "v1.2.0") || newer("v1.2.0", "v1.2.0") || newer("v1.1.1", "v1.2.0") || newer("v2.0.0-rc", "v1.2.0") {
		t.Fatal("invalid version comparison")
	}
	root := t.TempDir()
	write := func(name string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("original"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("bookorbit/bin/bookorbitd")
	write("bookorbit/ui/app.js")
	write("bookorbit/state.json")
	write("bookorbit/config.json")
	pack := func(extra string) []byte {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		names := []string{"bookorbit/bin/bookorbitd", "documents/BookOrbit.sh", "bookorbit/ui/.version", "bookorbit/ui/config.xml", "bookorbit/ui/index.html", "bookorbit/ui/app.js", "bookorbit/ui/session.js", "bookorbit/ui/style.css", "bookorbit/ui/assets/inter.ttf", "bookorbit/ui/assets/libre-baskerville.ttf", "bookorbit/ui/assets/inter-OFL.txt", "bookorbit/ui/assets/libre-baskerville-OFL.txt"}
		if extra != "" {
			names = append(names, extra)
		}
		for _, name := range names {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprint(w, "updated")
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	apply := func(data []byte, corrupt bool) error {
		a := updateAsset{Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data)), Size: int64(len(data))}
		if corrupt {
			a.Digest = "bad"
		}
		return applyUpdate(root, bytes.NewReader(data), a)
	}
	check := func(path, want string) {
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || string(b) != want {
			t.Fatalf("unexpected %s", path)
		}
	}
	if apply(pack(""), true) == nil || apply(pack("bookorbit/config.json"), false) == nil || apply(pack("../x"), false) == nil {
		t.Fatal("accepted invalid package")
	}
	if apply(pack(""), false) == nil {
		t.Fatal("missing launcher should roll back")
	}
	check("bookorbit/ui/app.js", "original")
	check("bookorbit/bin/bookorbitd", "original")
	write("documents/BookOrbit.sh")
	if err := apply(pack(""), false); err != nil {
		t.Fatal(err)
	}
	check("bookorbit/ui/app.js", "updated")
	check("bookorbit/state.json", "original")
	check("bookorbit/config.json", "original")
	if path := os.Getenv("BOOKORBIT_TEST_UPDATE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := apply(data, false); err != nil {
			t.Fatal(err)
		}
		check("bookorbit/state.json", "original")
	}
}
