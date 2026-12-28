package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:4242", "HTTP listen address")
	dataDir := flag.String("data", "/mnt/us/bookorbit", "Persistent data directory")
	cacheDir := flag.String("cache", "/tmp/bookorbit_cache", "Ephemeral cache directory")
	mupdfDir := flag.String("mupdf", "/var/local/bookorbit/mupdf", "Isolated mutool bundle directory")
	fbinkPath := flag.String("fbink", "/var/local/bookorbit/fbink", "Path to fbink binary for lockscreen covers")
	uiDir := flag.String("ui", "", "Optional UI directory to serve at / for desktop testing")
	sessionPath := flag.String("session-file", "", "Optional local Mesquite session file")
	flag.Parse()
	session, err := readLocalSession(*sessionPath)
	if err != nil {
		log.Fatalf("cannot load local session: %v", err)
	}

	_ = os.MkdirAll(*dataDir, 0755)
	_ = os.MkdirAll(*cacheDir, 0755)

	cfg := NewConfigStore(*dataDir)
	state := NewStateStore(*dataDir, *cacheDir)
	client := NewBookOrbitClient(cfg)
	epub := NewEpubManager()
	pdf := NewPdfManager(*cacheDir, *mupdfDir)
	lockscreen := NewLockscreenManager(cfg, client, *dataDir, *fbinkPath)

	srv := &Server{
		cfg:          cfg,
		state:        state,
		client:       client,
		epub:         epub,
		pdf:          pdf,
		lockscreen:   lockscreen,
		uiDir:        *uiDir,
		localSession: session,
	}

	// Best-effort sync flush & lockscreen watcher on startup
	go srv.flushDirtyProgress()
	lockscreen.StartIfEnabled()

	// Restore stock Kindle Blanket screensaver on graceful shutdown
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		lockscreen.Disable()
		os.Exit(0)
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/update", srv.handleUpdate)
	mux.HandleFunc("/api/page-buttons", srv.handlePageButtons)
	mux.HandleFunc("/api/stats", srv.handleStats)
	mux.HandleFunc("/api/tools", srv.handleTools)
	mux.HandleFunc("/api/desk", srv.handleDesk)
	mux.HandleFunc("/api/marks", srv.handleMarks)
	mux.HandleFunc("/api/health", srv.handleHealth)
	mux.HandleFunc("/api/config", srv.handleConfig)
	mux.HandleFunc("/api/login", srv.handleLogin)
	mux.HandleFunc("/api/logout", srv.handleLogout)
	mux.HandleFunc("/api/reader-prefs", srv.handleReaderPrefs)
	mux.HandleFunc("/api/home", srv.handleHome)
	mux.HandleFunc("/api/libraries", srv.handleLibraries)
	mux.HandleFunc("/api/library", srv.handleLibrary)
	mux.HandleFunc("/api/collections", srv.handleCollections)
	mux.HandleFunc("/api/downloads", srv.handleDownloads)
	mux.HandleFunc("/api/download", srv.handleDownloadStart)
	mux.HandleFunc("/api/sync/progress", srv.handleSaveProgress)
	mux.HandleFunc("/api/sync/flush", srv.handleSyncFlush)
	mux.HandleFunc("/api/cache/clear", srv.handleClearCache)
	mux.HandleFunc("/api/lockscreen", srv.handleLockscreen)
	mux.HandleFunc("/api/system/exit", srv.handleSystemExit)

	mux.HandleFunc("/api/book/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/book/"), "/")
		parts := strings.Split(rest, "/")
		id, err := strconv.Atoi(parts[0])
		if err != nil || id <= 0 {
			writeErr(w, 400, "bookId inválido")
			return
		}
		if len(parts) == 2 && parts[1] == "status" {
			srv.handleSetBookStatus(w, r, id)
			return
		}
		srv.handleBookDetail(w, r, id)
	})

	mux.HandleFunc("/api/cover/", func(w http.ResponseWriter, r *http.Request) {
		idStr := strings.TrimPrefix(r.URL.Path, "/api/cover/")
		id, err := strconv.Atoi(strings.Trim(idStr, "/"))
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		srv.handleCover(w, r, id)
	})

	mux.HandleFunc("/api/download/", func(w http.ResponseWriter, r *http.Request) {
		// /api/download/{fileId}/status
		rest := strings.TrimPrefix(r.URL.Path, "/api/download/")
		parts := strings.Split(rest, "/")
		id, err := strconv.Atoi(parts[0])
		if err != nil || id <= 0 {
			writeErr(w, 400, "fileId inválido")
			return
		}
		srv.handleDownloadStatus(w, r, id)
	})

	mux.HandleFunc("/api/sync/book/", func(w http.ResponseWriter, r *http.Request) {
		idStr := strings.TrimPrefix(r.URL.Path, "/api/sync/book/")
		id, err := strconv.Atoi(strings.Trim(idStr, "/"))
		if err != nil || id <= 0 {
			writeErr(w, 400, "fileId inválido")
			return
		}
		srv.handleSyncBook(w, r, id)
	})

	mux.HandleFunc("/api/local/", srv.handleLocalBookRoutes)

	if *uiDir != "" {
		mux.Handle("/", http.FileServer(http.Dir(*uiDir)))
	}

	handler := restrictLocalAPI(mux, session)
	log.Printf("bookorbitd listening on %s (data=%s, cache=%s)", *addr, *dataDir, *cacheDir)
	if err := http.ListenAndServe(*addr, handler); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
