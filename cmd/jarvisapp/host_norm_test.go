package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Norme (audit SEC-01, rebinding DNS) : chaque route montée — GET compris,
// fichiers statiques et caméras compris — répond 421 à un hôte inconnu,
// même quand tout le reste ressemble à une requête de la page elle-même
// (connexion depuis 127.0.0.1, Sec-Fetch-Site: same-origin : exactement ce
// que voit Jarvis lors d'un rebinding). Le handler testé est construit par
// les mêmes fonctions que main.go (mountStatic, frontHandler).
//
// Hors de ce routeur : le serveur MCP de l'assistant (internal/mcp, Hub).
// Il écoute sur un port libre de 127.0.0.1 avec son propre http.Server, et
// chaque appel exige un jeton de session de 32 octets (seul son SHA-256
// est gardé), qu'une page web ne connaît pas : une page rebindée ne peut
// rien y appeler.

func normFront(t *testing.T, s *Server) (chi.Router, http.Handler) {
	t.Helper()
	mux := s.Routes()
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		t.Fatal(err)
	}
	mountStatic(mux, static)
	hosts, err := hostAllowList(hostConfig{
		Addr: "127.0.0.1:8090", Public: mustPublic(t),
		Hostname: fixedHostname("monpc"), InterfaceAddrs: ifaceAddrs("100.101.102.103"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return mux, s.frontHandler(mux, hosts, true)
}

func TestEveryRoute_RejectsUnknownHost(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	mux, h := normFront(t, s)

	param := regexp.MustCompile(`\{[^}]*\}`)
	seen := map[string]bool{}
	checked := 0
	err := chi.Walk(mux, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		seen[route] = true
		path := param.ReplaceAllString(route, "x")
		if len(path) > 1 && path[len(path)-1] == '*' {
			path = path[:len(path)-1] + "x"
		}
		for _, host := range []string{"evil.example:8090", "127.0.0.1.nip.io:8090", "localhost.evil.example"} {
			req := httptest.NewRequest(method, "http://"+host+path, nil)
			req.RemoteAddr = "127.0.0.1:5000"
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("Origin", "http://"+host)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusMisdirectedRequest {
				t.Errorf("%s %s (hôte %s) : code %d, veut 421", method, route, host, rec.Code)
			}
		}
		checked++
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk : %v", err)
	}
	if checked == 0 {
		t.Fatal("aucune route : la norme ne prouve rien")
	}
	for _, must := range []string{"/static/*", "/cameras/{name}/{file}", "/health", "/manifest.webmanifest"} {
		if !seen[must] {
			t.Fatalf("route %s absente du parcours : la norme ne couvre pas tout", must)
		}
	}
	t.Logf("%d routes vérifiées", checked)
}

// Le pendant : les hôtes de Jarvis passent (bouclage, IP Tailscale, adresse
// publique de l'iPhone par Tailscale Serve), sans effet de bord.
func TestKnownHosts_Pass(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	_, h := normFront(t, s)
	check := func(h http.Handler, host string, forwarded bool) {
		t.Helper()
		for _, path := range []string{"/health", "/static/htmx.min.js", "/manifest.webmanifest"} {
			req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
			req.RemoteAddr = "127.0.0.1:5000"
			if forwarded {
				req.Header.Set("X-Forwarded-For", "100.80.0.2")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code == http.StatusMisdirectedRequest || rec.Code >= 400 {
				t.Errorf("GET %s (hôte %s) : code %d, veut accepté", path, host, rec.Code)
			}
		}
	}
	for _, host := range []string{"127.0.0.1:8090", "localhost:8090", "[::1]:8090", "100.101.102.103:8090", "monpc:8090", "jarvis.tail1234.ts.net"} {
		check(h, host, false)
	}

	// Chemin de l'iPhone : Tailscale Serve relaie vers 127.0.0.1 avec
	// l'hôte public et X-Forwarded-For, l'authentification activée.
	as, _, _ := newAuthServer(t)
	as.Public = mustPublic(t)
	_, ah := normFront(t, as)
	check(ah, "jarvis.tail1234.ts.net", true)
}
