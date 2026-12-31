package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
	"github.com/JulianAndrieux/Jarvis/internal/webguard"
)

// Norme (audit SEC-02, clickjacking) : chaque réponse — page, fichier
// statique, caméra, erreur, redirection, refus 421 — interdit l'encadrement
// par une autre origine et porte nosniff et Referrer-Policy. Le handler
// testé est construit comme dans main.go (normFront → frontHandler).
//
// Hors de ce routeur : le serveur MCP de l'assistant (internal/mcp), qui
// ne sert aucune page (JSON-RPC derrière un jeton de session).

func assertSecurityHeaders(t *testing.T, label string, h http.Header) {
	t.Helper()
	found := false
	for _, v := range h.Values("Content-Security-Policy") {
		if strings.Contains(v, "frame-ancestors 'self'") {
			found = true
		}
		if strings.Contains(v, "frame-ancestors 'none'") {
			t.Errorf("%s : frame-ancestors 'none' empêcherait les aperçus", label)
		}
	}
	if !found {
		t.Errorf("%s : aucune CSP avec frame-ancestors 'self' (%q)", label, h.Values("Content-Security-Policy"))
	}
	if v := h.Values("X-Frame-Options"); len(v) != 1 || v[0] != "SAMEORIGIN" {
		t.Errorf("%s : X-Frame-Options = %q, veut un seul SAMEORIGIN", label, v)
	}
	if h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%s : X-Content-Type-Options absent", label)
	}
	if h.Get("Referrer-Policy") != "same-origin" {
		t.Errorf("%s : Referrer-Policy = %q", label, h.Get("Referrer-Policy"))
	}
}

// assertScriptPolicy (audit SEC-02, CSP complète) : une réponse HTML
// n'autorise aucun script inline ni eval — script-src 'self', ou
// default-src 'none' sans script-src (aperçus en bac à sable).
func assertScriptPolicy(t *testing.T, label string, h http.Header) {
	t.Helper()
	if !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		return
	}
	csps := h.Values("Content-Security-Policy")
	if len(csps) == 0 {
		t.Errorf("%s : page HTML sans CSP", label)
	}
	for _, csp := range csps {
		dirs := map[string]string{}
		for _, part := range strings.Split(csp, ";") {
			f := strings.Fields(part)
			if len(f) > 0 {
				dirs[f[0]] = strings.Join(f[1:], " ")
			}
		}
		script, hasScript := dirs["script-src"]
		switch {
		case hasScript:
			if !strings.Contains(script, "'self'") || strings.Contains(script, "'unsafe-inline'") || strings.Contains(script, "'unsafe-eval'") {
				t.Errorf("%s : script-src %q, veut 'self' sans unsafe-inline ni unsafe-eval", label, script)
			}
		case dirs["default-src"] == "'none'":
		default:
			t.Errorf("%s : CSP %q sans politique de script", label, csp)
		}
	}
}

func TestEveryGETRoute_SetsSecurityHeaders(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	mux, h := normFront(t, s)

	param := regexp.MustCompile(`\{[^}]*\}`)
	seen := map[string]bool{}
	checked := 0
	err := chi.Walk(mux, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method != http.MethodGet {
			return nil
		}
		seen[route] = true
		path := param.ReplaceAllString(route, "x")
		if len(path) > 1 && path[len(path)-1] == '*' {
			path = path[:len(path)-1] + "x"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequest(method, "http://127.0.0.1:8090"+path, nil).WithContext(ctx)
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assertSecurityHeaders(t, "GET "+route, rec.Header())
		assertScriptPolicy(t, "GET "+route, rec.Header())
		checked++
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk : %v", err)
	}
	if checked == 0 {
		t.Fatal("aucune route : la norme ne prouve rien")
	}
	for _, must := range []string{"/static/*", "/cameras/{name}/{file}", "/health", "/documents/{id}/view", "/documents/{id}/pdf"} {
		if !seen[must] {
			t.Fatalf("route %s absente du parcours : la norme ne couvre pas tout", must)
		}
	}
	t.Logf("%d routes GET vérifiées", checked)
}

func TestSecurityHeaders_OnRejectedHostAndLogin(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	_, h := normFront(t, s)
	req := httptest.NewRequest(http.MethodGet, "http://evil.example:8090/", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("hôte inconnu : code %d, veut 421", rec.Code)
	}
	assertSecurityHeaders(t, "421", rec.Header())

	as, _, _ := newAuthServer(t)
	_, ah := normFront(t, as)
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/documents", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec = httptest.NewRecorder()
	ah.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("sans session : code %d (%q), veut /login", rec.Code, rec.Header().Get("Location"))
	}
	assertSecurityHeaders(t, "redirection /login", rec.Header())
}

// Les aperçus sont encadrés par la fiche du document : ils doivent rester
// encadrables par Jarvis lui-même, et l'aperçu natif garder son bac à sable.
func TestPreviews_StillFramableBySelf(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	seedFile(t, store, "w1", "lettre.docx", "word", "x", []byte("docx"), map[webapp.FileName][]byte{webapp.FileRendition: []byte("%PDF-rendition")})
	seedFile(t, store, "c1", "releve.csv", "csv", "text/csv", []byte("a;b\n1;2\n"), nil)
	seedFile(t, store, "z1", "photos.zip", "other", "application/zip", []byte("PK"), nil)
	_, h := normFront(t, s)
	serve := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090"+path, nil)
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := serve("/documents/w1/pdf")
	if rec.Code != http.StatusOK {
		t.Fatalf("/pdf : code %d", rec.Code)
	}
	assertSecurityHeaders(t, "/pdf", rec.Header())
	if v := rec.Header().Values("Content-Security-Policy"); len(v) != 1 || v[0] != webguard.FrameAncestors {
		t.Errorf("/pdf : CSP = %q, veut %q seule (visionneuse PDF du navigateur)", v, webguard.FrameAncestors)
	}

	rec = serve("/documents/c1/view")
	if rec.Code != http.StatusOK {
		t.Fatalf("/view : code %d", rec.Code)
	}
	assertSecurityHeaders(t, "/view", rec.Header())
	csp := rec.Header().Values("Content-Security-Policy")
	if len(csp) != 1 {
		t.Fatalf("/view : CSP = %q, veut une seule", csp)
	}
	for _, want := range []string{"sandbox", "default-src 'none'", "frame-ancestors 'self'"} {
		if !strings.Contains(csp[0], want) {
			t.Errorf("/view : CSP %q sans %q", csp[0], want)
		}
	}

	rec = serve("/documents/z1/view")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Aperçu indisponible") {
		t.Fatalf("aperçu indisponible : code %d, corps %q", rec.Code, rec.Body.String())
	}
	assertSecurityHeaders(t, "aperçu indisponible", rec.Header())
}
