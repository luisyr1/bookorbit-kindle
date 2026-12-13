package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type LocalBook struct {
	ProgressScope string    `json:"progressScope,omitempty"`
	BookID        int       `json:"bookId"`
	FileID        int       `json:"fileId"`
	Format        string    `json:"format"` // "epub" or "pdf"
	Title         string    `json:"title"`
	Authors       []string  `json:"authors"`
	SeriesName    string    `json:"seriesName,omitempty"`
	SeriesIndex   any       `json:"seriesIndex,omitempty"`
	FilePath      string    `json:"filePath"`
	SizeBytes     int64     `json:"sizeBytes"`
	HasCover      bool      `json:"hasCover"`
	DownloadedAt  time.Time `json:"downloadedAt"`
	LastOpenedAt  time.Time `json:"lastOpenedAt,omitempty"`
}

type LocalProgress struct {
	ProgressScope string  `json:"progressScope,omitempty"`
	BookID        int     `json:"bookId"`
	FileID        int     `json:"fileId"`
	Format        string  `json:"format"`
	Percentage    float64 `json:"percentage"` // 0..100
	CFI           string  `json:"cfi,omitempty"`
	ChapterIndex  int     `json:"chapterIndex"`
	ChapterFrac   float64 `json:"chapterFrac"` // 0..1 within chapter
	Page          int     `json:"page"`        // 1-based for PDF
	TotalPages    int     `json:"totalPages"`  // for PDF
	UpdatedAt     string  `json:"updatedAt"`   // RFC3339 UTC
	Revision      uint64  `json:"revision,omitempty"`
	Dirty         bool    `json:"dirty"` // needs push to server
	LastSyncedAt  string  `json:"lastSyncedAt,omitempty"`
}

type DownloadStatus struct {
	BookID     int    `json:"bookId"`
	FileID     int    `json:"fileId"`
	Active     bool   `json:"active"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"`
	Error      string `json:"error,omitempty"`
}

type StateFile struct {
	Books    map[string]*LocalBook     `json:"books"`    // keyed by strconv(fileId)
	Progress map[string]*LocalProgress `json:"progress"` // keyed by scope and fileId; legacy keys are local-only
}

type StateStore struct {
	mu           sync.RWMutex
	dataDir      string
	booksDir     string
	coversDir    string
	cacheDir     string
	statePath    string
	libCachePath string
	state        StateFile
	downloads    map[int]*DownloadStatus
}

func NewStateStore(dataDir, cacheDir string) *StateStore {
	booksDir := filepath.Join(dataDir, "books")
	coversDir := filepath.Join(dataDir, "covers")
	_ = os.MkdirAll(booksDir, 0755)
	_ = os.MkdirAll(coversDir, 0755)
	_ = os.MkdirAll(cacheDir, 0755)

	st := &StateStore{
		dataDir:      dataDir,
		booksDir:     booksDir,
		coversDir:    coversDir,
		cacheDir:     cacheDir,
		statePath:    filepath.Join(dataDir, "state.json"),
		libCachePath: filepath.Join(dataDir, "library_cache.json"),
		state: StateFile{
			Books:    map[string]*LocalBook{},
			Progress: map[string]*LocalProgress{},
		},
		downloads: map[int]*DownloadStatus{},
	}
	st.load()
	return st
}

func (s *StateStore) load() {
	b, err := os.ReadFile(s.statePath)
	if err != nil {
		return
	}
	var sf StateFile
	if err := json.Unmarshal(b, &sf); err == nil {
		if sf.Books == nil {
			sf.Books = map[string]*LocalBook{}
		}
		if sf.Progress == nil {
			sf.Progress = map[string]*LocalProgress{}
		}
		// Verify downloaded files still exist on disk
		for k, bk := range sf.Books {
			if _, err := os.Stat(bk.FilePath); err != nil {
				delete(sf.Books, k)
			}
		}
		s.state = sf
	}
}

func (s *StateStore) saveLocked() error {
	return atomicWriteJSON(s.statePath, s.state)
}

func keyFor(id int) string {
	return fmt.Sprintf("%d", id)
}

func (s *StateStore) BookFilePath(bookID, fileID int, format string) string {
	return filepath.Join(s.booksDir, fmt.Sprintf("%d_%d.%s", bookID, fileID, format))
}

func (s *StateStore) CoverFilePath(bookID int) string {
	return filepath.Join(s.coversDir, fmt.Sprintf("%d.jpg", bookID))
}

func (s *StateStore) GetLocalBook(fileID int) (*LocalBook, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.state.Books[keyFor(fileID)]
	if !ok {
		return nil, false
	}
	cp := *b
	return &cp, true
}

func (s *StateStore) GetLocalBookByBookID(bookID int) (*LocalBook, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.state.Books {
		if b.BookID == bookID {
			cp := *b
			return &cp, true
		}
	}
	return nil, false
}

func (s *StateStore) ListLocalBooks() []*LocalBook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*LocalBook, 0, len(s.state.Books))
	for _, b := range s.state.Books {
		cp := *b
		out = append(out, &cp)
	}
	return out
}

func (s *StateStore) PutLocalBook(b *LocalBook) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *b
	key := keyFor(b.FileID)
	prev := s.state.Books[key]
	s.state.Books[key] = &cp
	if err := s.saveLocked(); err != nil {
		if prev == nil {
			delete(s.state.Books, key)
		} else {
			s.state.Books[key] = prev
		}
		return err
	}
	// The persisted book is now the sole source of download completion.
	delete(s.downloads, b.FileID)
	return nil
}

func (s *StateStore) TouchBookOpened(fileID int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.state.Books[keyFor(fileID)]; ok {
		b.LastOpenedAt = time.Now().UTC()
		_ = s.saveLocked()
	}
}

func (s *StateStore) DeleteLocalBook(fileID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := keyFor(fileID)
	if b, ok := s.state.Books[k]; ok {
		_ = os.Remove(b.FilePath)
		delete(s.state.Books, k)
	}
	// Clean cached PDF pages / extracted epub cache
	_ = os.RemoveAll(filepath.Join(s.cacheDir, "pdf", k))
	return s.saveLocked()
}

func progressKey(scope string, fileID int) string {
	if scope == "" {
		return keyFor(fileID)
	}
	return scope + ":" + keyFor(fileID)
}

func (s *StateStore) GetProgress(fileID int) (*LocalProgress, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	scope := ""
	if book := s.state.Books[keyFor(fileID)]; book != nil {
		scope = book.ProgressScope
	}
	return s.getScopedProgressLocked(scope, fileID)
}

func (s *StateStore) GetScopedProgress(scope string, fileID int) (*LocalProgress, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getScopedProgressLocked(scope, fileID)
}

func (s *StateStore) getScopedProgressLocked(scope string, fileID int) (*LocalProgress, bool) {
	p, ok := s.state.Progress[progressKey(scope, fileID)]
	if !ok {
		return nil, false
	}
	cp := *p
	return &cp, true
}

func (s *StateStore) SaveProgress(p *LocalProgress) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveProgressLocked(p)
}

func (s *StateStore) SaveBookProgress(p *LocalProgress) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Derive scope in the same critical section as saving, so adoption
	// cannot interleave with a page turn.
	p.ProgressScope = ""
	if book := s.state.Books[keyFor(p.FileID)]; book != nil {
		p.ProgressScope = book.ProgressScope
	}
	return s.saveProgressLocked(p)
}

func (s *StateStore) saveProgressLocked(p *LocalProgress) error {
	key := progressKey(p.ProgressScope, p.FileID)
	prev := s.state.Progress[key]
	cp := *p
	if cp.UpdatedAt == "" {
		cp.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := s.commitProgressLocked(key, prev, &cp); err != nil {
		return err
	}
	*p = cp
	return nil
}

// commitProgressLocked publishes a revision only when it was persisted.
func (s *StateStore) commitProgressLocked(key string, prev, next *LocalProgress) error {
	next.Revision = 1
	if prev != nil {
		next.Revision = prev.Revision + 1
	}
	s.state.Progress[key] = next
	if err := s.saveLocked(); err != nil {
		if prev == nil {
			delete(s.state.Progress, key)
		} else {
			s.state.Progress[key] = prev
		}
		return err
	}
	return nil
}

// ReplaceProgressIfCurrent applies a sync response to exactly the revision it
// belongs to, not to a later page turn. A nil expected value means no local row.
func (s *StateStore) ReplaceProgressIfCurrent(expected, replacement *LocalProgress) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := progressKey(replacement.ProgressScope, replacement.FileID)
	current := s.state.Progress[key]
	if expected == nil {
		if current != nil {
			return false, nil
		}
	} else if current == nil || *current != *expected {
		return false, nil
	}
	cp := *replacement
	if err := s.commitProgressLocked(key, current, &cp); err != nil {
		return false, err
	}
	return true, nil
}

// AdoptLegacyProgress is only called after an explicit authenticated match.
func (s *StateStore) AdoptLegacyProgress(fileID int, path, scope string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := keyFor(fileID)
	book := s.state.Books[key]
	if scope == "" || book == nil || book.FilePath != path || book.ProgressScope != "" {
		return fmt.Errorf("la descarga local ha cambiado")
	}
	scopedKey := progressKey(scope, fileID)
	if s.state.Progress[scopedKey] != nil {
		return fmt.Errorf("ya hay progreso para esa cuenta; se conserva el local sin vincular")
	}
	scopedBook := *book
	scopedBook.ProgressScope = scope
	s.state.Books[key] = &scopedBook
	if old := s.state.Progress[key]; old != nil {
		scopedProgress := *old
		scopedProgress.ProgressScope = scope
		scopedProgress.Revision = 1
		// Retain the real reading date so an older Kindle position cannot
		// win against newer remote progress merely because it was linked now.
		scopedProgress.Dirty = !parseTimeSafe(scopedProgress.UpdatedAt).IsZero()
		scopedProgress.LastSyncedAt = ""
		s.state.Progress[scopedKey] = &scopedProgress
	}
	if err := s.saveLocked(); err != nil {
		s.state.Books[key] = book
		delete(s.state.Progress, scopedKey)
		return err
	}
	return nil
}

func (s *StateStore) DirtyProgressList(scope string) []*LocalProgress {
	if scope == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*LocalProgress
	for _, p := range s.state.Progress {
		if p.Dirty && p.ProgressScope == scope {
			cp := *p
			out = append(out, &cp)
		}
	}
	return out
}

func (s *StateStore) SetDownloadStatus(st *DownloadStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *st
	s.downloads[st.FileID] = &cp
}

func (s *StateStore) GetDownloadStatus(fileID int) (*DownloadStatus, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.downloads[fileID]
	if !ok {
		return nil, false
	}
	cp := *st
	return &cp, true
}

func (s *StateStore) SaveLibraryCache(raw []byte) {
	_ = os.MkdirAll(filepath.Dir(s.libCachePath), 0755)
	tmp := s.libCachePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err == nil {
		_ = os.Rename(tmp, s.libCachePath)
	}
}

func (s *StateStore) LoadLibraryCache() ([]byte, error) {
	return os.ReadFile(s.libCachePath)
}

func (s *StateStore) ClearEphemeralCache() error {
	entries, err := os.ReadDir(s.cacheDir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(s.cacheDir, e.Name()))
	}
	return nil
}
