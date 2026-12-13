package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequests(t *testing.T) {
	s := fakeSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/book-requests/availability" || r.Method != "POST" {
			t.Error(r.URL)
		}
		var body struct{ Items []map[string]string }
		json.NewDecoder(r.Body).Decode(&body)
		if len(body.Items) != 1 || body.Items[0]["mediaKind"] != "ebook" || body.Items[0]["author"] != "Ana" {
			t.Error(body)
		}
		w.Write([]byte(`[{"ownedBookId":7}]`))
	})
	post := func(raw string, code int) string {
		w := httptest.NewRecorder()
		s.handleDesk(w, httptest.NewRequest("POST", "/api/desk", strings.NewReader(raw)))
		if w.Code != code {
			t.Errorf("%d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	post(`{"op":"approve","id":9,"scope":"other"}`, 409)
	prefix := `{"scope":"` + s.cfg.Get().progressScope() + `",`
	post(prefix+`"op":"check","work":{"title":"Test","authors":["Ana"]}}`, 200)
	post(prefix+`"op":"submit","work":{"title":" "}}`, 400)
	post(prefix+`"op":"save","key":"jobs","value":[4,6]}`, 200)
	if !strings.Contains(post(prefix+`"op":"finishedJob","id":4}`, 200), `"jobs":[6]`) {
		t.Fatal("wrong job removed")
	}
	for _, op := range []string{"cancel", "approve", "reject"} {
		m, path, _ := (deskCommand{Op: op, ID: 8}).route()
		if m != "POST" || !strings.HasSuffix(path, "/8/"+op) || strings.Contains(path, "admin") != (op != "cancel") {
			t.Fatal(path)
		}
	}
}
