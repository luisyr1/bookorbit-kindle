package main

import (
	"crypto/subtle"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
)

const localSessionHeader = "X-BookOrbit-Session"

var localSessionID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var localImageRoute = regexp.MustCompile(`^/api/(cover/[0-9]+|local/[0-9]+/(epub/asset/.+|pdf/page/[0-9]+))$`)

func readLocalSession(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	session := strings.TrimSpace(string(raw))
	if !localSessionID.MatchString(session) {
		return "", os.ErrInvalid
	}
	return session, nil
}

func localHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func restrictLocalAPI(next http.Handler, session string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localHost(r.Host) {
			http.Error(w, "loopback host required", http.StatusForbidden)
			return
		}
		origin := r.Header.Get("Origin")
		sameOrigin := origin == "http://"+r.Host
		kindleOrigin := session != "" && (origin == "null" || origin == "file://")
		if origin != "" && !sameOrigin && !kindleOrigin {
			http.Error(w, "origin not permitted", http.StatusForbidden)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" && !kindleOrigin {
			http.Error(w, "cross-site request not permitted", http.StatusForbidden)
			return
		}
		if kindleOrigin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, "+localSessionHeader)
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if session != "" && strings.HasPrefix(r.URL.Path, "/api/") {
			got := r.Header.Get(localSessionHeader)
			// Image loads cannot carry custom headers. Accept the credential
			// in the URL only for the reader's image-only GET/HEAD endpoints.
			if got == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) && localImageRoute.MatchString(r.URL.Path) {
				got = r.URL.Query().Get("session")
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(session)) != 1 {
				http.Error(w, "local reader session required", http.StatusForbidden)
				return
			}
			w.Header().Set("Referrer-Policy", "no-referrer")
		}
		next.ServeHTTP(w, r)
	})
}
