package main

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
	"github.com/JulianAndrieux/Jarvis/internal/webguard"
)

// Norme (audit SEC-02, CSP complète) : les pages de Jarvis sont servies avec
// script-src 'self' — le navigateur refuse tout script inline et tout
// gestionnaire on…= ; le JavaScript vit dans static/app.js (délégation sur
// document, attributs data-*, htmx.onLoad pour ce qui s'initialise par
// page). Un script ou un gestionnaire inline ajouté à un gabarit ne
// marcherait pas : ces normes le refusent avant le navigateur.

const cspFix = "script inline interdit par la CSP (audit SEC-02) : mets-le dans static/app.js, délégation + data-*"

// appJS : le contenu de static/app.js.
func appJS(t *testing.T) string {
	t.Helper()
	b, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatalf("static/app.js : %v", err)
	}
	return string(b)
}

var (
	scriptTagRe     = regexp.MustCompile(`(?is)<script\b[^>]*>`)
	handlerLineRe   = regexp.MustCompile(`(?i)\son[a-z]+\s*=\s*["'{]`)
	handlerInTagRe  = regexp.MustCompile(`(?i)<[a-z][^<>]*\son[a-z]+\s*=`)
	externalSrcRe   = regexp.MustCompile(`(?i)\ssrc="/static/[^"]+"`)
	templFileFilter = func(name string) bool {
		return strings.HasSuffix(name, ".templ") ||
			(strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") && !strings.HasSuffix(name, "_templ.go"))
	}
)

// handwrittenFiles : les .templ et .go écrits à la main de cmd/jarvisapp et
// de ses gabarits.
func handwrittenFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{".", "templates"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !e.IsDir() && templFileFilter(e.Name()) {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	if len(out) < 10 {
		t.Fatalf("seulement %d fichiers : la norme ne voit rien", len(out))
	}
	return out
}

func TestTemplates_NoInlineScriptOrHandler(t *testing.T) {
	for _, path := range handwrittenFiles(t) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Lignes de commentaire ignorées (elles parlent parfois de <script>).
		lines := strings.Split(string(b), "\n")
		for i, l := range lines {
			if strings.HasPrefix(strings.TrimSpace(l), "//") {
				lines[i] = ""
			}
		}
		src := strings.Join(lines, "\n")
		for _, loc := range regexp.MustCompile(`(?i)<script`).FindAllStringIndex(src, -1) {
			end := strings.Index(src[loc[0]:], ">")
			if end < 0 {
				t.Errorf("%s : balise <script non fermée", path)
				continue
			}
			tag := src[loc[0] : loc[0]+end+1]
			if !externalSrcRe.MatchString(tag) {
				t.Errorf("%s : %s — %s", path, tag, cspFix)
			}
		}
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasSuffix(path, ".templ") && handlerLineRe.MatchString(line) {
				t.Errorf("%s:%d : gestionnaire inline %q — %s", path, i+1, trimmed, cspFix)
			}
			if strings.HasSuffix(path, ".go") && handlerInTagRe.MatchString(line) {
				t.Errorf("%s:%d : gestionnaire inline %q — %s", path, i+1, trimmed, cspFix)
			}
		}
		if strings.Contains(src, "templ.Raw(\"<script") {
			t.Errorf("%s : script inséré par templ.Raw — %s", path, cspFix)
		}
	}
}

// checkRenderedHTML : aucune balise <script> sans src="/static/…" ni avec un
// corps, aucun attribut on…=.
func checkRenderedHTML(t *testing.T, label, body string) {
	t.Helper()
	for _, loc := range scriptTagRe.FindAllStringIndex(body, -1) {
		tag := body[loc[0]:loc[1]]
		if !externalSrcRe.MatchString(tag) {
			t.Errorf("%s : %s — %s", label, tag, cspFix)
			continue
		}
		if !strings.HasPrefix(body[loc[1]:], "</script>") {
			t.Errorf("%s : %s suivi d'un corps — %s", label, tag, cspFix)
		}
	}
	if m := handlerInTagRe.FindString(body); m != "" {
		t.Errorf("%s : gestionnaire inline %.120q — %s", label, m, cspFix)
	}
}

func TestRenderedPages_NoInlineScriptOrHandler(t *testing.T) {
	// Serveur des espaces : Notes, Emails, Tickets, Classes et Modèle
	// rendent leurs vraies pages.
	s, store := spacesServerWithStore(t)
	seedFile(t, store, "w1", "lettre.docx", "word", "x", []byte("docx"), map[webapp.FileName][]byte{webapp.FileRendition: []byte("%PDF-rendition")})
	seedFile(t, store, "c1", "releve.csv", "csv", "text/csv", []byte("a;b\n1;2\n"), nil)
	mux, h := normFront(t, s)

	serve := func(path string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090"+path, nil).WithContext(ctx)
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	param := regexp.MustCompile(`\{[^}]*\}`)
	paths := []string{"/documents/w1", "/documents/c1", "/documents/c1/panel", "/documents/c1/view"}
	err := chi.Walk(mux, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method != http.MethodGet {
			return nil
		}
		path := param.ReplaceAllString(route, "x")
		if len(path) > 1 && path[len(path)-1] == '*' {
			path = path[:len(path)-1] + "x"
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk : %v", err)
	}
	html := 0
	for _, path := range paths {
		rec := serve(path)
		if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			continue
		}
		html++
		checkRenderedHTML(t, "GET "+path, rec.Body.String())
	}
	if html < 10 {
		t.Fatalf("seulement %d pages HTML vérifiées : la norme ne prouve rien", html)
	}
	t.Logf("%d pages HTML vérifiées", html)
}

func TestLayout_LoadsAppJSAndDisablesHtmxEval(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/", "/admin/architecture"} {
		body := page(t, s, path)
		end := strings.Index(body, "</head>")
		if end < 0 {
			t.Fatalf("%s : pas de </head>", path)
		}
		head := body[:end]
		i := strings.Index(head, `<meta name="htmx-config"`)
		if i < 0 {
			t.Fatalf("%s : <meta name=\"htmx-config\"> absent du <head>", path)
		}
		meta := head[i : i+strings.Index(head[i:], ">")]
		for _, want := range []string{"allowEval&#34;:false", "allowScriptTags&#34;:false"} {
			if !strings.Contains(meta, want) && !strings.Contains(meta, strings.ReplaceAll(want, "&#34;", `"`)) {
				t.Errorf("%s : %s absent de %s", path, want, meta)
			}
		}
		hx := strings.Index(head, `<script src="/static/htmx.min.js"></script>`)
		app := strings.Index(head, `<script src="/static/app.js"></script>`)
		if hx < 0 || app < 0 || app < hx {
			t.Errorf("%s : htmx.min.js puis app.js (sans defer) attendus dans le <head> (%d, %d)", path, hx, app)
		}
		if i > hx && hx >= 0 {
			t.Errorf("%s : la configuration d'htmx doit précéder son chargement", path)
		}
	}
}

func TestStaticAppJS(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	_, h := normFront(t, s)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/static/app.js", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("/static/app.js : %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	js := appJS(t)
	for _, bad := range []string{"eval(", "new Function", "fetch(", "XMLHttpRequest", "WebSocket", "sendBeacon", "innerHTML", "document.write"} {
		if strings.Contains(js, bad) {
			t.Errorf("app.js contient %q", bad)
		}
	}
	if !strings.Contains(js, "htmx.onLoad") {
		t.Error("app.js n'initialise rien après un échange htmx (htmx.onLoad)")
	}
}

// Chaque crochet posé par un gabarit est lu par app.js.
func TestAppJS_WiresEveryHook(t *testing.T) {
	js := appJS(t)
	actionRe := regexp.MustCompile(`data-action="([a-z0-9-]+)"`)
	actions := map[string]bool{}
	hooks := map[string]bool{}
	hookRe := regexp.MustCompile(`\b(data-(?:confirm|autosubmit|fallback|filter-types|md|dir-paths|file-label))\b`)
	err := fs.WalkDir(os.DirFS("templates"), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".templ") {
			return err
		}
		b, err := os.ReadFile(filepath.Join("templates", p))
		if err != nil {
			return err
		}
		for _, m := range actionRe.FindAllStringSubmatch(string(b), -1) {
			actions[m[1]] = true
		}
		for _, m := range hookRe.FindAllStringSubmatch(string(b), -1) {
			hooks[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) < 4 || len(hooks) < 5 {
		t.Fatalf("crochets trouvés : actions %v, attributs %v — la norme ne voit rien", actions, hooks)
	}
	for a := range actions {
		if !strings.Contains(js, `"`+a+`"`) {
			t.Errorf("data-action=%q posé par un gabarit mais inconnu d'app.js", a)
		}
	}
	for h := range hooks {
		if !strings.Contains(js, "["+h+"]") {
			t.Errorf("%s posé par un gabarit mais app.js ne le cherche pas ([%s])", h, h)
		}
	}
}

// Régression : en sortant les onsubmit="return confirm(…)", aucune
// confirmation ne doit disparaître.
func TestTemplates_ConfirmationsKept(t *testing.T) {
	want := map[string][]string{
		"notes.templ":     {`data-confirm="Supprimer définitivement cette note ? Ses tâches sont gardées."`, `data-confirm="Supprimer cette tâche ?"`},
		"projects.templ":  {`data-confirm="Supprimer ce projet ? Les éléments rattachés ne sont pas supprimés."`},
		"calendar.templ":  {`data-confirm="Retirer cet agenda ?"`},
		"assistant.templ": {`data-confirm="Supprimer cette consigne ? Sa conversation est gardée."`, `data-confirm="Supprimer cette préférence ?"`, `data-confirm="Supprimer cette conversation ?"`},
		"documents.templ": {`data-confirm={ SortConfirm(currentPath(v)) }`},
	}
	for file, texts := range want {
		b, err := os.ReadFile(filepath.Join("templates", file))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range texts {
			if !strings.Contains(string(b), text) {
				t.Errorf("%s : confirmation %s perdue", file, text)
			}
		}
	}
	if !strings.Contains(appJS(t), "confirm(") {
		t.Error("app.js ne demande plus de confirmation")
	}
}

// La visionneuse PDF du navigateur n'est pas une page de Jarvis : la réponse
// PDF ne porte que l'interdiction d'encadrement par un autre site.
func TestDocumentPDF_OnlyFrameAncestors(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	seedFile(t, store, "w1", "lettre.docx", "word", "x", []byte("docx"), map[webapp.FileName][]byte{webapp.FileRendition: []byte("%PDF-rendition")})
	_, h := normFront(t, s)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/documents/w1/pdf", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if v := rec.Header().Values("Content-Security-Policy"); len(v) != 1 || v[0] != webguard.FrameAncestors {
		t.Errorf("/pdf : CSP = %q, veut %q seule", v, webguard.FrameAncestors)
	}
}
