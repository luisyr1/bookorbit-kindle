package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSessionRefreshBeforeLibrary(t *testing.T) {
	var count atomic.Int32
	s := fakeSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			count.Add(1)
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"refreshToken":"original"}` {
				t.Errorf("unexpected refresh request")
			}
			fmt.Fprint(w, `{"accessToken":"new","refreshToken":"rotated"}`)
		case "/api/v1/books/query":
			if r.Header.Get("Authorization") != "Bearer new" {
				w.WriteHeader(401)
				return
			}
			fmt.Fprint(w, `{"items":[],"total":1}`)
		default:
			w.WriteHeader(404)
		}
	})
	c := s.cfg.Get()
	c.AuthMode = "password"
	c.APIKey = ""
	c.AccessToken = "a.eyJleHAiOjF9.b"
	c.RefreshToken = "original"
	c.verifyProgressOwner(1)
	if err := s.cfg.Save(c); err != nil {
		t.Fatal(err)
	}
	if !needsRefresh(c) {
		t.Fatal("expired token")
	}
	for i := 0; i < 2; i++ {
		if _, err := s.client.QueryBooks("", "", "", 0, 6, 0, 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	saved := NewConfigStore(s.state.dataDir).Get()
	if count.Load() != 1 || saved.RefreshToken != "rotated" || saved.progressScope() != c.progressScope() {
		t.Fatal("session rotation lost")
	}
}

func TestReadingDays(t *testing.T) {
	s := &Server{state: NewStateStore(t.TempDir(), t.TempDir())}
	for i, body := range []string{`{"seconds":50,"pages":1}`, `{"seconds":301}`, `{"seconds":5}`} {
		w := httptest.NewRecorder()
		s.handleStats(w, httptest.NewRequest("POST", "/api/stats", strings.NewReader(body)))
		if i == 1 && w.Code != 400 {
			t.Fatal("accepted idle interval")
		}
		if i == 2 && !strings.Contains(w.Body.String(), `"week":{"seconds":55,"pages":1}`) {
			t.Fatal(w.Body)
		}
	}
}

func TestMarksSyncAndIsolation(t *testing.T) {
	var posts atomic.Int32
	s := fakeSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			var input map[string]any
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["bookFileId"] != float64(11) || input["style"] != "underline" {
				t.Error("wrong annotation request")
			}
			fmt.Fprint(w, `{"id":12}`)
			return
		}
		if r.URL.Query().Get("readerFileId") != "11" {
			t.Error("edition not pinned")
		}
		if strings.HasSuffix(r.URL.Path, "bookmarks") {
			fmt.Fprint(w, `[{"id":10,"title":"Start","cfi":"point"}]`)
			return
		}
		if posts.Load() > 0 {
			fmt.Fprint(w, `[{"id":12,"text":"Test","cfi":"range"}]`)
			return
		}
		fmt.Fprint(w, "[]")
	})
	b, _ := s.state.GetLocalBook(11)
	b.Format = "epub"
	b.BookID = 7
	if err := s.state.PutLocalBook(b); err != nil {
		t.Fatal(err)
	}
	query := func(method, params string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleMarks(w, httptest.NewRequest(method, "/api/marks?fileId=11"+params, strings.NewReader(`{"text":"Test","cfi":"range"}`)))
		return w
	}
	if w := query("POST", ""); w.Code != 200 || posts.Load() != 0 {
		t.Fatal(w.Body)
	}
	for i := 0; i < 2; i++ {
		w := query("POST", "&onlySync=1&sync=1")
		if !strings.Contains(w.Body.String(), "Start") || !strings.Contains(w.Body.String(), `"synced":true`) || posts.Load() != 1 {
			t.Fatal(w.Body)
		}
	}
	c := s.cfg.Get()
	c.verifyProgressOwner(2)
	if err := s.cfg.Save(c); err != nil {
		t.Fatal(err)
	}
	if w := query("GET", ""); w.Code != 403 {
		t.Fatal("different account saw marks")
	}
}

func TestLocalEPUBSample(t *testing.T) {
	path := os.Getenv("BOOKORBIT_TEST_EPUB")
	if path == "" {
		t.Skip("no local sample")
	}
	manager := NewEpubManager()
	ep, err := manager.Open(1, path)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Evict(1)
	paragraphs := 0
	for i := range ep.meta.Spine {
		ch, err := ep.getChapter(i, "", "")
		if err != nil {
			t.Fatal(err)
		}
		paragraphs += strings.Count(ch.HTML, "<p>")
	}
	if paragraphs == 0 {
		t.Fatal("no paragraphs")
	}
	t.Logf("%d spine entries and %d paragraphs", len(ep.meta.Spine), paragraphs)
}
