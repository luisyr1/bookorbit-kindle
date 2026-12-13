package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Device preferences and pending jobs belong to a verified server/user pair.
type deskCommand struct {
	Op                      string
	Scope                   string
	ID, Page, Limit, Rating int
	Revision                uint64
	Query, Key              string
	Value                   json.RawMessage
	Work                    struct {
		Title    string   `json:"title"`
		Authors  []string `json:"authors,omitempty"`
		ISBN     string   `json:"isbn13,omitempty"`
		Language string   `json:"language,omitempty"`
		Formats  []string `json:"preferredFormats,omitempty"`
		Kind     string   `json:"mediaKind"`
	}
}

func (d deskCommand) route() (string, string, any) {
	base := "/api/v1/book-requests"
	admin := "/api/v1/admin/book-requests"
	if d.Page < 1 {
		d.Page = 1
	}
	if d.Limit < 1 || d.Limit > 100 {
		d.Limit = 5
	}
	query := fmt.Sprintf("?mediaKind=ebook&page=%d&limit=%d", d.Page, d.Limit)
	switch d.Op {
	case "available":
		return "GET", base + query + "&status=available", nil
	case "mine":
		return "GET", base + query, nil
	case "queue":
		return "GET", admin + query + "&status=pending", nil
	case "check", "submit":
		w := d.Work
		w.Kind = "ebook"
		w.Title = strings.TrimSpace(w.Title)
		if w.Title == "" || len(w.Formats) > 1 || len(w.Formats) == 1 && w.Formats[0] != "epub" && w.Formats[0] != "pdf" {
			break
		}
		if d.Op == "submit" {
			return "POST", base, w
		}
		item := map[string]string{"title": w.Title, "mediaKind": w.Kind}
		if len(w.Authors) > 0 {
			item["author"] = w.Authors[0]
		}
		if w.ISBN != "" {
			item["isbn13"] = w.ISBN
		}
		return "POST", base + "/availability", map[string]any{"items": []any{item}}
	case "approve", "reject", "cancel":
		if d.ID > 0 {
			if d.Op != "cancel" {
				base = admin
			}
			return "POST", fmt.Sprintf("%s/%d/%s", base, d.ID, d.Op), struct{}{}
		}
	}
	return "", "", nil
}

func (s *Server) handleDesk(w http.ResponseWriter, r *http.Request) {
	var d deskCommand
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&d) != nil {
		writeErr(w, 400, "Petición inválida")
		return
	}
	if d.Op == "search" {
		q := strings.TrimSpace(d.Query)
		if q == "" || len(q) > 500 {
			writeErr(w, 400, "Escribe un título, autor o ISBN")
			return
		}
		if d.Page < 1 {
			d.Page = 1
		}
		path := fmt.Sprintf("https://openlibrary.org/search.json?fields=title,author_name,isbn,first_publish_year&limit=5&page=%d&q=%s", d.Page, url.QueryEscape(q))
		var out json.RawMessage
		if err := s.publicJSON(r, path, &out); err != nil {
			writeErr(w, 502, "No se pudo consultar Open Library. Puedes pedirlo a mano.")
			return
		}
		writeJSON(w, 200, out)
		return
	}
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	cfg := s.ensureDownloadOwner()
	scope := cfg.progressScope()
	if scope == "" || d.Op != "desk" && d.Scope != scope {
		writeErr(w, 409, "Comprueba tu sesión y vuelve a abrir esta sección")
		return
	}
	if d.Op == "desk" || d.Op == "save" || d.Op == "finishedJob" || d.Op == "finish" || d.Op == "retire" {
		path := filepath.Join(s.state.dataDir, "desk-"+scope+".json")
		data := map[string]json.RawMessage{}
		if readReadingFile(path, &data) != nil || data == nil {
			writeErr(w, 500, "No se pudieron leer las preferencias")
			return
		}
		if d.Op == "finish" || d.Op == "retire" {
			b, ok := s.state.GetLocalBook(d.ID)
			if !ok || b.ProgressScope != scope || b.BookID <= 0 || d.Rating < 0 || d.Rating > 5 {
				writeErr(w, 409, "Comprueba la copia y la cuenta")
				return
			}
			var entries []completedBook
			if data["completed"] != nil && json.Unmarshal(data["completed"], &entries) != nil {
				writeErr(w, 500, "No se pudo leer el historial")
				return
			}
			var existing *completedBook
			for i := range entries {
				if entries[i].BookID == b.BookID {
					existing = &entries[i]
					break
				}
			}
			if d.Op == "retire" {
				var opts struct{ Cleanup bool }
				p, found := s.state.GetScopedProgress(scope, b.FileID)
				if json.Unmarshal(data["auto"], &opts) != nil || !opts.Cleanup || existing == nil || existing.FileID != b.FileID || !existing.Opened.Equal(b.LastOpenedAt) || !existing.Downloaded.Equal(b.DownloadedAt) || !found || !safeToRetire(b, p, d.Revision, s.state.BookFilePath(b.BookID, b.FileID, b.Format)) {
					writeErr(w, 409, "Se conserva la copia hasta confirmar el progreso")
					return
				}
				if s.epub != nil {
					s.epub.Evict(b.FileID)
				}
				if err := s.state.retireCopy(b, p); err != nil {
					writeErr(w, 409, "No se pudo retirar la copia")
					return
				}
				writeJSON(w, 200, map[string]bool{"ok": true})
				return
			}
			if existing == nil {
				entries = append([]completedBook{{BookID: b.BookID, FileID: b.FileID, Title: b.Title, Date: time.Now().Format(time.DateOnly), Rating: d.Rating, Opened: b.LastOpenedAt, Downloaded: b.DownloadedAt}}, entries...)
			} else {
				existing.FileID = b.FileID
				existing.Opened = b.LastOpenedAt
				existing.Downloaded = b.DownloadedAt
				if d.Rating != 0 {
					existing.Rating = d.Rating
				}
			}
			d.Key = "completed"
			d.Value, _ = json.Marshal(entries)
		}

		if d.Op == "finishedJob" {
			var jobs, remaining []int
			if json.Unmarshal(data["jobs"], &jobs) != nil {
				writeErr(w, 400, "Lista inválida")
				return
			}
			for _, id := range jobs {
				if id != d.ID {
					remaining = append(remaining, id)
				}
			}
			d.Value, _ = json.Marshal(remaining)
			d.Key = "jobs"
		}
		if d.Op != "desk" {
			switch d.Key {
			case "jobs", "wishes", "genres", "goals", "auto":
			case "completed":
				if d.Op != "finish" {
					writeErr(w, 400, "Acción inválida")
					return
				}
			default:
				writeErr(w, 400, "Ajuste inválido")
				return
			}
			data[d.Key] = d.Value
			if atomicWriteJSON(path, data) != nil {
				writeErr(w, 500, "No se pudo guardar")
				return
			}
		}
		writeJSON(w, 200, map[string]any{"scope": scope, "data": data, "user": cfg.ProgressUserID})
		return
	}
	method, path, body := d.route()
	if method == "" {
		writeErr(w, 400, "Revisa los datos")
		return
	}
	var out json.RawMessage
	if err := s.client.doJSON(method, path, body, &out); err != nil {
		msg := "No se pudo completar la petición. Comprueba la conexión y la versión de BookOrbit."
		if strings.Contains(err.Error(), "HTTP 403") {
			msg = "Tu cuenta no tiene permiso para esta acción"
		}
		if strings.Contains(err.Error(), "HTTP 400") || strings.Contains(err.Error(), "HTTP 409") {
			msg = "El servidor rechazó los datos. Revisa la petición y actualiza la lista."
		}
		writeErr(w, 502, msg)
		return
	}
	if len(out) == 0 {
		out = json.RawMessage("{}")
	}
	writeJSON(w, 200, out)
}

// Public lookups use fixed destinations and never receive BookOrbit credentials.
func (s *Server) publicJSON(r *http.Request, path string, out any) error {
	req, err := http.NewRequestWithContext(r.Context(), "GET", path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "BookOrbitKindle/"+kindleVersion+" (https://github.com/luisyr1/bookorbit-kindle)")
	res, err := s.client.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(out)
}

type completedBook struct {
	Opened     time.Time `json:"opened"`
	Downloaded time.Time `json:"downloaded"`
	BookID     int       `json:"id"`
	FileID     int       `json:"fileId"`
	Title      string    `json:"title"`
	Date       string    `json:"date"`
	Rating     int       `json:"rating"`
}

func safeToRetire(b *LocalBook, p *LocalProgress, revision uint64, expected string) bool {
	return b.ProgressScope != "" && b.ProgressScope == p.ProgressScope && p.FileID == b.FileID && p.BookID == b.BookID && b.FilePath == expected && p.Percentage >= 99.9 && !p.Dirty && p.LastSyncedAt != "" && p.Revision == revision && revision > 0
}

// Recheck under the state lock. Keep progress, annotations and server files intact.
func (s *StateStore) retireCopy(b *LocalBook, p *LocalProgress) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := keyFor(b.FileID)
	live := s.state.Books[key]
	cur := s.state.Progress[progressKey(b.ProgressScope, b.FileID)]
	if live == nil || cur == nil || live.LastOpenedAt != b.LastOpenedAt || live.DownloadedAt != b.DownloadedAt || !safeToRetire(live, cur, p.Revision, b.FilePath) {
		return os.ErrInvalid
	}
	if err := os.Remove(live.FilePath); err != nil {
		return err
	}
	delete(s.state.Books, key)
	_ = os.RemoveAll(filepath.Join(s.cacheDir, "pdf", key))
	return s.saveLocked()
}
