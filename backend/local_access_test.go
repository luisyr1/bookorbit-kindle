package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalReaderSession(t *testing.T) {
	const session = "12345678-9abc-4def-a012-3456789abcde"
	for _, tc := range []struct {
		name, host, method, path, origin, credential string
		wantCode                                     int
		wantCors                                     string
	}{
		{"Mesquite preflight", "127.0.0.1:4242", "OPTIONS", "/api/health", "null", "", 204, "null"},
		{"Mesquite request", "127.0.0.1:4242", "GET", "/api/health", "null", session, 200, "null"},
		{"legacy file origin", "127.0.0.1:4242", "GET", "/api/health", "file://", session, 200, "file://"},
		{"native request", "127.0.0.1:4242", "GET", "/api/health", "", session, 200, ""},
		{"missing Mesquite session", "127.0.0.1:4242", "GET", "/api/health", "null", "", 403, "null"},
		{"foreign site", "127.0.0.1:4242", "GET", "/api/health", "https://example.test", "", 403, ""},
		{"foreign host", "example.test", "GET", "/api/health", "", session, 403, ""},
		{"local cover", "127.0.0.1:4242", "GET", "/api/cover/42?session=" + session, "", "", 200, ""},
		{"local chapter illustration", "127.0.0.1:4242", "GET", "/api/local/42/epub/asset/OPS/img.png?session=" + session, "", "", 200, ""},
		{"local PDF page", "127.0.0.1:4242", "GET", "/api/local/42/pdf/page/2?dpi=170&session=" + session, "", "", 200, ""},
		{"query token cannot authorize metadata", "127.0.0.1:4242", "GET", "/api/health?session=" + session, "", "", 403, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := restrictLocalAPI(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}), session)
			r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.credential != "" {
				r.Header.Set(localSessionHeader, tc.credential)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.wantCode || w.Header().Get("Access-Control-Allow-Origin") != tc.wantCors {
				t.Fatalf("got status %d and CORS %q, want %d/%q", w.Code, w.Header().Get("Access-Control-Allow-Origin"), tc.wantCode, tc.wantCors)
			}
		})
	}
}
