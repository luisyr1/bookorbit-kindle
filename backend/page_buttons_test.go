package main

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func inputEvent(kind, code uint16, value uint32) []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint16(b[8:10], kind)
	binary.LittleEndian.PutUint16(b[10:12], code)
	binary.LittleEndian.PutUint32(b[12:16], value)
	return b
}

func TestPageButtonDecode(t *testing.T) {
	for _, tc := range []struct {
		kind, code uint16
		value      uint32
		want       int
	}{
		{1, 109, 1, 1}, {1, 104, 1, -1}, {1, 109, 0, 0}, {1, 104, 2, 0},
		{0, 109, 1, 0}, {1, 116, 1, 0}, {1, 30, 1, 0},
	} {
		if got := decodePageButton(inputEvent(tc.kind, tc.code, tc.value)); got != tc.want {
			t.Fatalf("decode = %d, want %d", got, tc.want)
		}
	}
	data := append(inputEvent(1, 116, 1), inputEvent(1, 104, 1)...)
	if got, err := readPageButton(bytes.NewReader(data)); got != -1 || err != nil {
		t.Fatalf("read = %d, %v", got, err)
	}
	if decodePageButton(nil) != 0 {
		t.Fatal("partial event accepted")
	}
}

func TestFindPageButtonDevice(t *testing.T) {
	base := t.TempDir()
	for event, name := range map[string]string{"event1": "keyboard", "event2": "gpio-keys\n", "event3": "cyttsp", "eventBAD": "gpio-keys"} {
		dir := filepath.Join(base, event, "device")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "name"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := findPageButtonDevice(base, "/dev/input"); got != "/dev/input/event2" {
		t.Fatalf("picked %q", got)
	}
}

func TestPageButtonEndpointNoSession(t *testing.T) {
	s := &Server{}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w := httptest.NewRecorder()
		s.handlePageButtons(w, httptest.NewRequest(method, "/api/page-buttons", nil))
		if method == http.MethodGet && (w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"supported":false`))) {
			t.Fatal(w.Code, w.Body.String())
		}
		if method == http.MethodPost && w.Code != 405 {
			t.Fatal(w.Code)
		}
	}
}
