package main

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Server struct {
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
	LibraryID        int           `json:"libraryId,omitempty"`
	CollectionIDs    []int         `json:"collectionIds,omitempty"`
	Scope            string        `json:"scope,omitempty"`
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

func (s *Server) enrichCard(card BookCard, scope, filter string) EnrichedBook {
	eb := EnrichedBook{
		LibraryID: card.LibraryID, CollectionIDs: card.CollectionIDs,
		Scope:       scope,
		ID:          card.ID,
		Genres:      card.Genres,
		Title:       card.Title,
		Authors:     card.Authors,
		SeriesName:  card.SeriesName,
		SeriesIndex: card.SeriesIndex,
		HasCover:    card.HasCover,
		AllFiles:    card.Files,
		Description: plainText(card.Description),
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

	if f := PickReadableFile(card.Files, filter); f != nil {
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

	if eb.FileID > 0 {
		if lb, ok := s.state.GetLocalBook(eb.FileID); ok && scope != "" && lb.ProgressScope == scope && lb.BookID == eb.ID {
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
	} else if lb, ok := s.state.GetLocalBookByBookID(scope, card.ID); ok && scope != "" && len(card.Files) == 0 {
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
		LibraryID: lb.LibraryID, CollectionIDs: lb.CollectionIDs,
		Scope:       lb.ProgressScope,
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
	var warning string
	if err := errors.Join(s.cfg.loadErr, s.state.loadErr); err != nil {
		warning = err.Error()
	}
	hasAuth := cfg.APIKey != "" || cfg.AccessToken != "" || cfg.RefreshToken != ""
	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"serverUrl":      cfg.ServerURL,
		"authMode":       cfg.AuthMode,
		"username":       cfg.Username,
		"hasAuth":        hasAuth,
		"storageWarning": warning,
		"viewMode":       cfg.Reader.ViewMode,
		"pendingSync":    len(s.state.DirtyProgressList(s.cfg.Get().progressScope())),
		"downloads":      len(s.state.ListLocalBooks()),
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		cfg := s.cfg.Get()
		writeJSON(w, 200, map[string]any{
			"version":         kindleVersion,
			"serverUrl":       cfg.ServerURL,
			"authMode":        cfg.AuthMode,
			"username":        cfg.Username,
			"deviceLabel":     cfg.DeviceLabel,
			"hasApiKey":       cfg.APIKey != "",
			"hasToken":        cfg.AccessToken != "" || cfg.RefreshToken != "",
			"hasRefreshToken": cfg.RefreshToken != "",
			"reader":          cfg.Reader,
			"lockscreen":      s.lockscreen.Status(),
		})
		return
	}
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.cfg.loadErr != nil {
		writeErr(w, 500, s.cfg.loadErr.Error())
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

	edit := func(cfg *Config) bool {
		url := cfg.ServerURL
		mode := cfg.AuthMode
		if req.ServerURL != nil {
			url = normalizeServerURL(*req.ServerURL)
		}
		if req.AuthMode != nil && (*req.AuthMode == "apikey" || *req.AuthMode == "password") {
			mode = *req.AuthMode
		}
		key := ""
		if req.APIKey != nil {
			key = strings.TrimSpace(*req.APIKey)
		}
		if key != "" {
			mode = "apikey"
		}
		if url != cfg.ServerURL || mode != cfg.AuthMode || key != "" && key != cfg.APIKey {
			cfg.clearAuth()
			cfg.APIKey = key
		}
		cfg.ServerURL = url
		cfg.AuthMode = mode
		if req.DeviceLabel != nil && strings.TrimSpace(*req.DeviceLabel) != "" {
			cfg.DeviceLabel = strings.TrimSpace(*req.DeviceLabel)
		}
		if req.Reader != nil {
			cfg.Reader = req.Reader.normalized()
		}
		return true
	}
	var me *AuthMeResponse
	if req.TestAuth {
		candidate := s.cfg.Get()
		edit(&candidate)
		var err error
		if candidate.AuthMode == "password" && candidate.sameAuthSession(s.cfg.Get()) {
			me, err = s.client.AuthMe()
		} else {
			if candidate.AuthMode == "apikey" && candidate.APIKey == "" {
				writeErr(w, 400, "Introduce la API key para este servidor")
				return
			}
			me, err = s.client.verifyCandidate(candidate)
		}
		if err != nil {
			writeAccountError(w, err)
			return
		}
	}
	_, err := s.cfg.Mutate(func(cfg *Config) bool {
		edit(cfg)
		if me != nil {
			if me.Username != "" {
				cfg.Username = me.Username
			}
			cfg.verifyProgressOwner(me.ID)
		}
		return true
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if s.lockscreen != nil {
		s.lockscreen.StartIfEnabled()
	}
	if me != nil {
		go s.flushDirtyProgress()
		writeJSON(w, 200, map[string]any{"ok": true, "user": me, "hasRefreshToken": s.cfg.Get().RefreshToken != ""})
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

func writeAccountError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	msg := err.Error()
	var cert x509.CertificateInvalidError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var dns *net.DNSError
	var remote *url.Error
	switch {
	case errors.Is(err, errSessionRejected):
		code = http.StatusUnauthorized
	case strings.HasPrefix(msg, "HTTP 403:"):
		code = http.StatusForbidden
		msg = "HTTP 403: el servidor ha denegado el acceso a la cuenta"
	case strings.HasPrefix(msg, "HTTP "):
		// Avoid echoing the reverse proxy's response body into the settings screen.
		if prefix, _, ok := strings.Cut(msg, ":"); ok {
			msg = prefix + " al comprobar la cuenta"
		}
	case errors.As(err, &cert) && cert.Reason == x509.Expired:
		msg = "Certificado fuera de fecha. Comprueba el reloj del Kindle y la fecha del certificado del servidor."
	case errors.As(err, &authority), errors.As(err, &hostname), errors.As(err, &cert):
		msg = "No se pudo verificar el certificado HTTPS. Revisa la dirección y el certificado del servidor."
	case errors.As(err, &dns):
		msg = "No se pudo localizar el servidor. Revisa el nombre y la conexión Wi-Fi."
	case errors.As(err, &remote):
		msg = "No se pudo conectar al servidor. Revisa la dirección, el puerto y la conexión Wi-Fi."
		if remote.Timeout() {
			msg = "El servidor tardó demasiado en responder. Comprueba el Wi-Fi y vuelve a intentarlo."
		}
	}
	writeErr(w, code, msg)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.cfg.loadErr != nil {
		writeErr(w, 500, s.cfg.loadErr.Error())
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
		writeAccountError(w, err)
		return
	}
	if s.lockscreen != nil {
		s.lockscreen.StartIfEnabled()
	}
	// Kick off pending sync flush in background.
	go s.flushDirtyProgress()
	writeJSON(w, 200, map[string]any{"ok": true, "user": me, "hasRefreshToken": s.cfg.Get().RefreshToken != ""})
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
	if s.lockscreen != nil {
		s.lockscreen.StartIfEnabled()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleReaderPrefs(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var prefs json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&prefs); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	if err := s.cfg.UpdateReader(prefs); err != nil {
		if errors.Is(err, errReaderPrefs) {
			writeErr(w, 400, err.Error())
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "reader": s.cfg.Get().Reader})
}

func (s *Server) handleLibraries(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Get()
	libs, err := catalogList(s, cfg, "libraries", s.client.ListLibraries)
	if !s.cfg.Get().sameAuthSession(cfg) {
		writeErr(w, 409, "Cambió la cuenta")
		return
	}
	if err != nil && libs == nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": libs, "online": err == nil})
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	// Opportunistically flush pending dirty sync items if any
	go s.flushDirtyProgress()

	cfg := s.cfg.Get()
	scope := cfg.progressScope()
	online := true
	var errMsg string
	page, err := s.client.QueryBooks("", "lastReadAt", "desc", 0, 12, 0, 0, "")
	if err != nil {
		online = false
		errMsg = err.Error()
		page = s.state.LoadLibraryCache(scope)
	} else if s.cfg.Get().sameAuthSession(cfg) {
		s.state.SaveLibraryCache(scope, page)
	}

	libs, _ := catalogList(s, cfg, "libraries", func() ([]LibraryItem, error) {
		if !online {
			return nil, err
		}
		return s.client.ListLibraries()
	})

	if !s.cfg.Get().sameAuthSession(cfg) {
		writeErr(w, 409, "Cambió la cuenta")
		return
	}
	var continueReading []EnrichedBook
	var recent []EnrichedBook
	seenContinue := map[int]bool{}
	totalBooks := 0

	// 1. Always surface recently opened local Kindle books first so resuming is 1 tap away!
	locals := s.state.catalogBooks(scope)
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
			eb := s.enrichCard(card, scope, "")
			if !eb.Supported {
				continue
			}
			serverByID[eb.ID] = eb
			if len(recent) < 6 {
				recent = append(recent, eb)
			}
		}
	}

	// In offline mode, make the first visible actions work without a network.
	if !online && len(locals) > 0 {
		recent = nil
		page = nil
	}
	// Merge locally opened books first (unless marked read on server)
	for _, lb := range locals {
		if lb.LastOpenedAt.IsZero() {
			continue
		}
		eb := s.localBookToEnriched(lb)
		if sb, ok := serverByID[lb.BookID]; ok && !eb.LocalOnly && sb.FileID == lb.FileID {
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
			eb := s.enrichCard(card, scope, "")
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
				eb := s.enrichCard(card, scope, "")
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
		go PrefetchCovers(s.client, s.state, cfg, append(append([]EnrichedBook{}, continueReading...), recent...))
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

func sortLocalBooks(books []*LocalBook, field, direction string) {
	sort.Slice(books, func(i, j int) bool {
		a, b := books[i], books[j]
		if direction == "desc" {
			a, b = b, a
		}
		var cmp int
		switch field {
		case "title":
			cmp = strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		case "author":
			cmp = strings.Compare(strings.ToLower(strings.Join(a.Authors, " ")), strings.ToLower(strings.Join(b.Authors, " ")))
		case "lastReadAt":
			cmp = a.LastOpenedAt.Compare(b.LastOpenedAt)
		default:
			cmp = a.DownloadedAt.Compare(b.DownloadedAt)
		}
		if cmp == 0 {
			return a.FileID < b.FileID
		}
		return cmp < 0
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

	cfg := s.cfg.Get()
	scope := cfg.progressScope()
	if pageNum < 0 {
		pageNum = 0
	}
	res, err := s.client.QueryBooks(q, sortField, sortDir, pageNum, size, libID, collID, formatFilter)
	if !s.cfg.Get().sameAuthSession(cfg) {
		writeErr(w, 409, "Cambió la cuenta")
		return
	}
	if err != nil {
		// Offline fallback: filter local downloads
		locals := s.state.catalogBooks(scope)
		qLower := strings.ToLower(strings.TrimSpace(q))
		sortLocalBooks(locals, sortField, sortDir)
		items := make([]EnrichedBook, 0, len(locals))
		for _, lb := range locals {
			if libID > 0 && lb.LibraryID != libID || collID > 0 && !slices.Contains(lb.CollectionIDs, collID) {
				continue
			}
			if formatFilter != "" && lb.Format != formatFilter {
				continue
			}
			if qLower != "" {
				hay := strings.ToLower(lb.Title + " " + strings.Join(lb.Authors, " ") + " " + lb.SeriesName)
				if !strings.Contains(hay, qLower) {
					continue
				}
			}
			items = append(items, s.localBookToEnriched(lb))
		}
		total := len(items)
		pageNum = min(pageNum, max(total-1, 0)/size)
		start := pageNum * size
		writeJSON(w, 200, map[string]any{
			"online": false,
			"error":  err.Error(),
			"items":  items[start:min(start+size, total)],
			"total":  total,
			"page":   pageNum,
			"size":   size,
		})
		return
	}

	items := make([]EnrichedBook, 0, len(res.Items))
	for _, card := range res.Items {
		eb := s.enrichCard(card, scope, formatFilter)
		if !eb.Supported {
			continue
		}
		if formatFilter != "" && eb.Format != formatFilter {
			continue
		}
		if eb.LibraryID == 0 && libID > 0 {
			eb.LibraryID = libID
		}
		if collID > 0 && !slices.Contains(eb.CollectionIDs, collID) {
			eb.CollectionIDs = append(eb.CollectionIDs, collID)
		}
		items = append(items, eb)
	}
	s.state.rememberMembership(scope, items, false)
	go PrefetchCovers(s.client, s.state, cfg, items)
	writeJSON(w, 200, map[string]any{
		"online": true,
		"items":  items,
		"total":  res.Total,
		"page":   res.Page,
		"size":   res.Size,
	})
}

func (s *Server) handleCollections(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Get()
	colls, err := catalogList(s, cfg, "collections", s.client.ListCollections)
	if !s.cfg.Get().sameAuthSession(cfg) {
		writeErr(w, 409, "Cambió la cuenta")
		return
	}
	if err != nil && colls == nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": colls, "online": err == nil})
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
	cfg := s.cfg.Get()
	scope := cfg.progressScope()
	detail, err := s.client.GetBookDetail(bookID)
	if !s.cfg.Get().sameAuthSession(cfg) {
		writeErr(w, 409, "Cambió la cuenta")
		return
	}
	if err != nil {
		if lb, ok := s.state.GetLocalBookByBookID(scope, bookID); ok {
			writeJSON(w, 200, map[string]any{
				"online": false,
				"book":   s.localBookToEnriched(lb),
			})
			return
		}
		writeErr(w, 502, err.Error())
		return
	}
	eb := s.enrichCard(*detail, scope, "")
	s.state.rememberMembership(scope, []EnrichedBook{eb}, true)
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
		Scope  string `json:"scope"`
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
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	if req.Scope != "" && req.Scope != s.cfg.Get().progressScope() {
		writeErr(w, 409, "Cambió la cuenta")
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
	cfg := s.cfg.Get()
	scope := cfg.progressScope()
	localOnly := false
	if fileID, err := strconv.Atoi(r.URL.Query().Get("local")); err == nil {
		book, ok := s.state.GetLocalBook(fileID)
		if !ok || book.BookID != bookID {
			http.NotFound(w, r)
			return
		}
		scope = book.ProgressScope
		localOnly = true
	}
	if requested := r.URL.Query().Get("scope"); requested != "" && scope != requested {
		http.NotFound(w, r)
		return
	}
	var cover []byte
	if localOnly {
		cover = readCachedCover(s.state.CoverFilePath(scope, bookID))
	} else if scope == "" {
		// USB-configured credentials may not have been verified yet.
		cover, _ = s.client.fetchCover(cfg, bookID, false)
	} else {
		cover = s.state.thumbnail(s.client, cfg, bookID)
	}
	if len(cover) == 0 || (!localOnly && !s.cfg.Get().sameAuthSession(cfg)) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(cover)
}

func (s *Server) handleDownloadStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	var req struct {
		LibraryID     int      `json:"libraryId,omitempty"`
		CollectionIDs []int    `json:"collectionIds,omitempty"`
		Scope         string   `json:"scope"`
		BookID        int      `json:"bookId"`
		FileID        int      `json:"fileId"`
		Format        string   `json:"format"`
		Title         string   `json:"title"`
		Authors       []string `json:"authors"`
		SeriesName    string   `json:"seriesName"`
		SeriesIndex   any      `json:"seriesIndex"`
		HasCover      bool     `json:"hasCover"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	req.Format = strings.ToLower(strings.TrimSpace(req.Format))
	if req.Format == "kepub" {
		req.Format = "epub"
	}
	if s.state.loadErr != nil {
		writeErr(w, 500, s.state.loadErr.Error())
		return
	}
	if req.BookID <= 0 || req.FileID <= 0 || (req.Format != "epub" && req.Format != "pdf") {
		writeErr(w, 400, "formato no soportado (solo EPUB y PDF)")
		return
	}

	// Pin the verified download owner and request credentials together.
	// Older configurations are verified lazily, without claiming their downloads.
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	cfg := s.ensureDownloadOwner()
	scope := cfg.progressScope()
	if scope == "" {
		writeErr(w, 409, "Comprueba la conexión y la cuenta antes de descargar")
		return
	}
	if req.Scope != "" && scope != req.Scope {
		writeErr(w, 409, "Cambió la cuenta")
		return
	}

	lb, st := s.state.downloadSnapshot(req.FileID)
	if lb != nil {
		if lb.ProgressScope != scope || lb.BookID != req.BookID || lb.Format != req.Format {
			writeErr(w, 409, "Ya hay una copia de ese archivo en Descargas para otra cuenta o sin propietario verificado. Puedes leerla sin sincronizar o retirarla de Descargas y descargarla de nuevo desde esta cuenta.")
			return
		}
		writeJSON(w, 200, map[string]any{"alreadyDownloaded": true, "book": lb})
		return
	}

	// Already downloading?
	if st != nil && st.Active {
		if st.Scope != scope || st.BookID != req.BookID {
			writeErr(w, 409, "Hay otra descarga en curso para ese identificador")
			return
		}
		writeJSON(w, 202, st)
		return
	}

	st = &DownloadStatus{
		Scope:  scope,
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
				Scope:      scope,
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
				Scope:  scope,
				BookID: req.BookID,
				FileID: req.FileID,
				Active: false,
				Error:  err.Error(),
			})
			return
		}
		if err := s.evictReaders(req.FileID, req.Format); err != nil {
			_ = os.Remove(dest)
			s.state.SetDownloadStatus(&DownloadStatus{Scope: scope, BookID: req.BookID, FileID: req.FileID, Error: "No se pudo renovar la caché de lectura"})
			return
		}
		if err := s.state.PutLocalBook(&LocalBook{
			LibraryID: req.LibraryID, CollectionIDs: req.CollectionIDs,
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
				Scope:  scope,
				BookID: req.BookID,
				FileID: req.FileID,
				Error:  "No se pudo guardar la descarga: " + err.Error(),
			})
			return
		}
		// Never attach a different account's cover after an account switch.
		if req.HasCover && scope != "" && s.cfg.Get().progressScope() == scope {
			s.state.thumbnail(s.client, cfg, req.BookID)
		}
	}()

	writeJSON(w, 202, st)
}

func (s *Server) handleDownloadStatus(w http.ResponseWriter, r *http.Request, fileID int) {
	scope := s.cfg.Get().progressScope()
	lb, st := s.state.downloadSnapshot(fileID)
	if lb != nil {
		if lb.ProgressScope != scope {
			writeErr(w, 409, "La descarga pertenece a otra cuenta")
			return
		}
		writeJSON(w, 200, map[string]any{
			"active":  false,
			"done":    true,
			"percent": 100,
			"book":    lb,
		})
		return
	}
	if st != nil {
		if st.Scope != scope {
			writeErr(w, 409, "Cambió la cuenta de descarga")
			return
		}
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

func (s *Server) evictReaders(fileID int, format string) error {
	if s.epub != nil {
		s.epub.Evict(fileID)
	}
	if s.pdf != nil && fileID > 0 && format == "pdf" {
		return s.pdf.clearCache(fileID)
	}
	return nil
}

func (s *Server) handleDeleteLocal(w http.ResponseWriter, r *http.Request, fileID int) {
	if r.Method != "DELETE" && r.Method != "POST" {
		writeErr(w, 405, "method not allowed")
		return
	}
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	book, ok := s.state.GetLocalBook(fileID)
	if r.URL.Query().Has("scope") {
		if !ok || book.ProgressScope != r.URL.Query().Get("scope") || keyFor(book.BookID) != r.URL.Query().Get("bookId") {
			writeErr(w, 409, "Cambió la copia local. Vuelve a abrir la ficha.")
			return
		}
	}
	if ok && s.evictReaders(fileID, book.Format) != nil {
		writeErr(w, 500, "No se pudo retirar la caché de lectura")
		return
	}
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

// A narration update may move the overall timestamp without moving the text.
// Older servers only expose the timestamp of the entire entry.
func (entry ReadingProgressEntry) textTime() time.Time {
	if entry.Text.UpdatedAt != nil {
		if stamp := parseTimeSafe(*entry.Text.UpdatedAt); !stamp.IsZero() {
			return stamp
		}
	}
	if entry.UpdatedAt != nil {
		return parseTimeSafe(*entry.UpdatedAt)
	}
	return time.Time{}
}

func (entry ReadingProgressEntry) hasPosition(format string, totalPages int) bool {
	if entry.Percentage < 0 || entry.Percentage > 100 {
		return false
	}
	if page := entry.Text.Page; page != nil {
		if *page < 0 || (totalPages > 0 && *page > totalPages) {
			return false
		}
		if *page > 0 && format != "epub" {
			return true
		}
	}
	if entry.Percentage > 0 {
		return true
	}
	if format != "pdf" && entry.Text.CFI != nil {
		_, ok := ParseSpineFromCFI(*entry.Text.CFI)
		return ok
	}
	return false
}

func (lp *LocalProgress) resolvePDF(pageCount int) {
	lp.TotalPages = pageCount
	if lp.Page <= 0 && lp.Percentage > 0 && pageCount > 0 {
		lp.Page = max(1, min(pageCount, int(math.Round(lp.Percentage/100.0*float64(pageCount)))))
	}
}

func (lp *LocalProgress) resolveEPUB(ep *openedEpub) {
	lp.ChapterIndex, lp.ChapterFrac = ep.ResolvePosition(lp.CFI, lp.Percentage)
	lp.ResolveEPUB = false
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
	if stamp := remote.textTime(); !stamp.IsZero() {
		lp.UpdatedAt = stamp.UTC().Format(time.RFC3339Nano)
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
		lp.ResolveEPUB = true
		if s.epub != nil && lb.FilePath != "" {
			if ep, err := s.epub.Open(lb.FileID, lb.FilePath); err == nil {
				lp.resolveEPUB(ep)
			}
		}
	} else if lb.Format == "pdf" && s.pdf != nil && lb.FilePath != "" {
		if meta, err := s.pdf.GetMeta(lb.FileID, lb.FilePath); err == nil {
			lp.resolvePDF(meta.PageCount)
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
	if s.lockscreen != nil && cfg.LockscreenCover && lb.HasCover {
		_ = s.lockscreen.requestCover(cfg, lb.BookID, lb.Title, true)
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
	if remote != nil {
		remoteTime = remote.textTime()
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
	knownPages := 0
	if local != nil {
		knownPages = local.TotalPages
	}
	if remote != nil && remote.hasPosition(lb.Format, knownPages) {
		if !hasLocal || remoteTime.After(localTime) {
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
	if result.FileID != sent.FileID || result.Progress.FileID != 0 && result.Progress.FileID != sent.FileID {
		return false, fmt.Errorf("respuesta de sincronización para otro archivo")
	}
	switch result.Status {
	case "saved":
		done := *sent
		done.Dirty = false
		if stamp := result.Progress.textTime(); !stamp.IsZero() {
			done.UpdatedAt = stamp.UTC().Format(time.RFC3339Nano)
		}
		done.LastSyncedAt = time.Now().UTC().Format(time.RFC3339)
		return s.state.ReplaceProgressIfCurrent(sent, &done)
	case "superseded":
		if result.Progress.FileID != sent.FileID || !result.Progress.hasPosition(sent.Format, sent.TotalPages) {
			return false, errors.New("BookOrbit no devolvió una posición de lectura válida")
		}
		lb, ok := s.state.GetLocalBook(sent.FileID)
		// The user may remove the download while offline. The scoped row still
		// owns its position, even if a different account now uses this file ID.
		if !ok || lb.ProgressScope != sent.ProgressScope {
			lb = &LocalBook{FileID: sent.FileID, BookID: sent.BookID, ProgressScope: sent.ProgressScope, Format: sent.Format}
		} else if lb.BookID != 0 && sent.BookID != 0 && lb.BookID != sent.BookID || lb.Format != "" && sent.Format != "" && lb.Format != sent.Format {
			return false, errors.New("la descarga ha cambiado durante la sincronización")
		}
		remote := s.applyRemoteToLocal(lb, &result.Progress)
		if sent.Format == "pdf" && remote.TotalPages == 0 {
			remote.resolvePDF(sent.TotalPages)
		}
		return s.state.ReplaceProgressIfCurrent(sent, remote)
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
	return s.flushScopedProgress(s.cfg.Get().progressScope())
}

func (s *Server) flushScopedProgress(scope string) (int, error) {
	// Drain one finite snapshot, yielding between requests so account changes
	// and newer page turns can supersede pending work.
	const maxWrites = 25
	dirty := s.state.DirtyProgressList(scope)
	sort.Slice(dirty, func(i, j int) bool { return dirty[i].FileID < dirty[j].FileID })
	total := 0
	var errs []error
	for len(dirty) > 0 {
		size := min(len(dirty), maxWrites)
		n, stop, err := s.flushProgressBatch(scope, dirty[:size])
		total += n
		if err != nil {
			errs = append(errs, err)
			if stop {
				break
			}
		}
		dirty = dirty[size:]
	}
	return total, errors.Join(errs...)
}

// A transport or account failure stops the queue. An item without a
// confirmation stays pending but must not block later, unrelated books.
func (s *Server) flushProgressBatch(scope string, dirty []*LocalProgress) (int, bool, error) {
	s.syncWriteMu.Lock()
	defer s.syncWriteMu.Unlock()
	if scope == "" || s.cfg.Get().progressScope() != scope {
		return 0, true, errors.New("cambió la cuenta de lectura")
	}
	writes := make([]ReadingProgressWrite, 0, len(dirty))
	sent := make(map[int]*LocalProgress)
	for _, lp := range dirty {
		current, ok := s.state.GetScopedProgress(scope, lp.FileID)
		if !ok || *current != *lp {
			continue
		}
		writes = append(writes, s.buildWrite(lp))
		sent[lp.FileID] = lp
	}
	if len(writes) == 0 {
		return 0, false, nil
	}
	resp, err := s.client.PutReadingProgress(writes)
	if err != nil {
		return 0, true, err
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
	return n, false, errors.Join(errs...)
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
	if req.Percentage < 0 || req.Percentage > 100 || req.ChapterIndex < 0 ||
		req.ChapterFrac < 0 || req.ChapterFrac > 1 || req.TotalPages < 0 || req.Page < 0 ||
		(req.Format == "pdf" && req.Page == 0) || (req.TotalPages > 0 && req.Page > req.TotalPages) {
		writeErr(w, 400, "posición de lectura inválida")
		return
	}
	req.ResolveEPUB = false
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
	scope := s.cfg.Get().progressScope()
	if scope == "" {
		writeErr(w, 409, "Comprueba la conexión de tu cuenta antes de sincronizar")
		return
	}
	n, err := s.flushScopedProgress(scope)
	if s.cfg.Get().progressScope() != scope {
		writeErr(w, 409, "Cambió la cuenta de lectura")
		return
	}
	result := map[string]any{
		"ok":          err == nil,
		"syncedCount": n,
		"pendingSync": len(s.state.DirtyProgressList(scope)),
	}
	if err != nil {
		result["error"] = "Quedan avances sin confirmar. Revisa la conexión y vuelve a intentarlo."
		writeJSON(w, 502, result)
		return
	}
	writeJSON(w, 200, result)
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
			prog, _ := s.state.GetScopedProgress(lb.ProgressScope, fileID)
			if prog != nil && prog.ResolveEPUB {
				prog.resolveEPUB(ep)
			}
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
			w.Header().Set("Cache-Control", "private, no-store")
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
			prog, _ := s.state.GetScopedProgress(lb.ProgressScope, fileID)
			if prog != nil {
				prog.resolvePDF(meta.PageCount)
			}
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
			w.Header().Set("Cache-Control", "private, no-store")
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
	var err error
	if s.pdf != nil {
		err = s.pdf.clearCache(0)
	} else {
		err = s.state.ClearEphemeralCache()
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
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
		Scope   string `json:"scope"`
		Title   string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "JSON inválido")
		return
	}
	if req.BookID > 0 {
		cfg := s.cfg.Get()
		if req.Scope != "" && cfg.progressScope() != req.Scope {
			writeErr(w, 409, "Cambió la cuenta")
			return
		}
		if err := s.lockscreen.requestCover(cfg, req.BookID, req.Title, false); err != nil {
			writeErr(w, 502, err.Error())
			return
		}
	} else if req.Enabled != nil {
		if err := s.lockscreen.SetEnabled(*req.Enabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	} else {
		writeErr(w, 400, "Elige un libro o cambia la opción de portada")
		return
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
