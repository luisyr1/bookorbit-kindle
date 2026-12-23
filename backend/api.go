package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Server struct {
	pageButtonMu sync.Mutex
	readingMu    sync.Mutex
	updateMu     sync.Mutex
	syncWriteMu  sync.Mutex
	cfg          *ConfigStore
	state        *StateStore
	client       *BookOrbitClient
	epub         *EpubManager
	pdf          *PdfManager
	lockscreen   *LockscreenManager
	localSession string
	uiDir        string
}

type EnrichedBook struct {
	Genres           []string      `json:"genres,omitempty"`
	LocalOnly        bool          `json:"localOnly,omitempty"`
	CanAdoptProgress bool          `json:"canAdoptProgress,omitempty"`
	ID               int           `json:"id"`
	Title            string        `json:"title"`
	Authors          []string      `json:"authors"`
	SeriesName       string        `json:"seriesName,omitempty"`
	SeriesIndex      any           `json:"seriesIndex,omitempty"`
	FileID           int           `json:"fileId"`
	Format           string        `json:"format"`
	SizeBytes        int64         `json:"sizeBytes"`
	HasCover         bool          `json:"hasCover"`
	Downloaded       bool          `json:"downloaded"`
	Progress         float64       `json:"progress"`
	ReadStatus       string        `json:"readStatus,omitempty"`
	Page             int           `json:"page,omitempty"`
	DirtySync        bool          `json:"dirtySync,omitempty"`
	Supported        bool          `json:"supported"`
	AllFiles         []BookFileRef `json:"files,omitempty"`
	Description      string        `json:"description,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func (s *Server) enrichCard(card BookCard) EnrichedBook {
	eb := EnrichedBook{
		ID:          card.ID,
		Genres:      card.Genres,
		Title:       card.Title,
		Authors:     card.Authors,
		SeriesName:  card.SeriesName,
		SeriesIndex: card.SeriesIndex,
		HasCover:    card.HasCover,
		AllFiles:    card.Files,
		Description: card.Description,
	}
	if eb.Title == "" {
		eb.Title = fmt.Sprintf("Libro #%d", card.ID)
	}
	if card.ReadStatus != nil {
		eb.ReadStatus = card.ReadStatus.Status
	}
	if card.ReadingProgress != nil {
		eb.Progress = *card.ReadingProgress
	}

	if f := PickReadableFile(card.Files); f != nil {
		eb.FileID = f.ID
		eb.Format = strings.ToLower(strings.TrimSpace(f.Format))
		if eb.Format == "kepub" {
			eb.Format = "epub"
		}
		if f.SizeBytes != nil {
			eb.SizeBytes = *f.SizeBytes
		}
		eb.Supported = (eb.Format == "epub" || eb.Format == "pdf")
	}

	scope := s.cfg.Get().progressScope()
	if eb.FileID > 0 {
		if lb, ok := s.state.GetLocalBook(eb.FileID); ok && scope != "" && lb.ProgressScope == scope {
			eb.Downloaded = true
		}
		if lp, ok := s.state.GetScopedProgress(scope, eb.FileID); ok && scope != "" {
			// Show local progress if dirty or if server didn't send one
			if lp.Dirty || eb.Progress == 0 || lp.Percentage > 0 {
				if lp.Dirty {
					eb.Progress = lp.Percentage
					eb.DirtySync = true
				} else if card.ReadingProgress == nil {
					eb.Progress = lp.Percentage
				}
			}
			eb.Page = lp.Page
		}
	} else if lb, ok := s.state.GetLocalBookByBookID(card.ID); ok && scope != "" && lb.ProgressScope == scope {
		eb.FileID = lb.FileID
		eb.Format = lb.Format
		eb.SizeBytes = lb.SizeBytes
		eb.Downloaded = true
		eb.Supported = true
		if lp, ok := s.state.GetProgress(lb.FileID); ok {
			eb.Progress = lp.Percentage
			eb.Page = lp.Page
			eb.DirtySync = lp.Dirty
		}
	}
	return eb
}

func (s *Server) localBookToEnriched(lb *LocalBook) EnrichedBook {
	eb := EnrichedBook{
		ID:          lb.BookID,
		Title:       lb.Title,
		Authors:     lb.Authors,
		SeriesName:  lb.SeriesName,
		SeriesIndex: lb.SeriesIndex,
		FileID:      lb.FileID,
		Format:      lb.Format,
		SizeBytes:   lb.SizeBytes,
		HasCover:    lb.HasCover,
		Downloaded:  true,
		Supported:   true,
	}
	cfg := s.cfg.Get()
	scope := cfg.progressScope()
	eb.LocalOnly = scope == "" || lb.ProgressScope != scope
	eb.CanAdoptProgress = lb.ProgressScope == "" && cfg.ServerURL != "" &&
		(cfg.APIKey != "" || cfg.AccessToken != "" || cfg.RefreshToken != "")
	if lp, ok := s.state.GetProgress(lb.FileID); ok {
		eb.Progress = lp.Percentage
		eb.Page = lp.Page
		eb.DirtySync = lp.Dirty
	}
	return eb
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Get()
	hasAuth := cfg.APIKey != "" || cfg.AccessToken != "" || cfg.RefreshToken != ""
	writeJSON(w, 200, map[string]any{
		"ok":          true,
		"serverUrl":   cfg.ServerURL,
		"authMode":    cfg.AuthMode,
		"username":    cfg.Username,
		"hasAuth":     hasAuth,
		"viewMode":    cfg.Reader.ViewMode,
		"pendingSync": len(s.state.DirtyProgressList(s.cfg.Get().progressScope())),
		"downloads":   len(s.state.ListLocalBooks()),
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		cfg := s.cfg.Get()
		writeJSON(w, 200, map[string]any{
			"version":     kindleVersion,
			"serverUrl":   cfg.ServerURL,
			"authMode":    cfg.AuthMode,
			"username":    cfg.Username,
			"deviceLabel": cfg.DeviceLabel,
			"hasApiKey":   cfg.APIKey != "",
			"hasToken":    cfg.AccessToken != "",
			"reader":      cfg.Reader,
			"lockscreen":  s.lockscreen.Status(),
		})
		return
	}
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		ServerURL   *string      `json:"serverUrl"`
		AuthMode    *string      `json:"authMode"`
		APIKey      *string      `json:"apiKey"`
		DeviceLabel *string      `json:"deviceLabel"`
		Reader      *ReaderPrefs `json:"reader"`
		TestAuth    bool         `json:"testAuth"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()

	_, err := s.cfg.Mutate(func(cfg *Config) bool {
		url := cfg.ServerURL
		mode := cfg.AuthMode
		if req.ServerURL != nil {
			url = normalizeServerURL(*req.ServerURL)
		}
		if req.AuthMode != nil && (*req.AuthMode == "apikey" || *req.AuthMode == "password") {
			mode = *req.AuthMode
		}
		if url != cfg.ServerURL || mode != cfg.AuthMode {
			cfg.clearAuth()
		}
		cfg.ServerURL = url
		cfg.AuthMode = mode
		if req.APIKey != nil {
			k := strings.TrimSpace(*req.APIKey)
			if k != "" && (cfg.APIKey != k || cfg.AuthMode != "apikey") {
				cfg.clearAuth()
				cfg.APIKey = k
				cfg.AuthMode = "apikey"
			}
		}
		if req.DeviceLabel != nil && strings.TrimSpace(*req.DeviceLabel) != "" {
			cfg.DeviceLabel = strings.TrimSpace(*req.DeviceLabel)
		}
		if req.Reader != nil {
			cfg.Reader = *req.Reader
		}
		return true
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if req.TestAuth {
		me, err := s.client.AuthMe()
		if err != nil {
			writeErr(w, 401, err.Error())
			return
		}
		if err := s.rememberProgressOwner(me); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		go s.flushDirtyProgress()
		writeJSON(w, 200, map[string]any{"ok": true, "user": me})
		return
	}

	writeJSON(w, 200, map[string]any{"ok": true})
}

// rememberProgressOwner is called only under syncWriteMu, after AuthMe
// verified the currently selected credentials.
func (s *Server) rememberProgressOwner(me *AuthMeResponse) error {
	_, err := s.cfg.Mutate(func(cfg *Config) bool {
		if me.Username != "" {
			cfg.Username = me.Username
		}
		cfg.verifyProgressOwner(me.ID)
		return true
	})
	return err
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		ServerURL string `json:"serverUrl"`
		Username  string `json:"username"`
		Password  string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	me, err := s.client.LoginPassword(req.ServerURL, strings.TrimSpace(req.Username), req.Password)
	if err != nil {
		writeErr(w, 401, err.Error())
		return
	}
	if err := s.rememberProgressOwner(me); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Kick off pending sync flush in background.
	go s.flushDirtyProgress()
	writeJSON(w, 200, map[string]any{"ok": true, "user": me})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	if _, err := s.cfg.Mutate(func(cfg *Config) bool { cfg.clearAuth(); return true }); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleReaderPrefs(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var prefs ReaderPrefs
	if err := json.NewDecoder(r.Body).Decode(&prefs); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	if err := s.cfg.UpdateReader(prefs); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "reader": s.cfg.Get().Reader})
}

func (s *Server) handleLibraries(w http.ResponseWriter, r *http.Request) {
	libs, err := s.client.ListLibraries()
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": libs})
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	// Opportunistically flush pending dirty sync items if any
	go s.flushDirtyProgress()

	online := true
	var errMsg string
	page, err := s.client.QueryBooks("", "lastReadAt", "desc", 0, 12, 0, 0, "")
	if err != nil {
		online = false
		errMsg = err.Error()
		// Fallback to cached library
		if raw, cerr := s.state.LoadLibraryCache(); cerr == nil {
			var cached BooksPage
			if json.Unmarshal(raw, &cached) == nil {
				page = &cached
			}
		}
	} else {
		if raw, merr := json.Marshal(page); merr == nil {
			s.state.SaveLibraryCache(raw)
		}
	}

	var libs []LibraryItem
	if online {
		if l, lerr := s.client.ListLibraries(); lerr == nil {
			libs = l
		}
	}

	var continueReading []EnrichedBook
	var recent []EnrichedBook
	seenContinue := map[int]bool{}
	totalBooks := 0

	// 1. Always surface recently opened local Kindle books first so resuming is 1 tap away!
	locals := s.state.ListLocalBooks()
	sort.Slice(locals, func(i, j int) bool {
		ti, tj := locals[i].LastOpenedAt, locals[j].LastOpenedAt
		if ti.IsZero() {
			ti = locals[i].DownloadedAt
		}
		if tj.IsZero() {
			tj = locals[j].DownloadedAt
		}
		return ti.After(tj)
	})

	serverByID := map[int]EnrichedBook{}
	if page != nil {
		totalBooks = page.Total
		for _, card := range page.Items {
			eb := s.enrichCard(card)
			if !eb.Supported {
				continue
			}
			serverByID[eb.ID] = eb
			if len(recent) < 6 {
				recent = append(recent, eb)
			}
		}
	}

	// Merge locally opened books first (unless marked read on server)
	for _, lb := range locals {
		if lb.LastOpenedAt.IsZero() {
			continue
		}
		eb := s.localBookToEnriched(lb)
		if sb, ok := serverByID[lb.BookID]; ok {
			eb.ReadStatus = sb.ReadStatus
			if !eb.DirtySync && sb.Progress > eb.Progress {
				eb.Progress = sb.Progress
			}
		}
		if eb.ReadStatus == "read" {
			continue
		}
		if !seenContinue[eb.ID] && len(continueReading) < 6 {
			continueReading = append(continueReading, eb)
			seenContinue[eb.ID] = true
		}
	}

	// 2. Add online books currently reading / with any progress (not marked read)
	if page != nil {
		for _, card := range page.Items {
			eb := s.enrichCard(card)
			if !eb.Supported || seenContinue[eb.ID] {
				continue
			}
			isActive := eb.ReadStatus == "reading" || eb.ReadStatus == "rereading" || (eb.Progress > 0 && eb.ReadStatus != "read")
			if isActive && len(continueReading) < 6 {
				continueReading = append(continueReading, eb)
				seenContinue[eb.ID] = true
			}
		}
		// 3. Fallback: if no active unfinished books, still surface the most recently read book
		if len(continueReading) == 0 {
			for _, card := range page.Items {
				eb := s.enrichCard(card)
				if !eb.Supported || seenContinue[eb.ID] {
					continue
				}
				if eb.Progress > 0 || eb.ReadStatus == "read" {
					continueReading = append(continueReading, eb)
					seenContinue[eb.ID] = true
					if len(continueReading) >= 3 {
						break
					}
				}
			}
		}
	}

	// Offline fallback when server cache is empty
	if len(recent) == 0 {
		for _, lb := range locals {
			eb := s.localBookToEnriched(lb)
			if len(recent) < 6 {
				recent = append(recent, eb)
			}
			if !seenContinue[eb.ID] && len(continueReading) < 6 {
				continueReading = append(continueReading, eb)
				seenContinue[eb.ID] = true
			}
		}
	}

	if online {
		go PrefetchCovers(s.client, s.state, append(append([]EnrichedBook{}, continueReading...), recent...))
	}

	writeJSON(w, 200, map[string]any{
		"online":          online,
		"error":           errMsg,
		"continueReading": continueReading,
		"recent":          recent,
		"libraries":       libs,
		"totalBooks":      totalBooks,
		"downloadsCount":  len(locals),
		"pendingSync":     len(s.state.DirtyProgressList(s.cfg.Get().progressScope())),
	})
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	sortField := r.URL.Query().Get("sort")
	sortDir := r.URL.Query().Get("dir")
	formatFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	pageNum, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	libID, _ := strconv.Atoi(r.URL.Query().Get("libraryId"))
	collID, _ := strconv.Atoi(r.URL.Query().Get("collectionId"))
	if size <= 0 || size > 36 {
		size = 9
	}
	if sortField == "" {
		sortField = "addedAt"
	}
	if sortDir == "" {
		sortDir = "desc"
	}

	res, err := s.client.QueryBooks(q, sortField, sortDir, pageNum, size, libID, collID, formatFilter)
	if err != nil {
		// Offline fallback: filter local downloads
		locals := s.state.ListLocalBooks()
		qLower := strings.ToLower(strings.TrimSpace(q))
		var items []EnrichedBook
		for _, lb := range locals {
			if formatFilter != "" && lb.Format != formatFilter {
				continue
			}
			if qLower != "" {
				hay := strings.ToLower(lb.Title + " " + strings.Join(lb.Authors, " "))
				if !strings.Contains(hay, qLower) {
					continue
				}
			}
			items = append(items, s.localBookToEnriched(lb))
		}
		writeJSON(w, 200, map[string]any{
			"online": false,
			"error":  err.Error(),
			"items":  items,
			"total":  len(items),
			"page":   0,
			"size":   size,
		})
		return
	}

	items := make([]EnrichedBook, 0, len(res.Items))
	for _, card := range res.Items {
		eb := s.enrichCard(card)
		if !eb.Supported {
			continue
		}
		if formatFilter != "" && eb.Format != formatFilter {
			continue
		}
		items = append(items, eb)
	}
	go PrefetchCovers(s.client, s.state, items)
	writeJSON(w, 200, map[string]any{
		"online": true,
		"items":  items,
		"total":  res.Total,
		"page":   res.Page,
		"size":   res.Size,
	})
}

func (s *Server) handleCollections(w http.ResponseWriter, r *http.Request) {
	colls, err := s.client.ListCollections()
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": colls})
}

func (s *Server) handleDownloads(w http.ResponseWriter, r *http.Request) {
	locals := s.state.ListLocalBooks()
	sort.Slice(locals, func(i, j int) bool {
		ti, tj := locals[i].LastOpenedAt, locals[j].LastOpenedAt
		if ti.IsZero() {
			ti = locals[i].DownloadedAt
		}
		if tj.IsZero() {
			tj = locals[j].DownloadedAt
		}
		return ti.After(tj)
	})
	items := make([]EnrichedBook, 0, len(locals))
	for _, lb := range locals {
		items = append(items, s.localBookToEnriched(lb))
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleBookDetail(w http.ResponseWriter, r *http.Request, bookID int) {
	detail, err := s.client.GetBookDetail(bookID)
	if err != nil {
		if lb, ok := s.state.GetLocalBookByBookID(bookID); ok {
			writeJSON(w, 200, map[string]any{
				"online": false,
				"book":   s.localBookToEnriched(lb),
			})
			return
		}
		writeErr(w, 502, err.Error())
		return
	}
	// Extract summary fields into EnrichedBook too
	raw, _ := json.Marshal(detail)
	var card BookCard
	_ = json.Unmarshal(raw, &card)
	eb := s.enrichCard(card)
	if desc, ok := detail["description"].(string); ok {
		eb.Description = desc
	}
	writeJSON(w, 200, map[string]any{
		"online": true,
		"book":   eb,
	})
}

func (s *Server) handleSetBookStatus(w http.ResponseWriter, r *http.Request, bookID int) {
	if r.Method != "POST" && r.Method != "PATCH" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	st := strings.TrimSpace(req.Status)
	switch st {
	case "unread", "want_to_read", "reading", "on_hold", "rereading", "read", "skimmed", "abandoned":
	default:
		writeErr(w, 400, "estado no válido")
		return
	}
	res, err := s.client.SetBookStatus(bookID, st)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": st, "result": res})
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request, bookID int) {
	coverPath := s.state.CoverFilePath(bookID)
	if b, err := os.ReadFile(coverPath); err == nil && len(b) > 0 {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(200)
		_, _ = w.Write(b)
		return
	}

	raw, _, err := s.client.FetchCoverBytes(bookID)
	if err != nil || len(raw) == 0 {
		http.NotFound(w, r)
		return
	}
	opt := OptimizeCoverForEInk(raw)
	_ = s.state.SaveCover(bookID, opt)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(200)
	_, _ = w.Write(opt)
}

func (s *Server) handleDownloadStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Scope       string   `json:"scope"`
		BookID      int      `json:"bookId"`
		FileID      int      `json:"fileId"`
		Format      string   `json:"format"`
		Title       string   `json:"title"`
		Authors     []string `json:"authors"`
		SeriesName  string   `json:"seriesName"`
		SeriesIndex any      `json:"seriesIndex"`
		HasCover    bool     `json:"hasCover"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	req.Format = strings.ToLower(strings.TrimSpace(req.Format))
	if req.Format == "kepub" {
		req.Format = "epub"
	}
	if req.FileID <= 0 || (req.Format != "epub" && req.Format != "pdf") {
		writeErr(w, 400, "formato no soportado (solo EPUB y PDF)")
		return
	}

	// Pin the verified download owner and request credentials together.
	// Older configurations are verified lazily, without claiming their downloads.
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	cfg := s.ensureDownloadOwner()
	scope := cfg.progressScope()
	if req.Scope != "" && scope != req.Scope {
		writeErr(w, 409, "Cambió la cuenta")
		return
	}

	if lb, ok := s.state.GetLocalBook(req.FileID); ok {
		if scope == "" || lb.ProgressScope != scope {
			writeErr(w, 409, "Ya hay una copia de ese archivo en Descargas para otra cuenta o sin propietario verificado. Puedes leerla sin sincronizar o retirarla de Descargas y descargarla de nuevo desde esta cuenta.")
			return
		}
		writeJSON(w, 200, map[string]any{"alreadyDownloaded": true, "book": lb})
		return
	}

	// Already downloading?
	if st, ok := s.state.GetDownloadStatus(req.FileID); ok && st.Active {
		writeJSON(w, 202, st)
		return
	}

	st := &DownloadStatus{
		BookID: req.BookID,
		FileID: req.FileID,
		Active: true,
	}
	s.state.SetDownloadStatus(st)

	go func() {
		dest := s.state.BookFilePath(req.BookID, req.FileID, req.Format)
		size, err := s.client.DownloadFile(cfg, req.FileID, dest, func(dl, total int64) {
			pct := 0
			if total > 0 {
				pct = int(dl * 100 / total)
			}
			s.state.SetDownloadStatus(&DownloadStatus{
				BookID:     req.BookID,
				FileID:     req.FileID,
				Active:     true,
				Downloaded: dl,
				Total:      total,
				Percent:    pct,
			})
		})
		if err != nil {
			s.state.SetDownloadStatus(&DownloadStatus{
				BookID: req.BookID,
				FileID: req.FileID,
				Active: false,
				Error:  err.Error(),
			})
			return
		}
		// Never attach a different account's cover after an account switch.
		if req.HasCover && scope != "" && s.cfg.Get().progressScope() == scope {
			if _, cerr := os.Stat(s.state.CoverFilePath(req.BookID)); cerr != nil {
				if raw, _, ferr := s.client.FetchCoverBytes(req.BookID); ferr == nil && len(raw) > 0 {
					_ = s.state.SaveCover(req.BookID, OptimizeCoverForEInk(raw))
				}
			}
		}
		if err := s.state.PutLocalBook(&LocalBook{
			ProgressScope: scope,
			BookID:        req.BookID,
			FileID:        req.FileID,
			Format:        req.Format,
			Title:         req.Title,
			Authors:       req.Authors,
			SeriesName:    req.SeriesName,
			SeriesIndex:   req.SeriesIndex,
			FilePath:      dest,
			SizeBytes:     size,
			HasCover:      req.HasCover,
			DownloadedAt:  time.Now().UTC(),
		}); err != nil {
			_ = os.Remove(dest)
			s.state.SetDownloadStatus(&DownloadStatus{
				BookID: req.BookID,
				FileID: req.FileID,
				Error:  "No se pudo guardar la descarga: " + err.Error(),
			})
		}
	}()

	writeJSON(w, 202, st)
}

func (s *Server) handleDownloadStatus(w http.ResponseWriter, r *http.Request, fileID int) {
	if lb, ok := s.state.GetLocalBook(fileID); ok {
		writeJSON(w, 200, map[string]any{
			"active":  false,
			"done":    true,
			"percent": 100,
			"book":    lb,
		})
		return
	}
	if st, ok := s.state.GetDownloadStatus(fileID); ok {
		writeJSON(w, 200, map[string]any{
			"active":     st.Active,
			"done":       !st.Active && st.Error == "" && st.Percent == 100,
			"downloaded": st.Downloaded,
			"total":      st.Total,
			"percent":    st.Percent,
			"error":      st.Error,
		})
		return
	}
	writeJSON(w, 200, map[string]any{"active": false, "done": false, "percent": 0})
}

func (s *Server) handleDeleteLocal(w http.ResponseWriter, r *http.Request, fileID int) {
	if r.Method != "DELETE" && r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	s.epub.Evict(fileID)
	if err := s.state.DeleteLocalBook(fileID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- Bidirectional Progress Sync ----

func parseTimeSafe(iso string) time.Time {
	if iso == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, iso); err == nil {
		return t
	}
	t, _ := time.Parse(time.RFC3339, iso)
	return t
}

func (s *Server) applyRemoteToLocal(lb *LocalBook, remote *ReadingProgressEntry) *LocalProgress {
	lp := &LocalProgress{
		ProgressScope: lb.ProgressScope,
		BookID:        lb.BookID,
		FileID:        lb.FileID,
		Format:        lb.Format,
		Percentage:    remote.Percentage,
		Dirty:         false,
		LastSyncedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if remote.UpdatedAt != nil {
		lp.UpdatedAt = *remote.UpdatedAt
	} else {
		lp.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if remote.Text.CFI != nil {
		lp.CFI = *remote.Text.CFI
	}
	if remote.Text.Page != nil && *remote.Text.Page > 0 {
		lp.Page = *remote.Text.Page
	}
	if lb.Format == "epub" {
		if ep, err := s.epub.Open(lb.FileID, lb.FilePath); err == nil {
			idx, frac := ep.ResolvePosition(lp.CFI, lp.Percentage)
			lp.ChapterIndex = idx
			lp.ChapterFrac = frac
		}
	} else if lb.Format == "pdf" {
		if meta, err := s.pdf.GetMeta(lb.FileID, lb.FilePath); err == nil {
			lp.TotalPages = meta.PageCount
			if lp.Page <= 0 && lp.Percentage > 0 {
				p := int(math.Round(lp.Percentage / 100.0 * float64(meta.PageCount)))
				if p < 1 {
					p = 1
				}
				if p > meta.PageCount {
					p = meta.PageCount
				}
				lp.Page = p
			}
		}
	}
	return lp
}

func (s *Server) handleSyncBook(w http.ResponseWriter, r *http.Request, fileID int) {
	lb, ok := s.state.GetLocalBook(fileID)
	if !ok {
		writeErr(w, 404, "libro no descargado")
		return
	}
	s.state.TouchBookOpened(fileID)
	local, hasLocal := s.state.GetScopedProgress(lb.ProgressScope, fileID)

	s.syncWriteMu.Lock()
	cfg := s.cfg.Get()
	scope := cfg.progressScope()
	if scope == "" || scope != lb.ProgressScope {
		s.syncWriteMu.Unlock()
		writeJSON(w, 200, map[string]any{"online": false, "localOnly": true, "progress": local})
		return
	}
	if cfg.LockscreenCover && lb.HasCover {
		go func(bid int, title string) {
			_ = s.lockscreen.FetchAndSaveCover(bid, title)
		}(lb.BookID, lb.Title)
	}

	remote, err := s.client.GetReadingProgress(fileID)
	s.syncWriteMu.Unlock()
	if err != nil {
		// Offline: return local progress cleanly
		writeJSON(w, 200, map[string]any{
			"online":   false,
			"error":    err.Error(),
			"progress": local,
		})
		return
	}

	// If local is dirty and newer than remote, push local first
	remoteTime := time.Time{}
	if remote != nil && remote.UpdatedAt != nil {
		remoteTime = parseTimeSafe(*remote.UpdatedAt)
	}
	localTime := time.Time{}
	if hasLocal && local != nil {
		localTime = parseTimeSafe(local.UpdatedAt)
	}

	if hasLocal && local.Dirty && localTime.After(remoteTime) {
		result, confirmed, err := s.pushOneProgress(local)
		updatedLocal, _ := s.state.GetScopedProgress(lb.ProgressScope, fileID)
		synced := "pending"
		remoteNewer := confirmed && result.Status == "superseded"
		if confirmed && updatedLocal != nil && !updatedLocal.Dirty {
			synced = "pushed"
			if remoteNewer {
				synced = "pulled"
			}
		}
		writeJSON(w, 200, map[string]any{
			"online":      err == nil,
			"synced":      synced,
			"remoteNewer": remoteNewer && synced == "pulled",
			"progress":    updatedLocal,
		})
		return
	}

	// Check if remote has meaningful progress newer than local
	if remote != nil && (remote.Percentage > 0 || (remote.Text.Page != nil && *remote.Text.Page > 1) || (remote.Text.CFI != nil && *remote.Text.CFI != "")) {
		if !hasLocal || remoteTime.After(localTime.Add(2*time.Second)) {
			merged := s.applyRemoteToLocal(lb, remote)
			applied, err := s.state.ReplaceProgressIfCurrent(local, merged)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			if applied {
				writeJSON(w, 200, map[string]any{
					"online":      true,
					"synced":      "pulled",
					"remoteNewer": true,
					"progress":    merged,
				})
				return
			}
			local, _ = s.state.GetScopedProgress(lb.ProgressScope, fileID)
		}
	}

	synced := "up-to-date"
	if local != nil && local.Dirty {
		synced = "pending"
	}
	writeJSON(w, 200, map[string]any{
		"online":      true,
		"synced":      synced,
		"remoteNewer": false,
		"progress":    local,
	})
}

func (s *Server) buildWrite(lp *LocalProgress) ReadingProgressWrite {
	pct := math.Round(lp.Percentage*100) / 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	w := ReadingProgressWrite{
		FileID:     lp.FileID,
		Kind:       "text",
		Percentage: pct,
		EditedAt:   lp.UpdatedAt,
	}
	txt := &struct {
		CFI  *string `json:"cfi,omitempty"`
		Page *int    `json:"page,omitempty"`
	}{}
	hasTxt := false
	if lp.CFI != "" {
		c := lp.CFI
		txt.CFI = &c
		hasTxt = true
	}
	if lp.Page > 0 {
		p := lp.Page
		txt.Page = &p
		hasTxt = true
	}
	if hasTxt {
		w.Text = txt
	}
	return w
}

// applyProgressResult never clears a revision on a missing or unrecognised
// response. For conflicts, the server position is subject to the same guard.
func (s *Server) applyProgressResult(sent *LocalProgress, result ReadingProgressWriteResult) (bool, error) {
	if result.FileID != sent.FileID {
		return false, fmt.Errorf("respuesta de sincronización para otro archivo")
	}
	switch result.Status {
	case "saved":
		done := *sent
		done.Dirty = false
		done.LastSyncedAt = time.Now().UTC().Format(time.RFC3339)
		return s.state.ReplaceProgressIfCurrent(sent, &done)
	case "superseded":
		lb, ok := s.state.GetLocalBook(sent.FileID)
		if !ok || lb.ProgressScope != sent.ProgressScope {
			return false, fmt.Errorf("no se pudo recuperar el progreso remoto del archivo %d", sent.FileID)
		}
		return s.state.ReplaceProgressIfCurrent(sent, s.applyRemoteToLocal(lb, &result.Progress))
	default:
		return false, fmt.Errorf("BookOrbit no confirmó el progreso del archivo %d (estado: %q)", sent.FileID, result.Status)
	}
}

func (s *Server) pushOneProgress(lp *LocalProgress) (*ReadingProgressWriteResult, bool, error) {
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()

	scope := s.cfg.Get().progressScope()
	if scope == "" || lp.ProgressScope != scope {
		return nil, false, nil
	}
	// A newer local save can overtake us while we wait for another write.
	current, ok := s.state.GetScopedProgress(scope, lp.FileID)
	if !ok || *current != *lp {
		return nil, false, nil
	}
	resp, err := s.client.PutReadingProgress([]ReadingProgressWrite{s.buildWrite(lp)})
	if err != nil {
		return nil, false, err
	}
	if len(resp.Results) != 1 {
		return nil, false, fmt.Errorf("BookOrbit no devolvió un resultado único para el archivo %d", lp.FileID)
	}
	result := resp.Results[0]
	applied, err := s.applyProgressResult(lp, result)
	return &result, applied, err
}

func (s *Server) flushDirtyProgress() (int, error) {
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()

	dirty := s.state.DirtyProgressList(s.cfg.Get().progressScope())
	if len(dirty) == 0 {
		return 0, nil
	}
	writes := make([]ReadingProgressWrite, 0, len(dirty))
	sent := make(map[int]*LocalProgress)
	for _, lp := range dirty {
		writes = append(writes, s.buildWrite(lp))
		sent[lp.FileID] = lp
		if len(writes) >= 25 {
			break
		}
	}
	resp, err := s.client.PutReadingProgress(writes)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	results := make(map[int][]ReadingProgressWriteResult)
	for _, result := range resp.Results {
		if sent[result.FileID] != nil {
			results[result.FileID] = append(results[result.FileID], result)
		}
	}
	for id, lp := range sent {
		replies := results[id]
		if len(replies) != 1 {
			errs = append(errs, fmt.Errorf("BookOrbit no devolvió un resultado único para el archivo %d", id))
			continue
		}
		applied, err := s.applyProgressResult(lp, replies[0])
		if err != nil {
			errs = append(errs, err)
		}
		if applied {
			n++
		}
	}
	return n, errors.Join(errs...)
}

func (s *Server) handleSaveProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req LocalProgress
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	if req.FileID <= 0 {
		writeErr(w, 400, "fileId requerido")
		return
	}
	req.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	req.Dirty = true
	if err := s.state.SaveBookProgress(&req); err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	if req.ProgressScope == "" || req.ProgressScope != s.cfg.Get().progressScope() {
		writeJSON(w, 200, map[string]any{"savedLocal": true, "syncedRemote": false, "localOnly": true})
		return
	}
	syncNow := r.URL.Query().Get("sync") != "0"
	if !syncNow {
		writeJSON(w, 200, map[string]any{"savedLocal": true, "syncedRemote": false})
		return
	}

	res, confirmed, err := s.pushOneProgress(&req)
	if err != nil {
		writeJSON(w, 200, map[string]any{
			"savedLocal":   true,
			"syncedRemote": false,
			"syncError":    err.Error(),
		})
		return
	}
	superseded := confirmed && res.Status == "superseded"
	updated, _ := s.state.GetScopedProgress(req.ProgressScope, req.FileID)
	writeJSON(w, 200, map[string]any{
		"savedLocal":   true,
		"syncedRemote": confirmed && updated != nil && !updated.Dirty,
		"superseded":   superseded,
		"progress":     updated,
	})
}

func (s *Server) handleSyncFlush(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	n, err := s.flushDirtyProgress()
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":          true,
		"syncedCount": n,
		"pendingSync": len(s.state.DirtyProgressList(s.cfg.Get().progressScope())),
	})
}

// ensureDownloadOwner is used with syncWriteMu held. It verifies pre-upgrade
// credentials but does not migrate or upload any previous queue entries.
func (s *Server) ensureDownloadOwner() Config {
	cfg := s.cfg.Get()
	if cfg.progressScope() == "" {
		if me, err := s.client.AuthMe(); err == nil {
			_ = s.rememberProgressOwner(me)
		}
		cfg = s.cfg.Get()
	}
	return cfg
}

func (s *Server) handleAdoptLegacyProgress(w http.ResponseWriter, r *http.Request, fileID int) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	lb, ok := s.state.GetLocalBook(fileID)
	if !ok || lb.ProgressScope != "" {
		writeErr(w, 409, "la descarga no está disponible para vincular")
		return
	}

	s.syncWriteMu.Lock()
	cfg := s.ensureDownloadOwner()
	scope := cfg.progressScope()
	s.syncWriteMu.Unlock()
	if scope == "" {
		writeErr(w, 401, "no se pudo verificar la cuenta de BookOrbit")
		return
	}

	matches, err := s.client.MatchesDownloadedFile(cfg, fileID, lb.FilePath)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	if !matches {
		writeErr(w, 409, "el archivo de BookOrbit no coincide con la descarga local; no se ha cambiado nada")
		return
	}

	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	current := s.cfg.Get()
	if !current.sameAuthSession(cfg) || current.progressScope() != scope {
		writeErr(w, 409, "la cuenta cambió durante la comprobación")
		return
	}
	if err := s.state.AdoptLegacyProgress(fileID, lb.FilePath, scope); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- Local EPUB & PDF endpoints ----

func (s *Server) handleLocalBookRoutes(w http.ResponseWriter, r *http.Request) {
	// /api/local/{fileId}...
	rest := strings.TrimPrefix(r.URL.Path, "/api/local/")
	parts := strings.SplitN(rest, "/", 4)
	fileID, err := strconv.Atoi(parts[0])
	if err != nil || fileID <= 0 {
		writeErr(w, 400, "fileId inválido")
		return
	}

	if len(parts) == 2 && parts[1] == "adopt-progress" {
		s.handleAdoptLegacyProgress(w, r, fileID)
		return
	}
	if len(parts) == 1 && (r.Method == "DELETE" || r.Method == "POST") {
		s.handleDeleteLocal(w, r, fileID)
		return
	}

	lb, ok := s.state.GetLocalBook(fileID)
	if !ok {
		writeErr(w, 404, "libro no encontrado en almacenamiento local")
		return
	}

	if len(parts) < 3 {
		writeErr(w, 404, "ruta no encontrada")
		return
	}

	kind := parts[1]
	action := parts[2]
	tail := ""
	if len(parts) == 4 {
		tail = parts[3]
	}

	switch kind {
	case "epub":
		ep, err := s.epub.Open(fileID, lb.FilePath)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		switch action {
		case "meta":
			prog, _ := s.state.GetProgress(fileID)
			writeJSON(w, 200, map[string]any{
				"book":     lb,
				"meta":     ep.meta,
				"progress": prog,
				"reader":   s.cfg.Get().Reader,
			})
		case "chapter":
			idx, err := strconv.Atoi(tail)
			if err != nil {
				writeErr(w, 400, "índice de capítulo inválido")
				return
			}
			assetPrefix, assetSuffix := "", ""
			if s.localSession != "" {
				assetPrefix = "http://" + r.Host
				assetSuffix = "?session=" + s.localSession
			}
			ch, err := ep.getChapter(idx, assetPrefix, assetSuffix)
			if err != nil {
				writeErr(w, 404, err.Error())
				return
			}
			writeJSON(w, 200, ch)
		case "asset":
			b, ct, err := ep.ReadAsset(tail)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "private, max-age=86400")
			w.WriteHeader(200)
			_, _ = w.Write(b)
		default:
			writeErr(w, 404, "acción epub no encontrada")
		}

	case "pdf":
		switch action {
		case "meta":
			meta, err := s.pdf.GetMeta(fileID, lb.FilePath)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			prog, _ := s.state.GetProgress(fileID)
			writeJSON(w, 200, map[string]any{
				"book":     lb,
				"meta":     meta,
				"progress": prog,
				"reader":   s.cfg.Get().Reader,
			})
		case "page":
			pg, err := strconv.Atoi(tail)
			if err != nil || pg < 1 {
				writeErr(w, 400, "página inválida")
				return
			}
			prefs := s.cfg.Get().Reader
			dpi := prefs.PdfDpi
			if qd := r.URL.Query().Get("dpi"); qd != "" {
				if v, err := strconv.Atoi(qd); err == nil && v >= 96 && v <= 260 {
					dpi = v
				}
			}
			crop := prefs.PdfCrop
			if qc := r.URL.Query().Get("crop"); qc != "" {
				crop = (qc == "1" || qc == "true")
			}
			pngBytes, err := s.pdf.renderPageContext(r.Context(), fileID, lb.FilePath, pg, dpi, crop)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.WriteHeader(200)
			_, _ = w.Write(pngBytes)
		default:
			writeErr(w, 404, "acción pdf no encontrada")
		}

	default:
		writeErr(w, 404, "tipo no soportado")
	}
}

func (s *Server) handleClearCache(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	_ = s.state.ClearEphemeralCache()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleLockscreen(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		writeJSON(w, 200, s.lockscreen.Status())
		return
	}
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		Enabled *bool  `json:"enabled"`
		BookID  int    `json:"bookId"`
		Title   string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	if req.Enabled != nil {
		_, _ = s.cfg.Mutate(func(cfg *Config) bool { cfg.LockscreenCover = *req.Enabled; return true })
		if *req.Enabled {
			_ = s.lockscreen.Enable()
		} else {
			s.lockscreen.Disable()
		}
	}
	if req.BookID > 0 {
		if err := s.lockscreen.FetchAndSaveCover(req.BookID, req.Title); err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		// Automatically enable lockscreen mode if user explicitly picked a cover
		if !s.cfg.Get().LockscreenCover {
			_, _ = s.cfg.Mutate(func(cfg *Config) bool { cfg.LockscreenCover = true; return true })
			_ = s.lockscreen.Enable()
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "lockscreen": s.lockscreen.Status()})
}

func (s *Server) handleSystemExit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true})
	// On Kindle, switch back to Home booklet cleanly
	go func() {
		time.Sleep(150 * time.Millisecond)
		if _, err := exec.LookPath("lipc-set-prop"); err == nil {
			_ = exec.Command("lipc-set-prop", "com.lab126.appmgrd", "start", "app://com.lab126.booklet.home").Run()
		}
	}()
}
