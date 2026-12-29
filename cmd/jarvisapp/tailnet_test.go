package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Toute l'application, pas seulement les caméras : ni le Wi-Fi de la maison
// ni Internet ne doivent atteindre une page, un fichier ou une action.
func TestTailnetOnly(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})
	for _, tc := range []struct {
		remote, forwarded string
		auth              bool
		want              int
	}{
		{"127.0.0.1:1", "", false, 200},
		{"[::1]:1", "", false, 200},
		{"100.119.126.105:1", "", false, 200},
		{"[fd7a:115c:a1e0::1]:1", "", false, 200},
		{"192.168.178.20:1", "", false, 403},
		{"192.168.178.20:1", "", true, 403},
		{"[fe80::1%eth4]:1", "", false, 403},
		{"[2001:db8::1]:1", "", false, 403},
		{"8.8.8.8:1", "", false, 403},
		// Relayée (adresse publique) : seule la connexion peut la protéger.
		{"127.0.0.1:1", "8.8.8.8", false, 403},
		{"127.0.0.1:1", "8.8.8.8", true, 200},
	} {
		for _, method := range []string{"GET", "POST"} {
			req := httptest.NewRequest(method, "/documents", nil)
			req.RemoteAddr = tc.remote
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			rec := httptest.NewRecorder()
			tailnetOnly(ok, tc.auth).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("%s %+v : code %d", method, tc, rec.Code)
			}
		}
	}
}
