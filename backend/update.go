package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

const kindleVersion = "v1.5.0"
const releaseURL = "https://api.github.com/repos/luisyr1/bookorbit-kindle/releases/latest"
const downloadRoot = "https://github.com/luisyr1/bookorbit-kindle/releases/download/"
const maxUpdate = 24 << 20

var stableTag = regexp.MustCompile(`^v([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})$`)

func newer(tag, current string) bool {
	a, b := stableTag.FindStringSubmatch(tag), stableTag.FindStringSubmatch(current)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

type updateAsset struct {
	Name   string
	Digest string
	Size   int64
}
type updateRelease struct {
	Tag    string `json:"tag_name"`
	Assets []updateAsset
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	if !s.updateMu.TryLock() {
		writeErr(w, 409, "Actualización en curso")
		return
	}
	defer s.updateMu.Unlock()
	// No BookOrbit credentials, cookies or user-supplied URLs.
	client := &http.Client{Transport: s.client.http.Transport, Timeout: 3 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || req.URL.Scheme != "https" || req.URL.Hostname() != "release-assets.githubusercontent.com" {
			return fmt.Errorf("destino de descarga inesperado")
		}
		return nil
	}}
	res, err := client.Get(releaseURL)
	if err != nil {
		writeErr(w, 502, "No se pudo contactar con GitHub")
		return
	}
	defer res.Body.Close()
	var rel updateRelease
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&rel) != nil || !stableTag.MatchString(rel.Tag) {
		writeErr(w, 502, "Versión de GitHub no disponible")
		return
	}
	available := newer(rel.Tag, kindleVersion)
	var asset updateAsset
	for _, a := range rel.Assets {
		if a.Name == "bookorbit-kindle-"+rel.Tag+"-update-armhf.zip" {
			asset = a
		}
	}
	if available && (asset.Size <= 0 || asset.Size > maxUpdate || !regexp.MustCompile("^sha256:[0-9a-f]{64}$").MatchString(asset.Digest)) {
		writeErr(w, 409, "La versión publicada aún no tiene paquete de actualización compatible")
		return
	}
	if r.Method == "GET" {
		writeJSON(w, 200, map[string]any{"current": kindleVersion, "latest": rel.Tag, "available": available, "size": asset.Size})
		return
	}
	if !available || r.URL.Query().Get("version") != rel.Tag || s.localSession == "" || s.state.dataDir != "/mnt/us/bookorbit" {
		writeErr(w, 409, "Vuelve a buscar actualizaciones desde el Kindle")
		return
	}
	dl, err := client.Get(downloadRoot + rel.Tag + "/" + asset.Name)
	if err != nil {
		writeErr(w, 502, "No se pudo descargar la actualización")
		return
	}
	defer dl.Body.Close()
	if dl.StatusCode != 200 {
		writeErr(w, 502, "Paquete de actualización no disponible")
		return
	}
	if err = applyUpdate("/mnt/us", dl.Body, asset); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"installed": true})
}

func applyUpdate(root string, src io.Reader, asset updateAsset) error {
	stage, err := os.MkdirTemp(filepath.Join(root, "bookorbit"), ".update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	file, err := os.Create(filepath.Join(stage, "update.zip"))
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(src, maxUpdate+1))
	if err != nil || n > maxUpdate || n != asset.Size || fmt.Sprintf("sha256:%x", hash.Sum(nil)) != asset.Digest {
		return fmt.Errorf("descarga incompleta o SHA-256 incorrecto")
	}
	z, err := zip.NewReader(file, n)
	if err != nil {
		return err
	}
	// Only update the native client, launcher and Mesquite files. Never unpack data.
	required := map[string]bool{"documents/BookOrbit.sh": true, "bookorbit/bin/bookorbitd": true, "bookorbit/ui/.version": true, "bookorbit/ui/config.xml": true, "bookorbit/ui/index.html": true, "bookorbit/ui/app.js": true, "bookorbit/ui/session.js": true, "bookorbit/ui/style.css": true, "bookorbit/ui/assets/inter.ttf": true, "bookorbit/ui/assets/libre-baskerville.ttf": true, "bookorbit/ui/assets/inter-OFL.txt": true, "bookorbit/ui/assets/libre-baskerville-OFL.txt": true}
	remaining := int64(32 << 20)
	for _, f := range z.File {
		if !required[f.Name] || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 || f.UncompressedSize64 > uint64(remaining) {
			return fmt.Errorf("contenido no válido")
		}
		delete(required, f.Name)
		path := filepath.Join(stage, f.Name)
		if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(path)
		if err != nil {
			in.Close()
			return err
		}
		size, copyErr := io.Copy(out, io.LimitReader(in, remaining+1))
		in.Close()
		syncErr := out.Sync()
		closeErr := out.Close()
		if copyErr != nil || syncErr != nil || closeErr != nil || size != int64(f.UncompressedSize64) {
			return fmt.Errorf("no se pudo guardar la actualización")
		}
		remaining -= size
	}
	if len(required) != 0 {
		return fmt.Errorf("faltan archivos de la aplicación")
	}
	backup, err := os.MkdirTemp(filepath.Join(root, "bookorbit"), ".previous-")
	if err != nil {
		return err
	}
	paths := []string{"bookorbit/ui", "bookorbit/bin/bookorbitd", "documents/BookOrbit.sh"}
	for i, name := range paths {
		dest := filepath.Join(root, name)
		old := filepath.Join(backup, filepath.Base(name))
		err = os.Rename(dest, old)
		if err == nil {
			err = os.Rename(filepath.Join(stage, name), dest)
			if err != nil {
				_ = os.Rename(old, dest)
			}
		}
		if err != nil {
			for j := i - 1; j >= 0; j-- {
				prev := paths[j]
				_ = os.Rename(filepath.Join(root, prev), filepath.Join(stage, prev))
				_ = os.Rename(filepath.Join(backup, filepath.Base(prev)), filepath.Join(root, prev))
			}
			return fmt.Errorf("instalación interrumpida, revisa la copia en %s: %w", backup, err)
		}
	}
	return nil
}
