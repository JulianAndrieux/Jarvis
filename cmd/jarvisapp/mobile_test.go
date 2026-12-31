package main

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Ticket « Version iPhone » : Jarvis s'installe sur l'écran d'accueil
// (application web installable) et se lit sur un écran de téléphone.

var pwaHeadTags = []string{
	`<link rel="manifest" href="/manifest.webmanifest">`,
	`<link rel="apple-touch-icon" href="/app-icon/180.png">`,
	`<meta name="apple-mobile-web-app-capable" content="yes">`,
	`<meta name="mobile-web-app-capable" content="yes">`,
	`<meta name="apple-mobile-web-app-title" content="Jarvis">`,
	`<meta name="apple-mobile-web-app-status-bar-style" content="default">`,
	`<meta name="theme-color" content="#faf9f5">`,
	`viewport-fit=cover`,
}

func headOf(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, "</head>")
	if i < 0 {
		t.Fatal("pas de <head>")
	}
	return body[:i]
}

func TestLayout_PWAMeta(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/notes", "/"} {
		head := headOf(t, page(t, s, path))
		for _, want := range pwaHeadTags {
			if !strings.Contains(head, want) {
				t.Errorf("%s : %s absent du <head>", path, want)
			}
		}
	}
}

// L'application installée ouvre d'abord la connexion : l'icône et le mode
// plein écran doivent y être aussi.
func TestLayout_LoginPagePWAMeta(t *testing.T) {
	s, _, _ := newAuthServer(t)
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/login", nil))
	head := headOf(t, rec.Body.String())
	for _, want := range pwaHeadTags {
		if !strings.Contains(head, want) {
			t.Errorf("/login : %s absent du <head>", want)
		}
	}
}

func mobileTabbar(body string) string {
	i := strings.Index(body, `<nav class="mobile-tabbar"`)
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i:], "</nav>")
	return body[i : i+j]
}

func TestMobileTabs_OnlyInUserSpace(t *testing.T) {
	s := spacesServer(t)
	bar := mobileTabbar(page(t, s, "/notes"))
	if bar == "" {
		t.Fatal("barre d'onglets mobile absente de l'application")
	}
	for _, href := range []string{`href="/"`, `href="/assistant"`, `href="/notes"`, `href="/emails"`, `href="/documents"`} {
		if !strings.Contains(bar, href) {
			t.Errorf("onglet %s absent", href)
		}
	}
	if mobileTabbar(page(t, s, "/admin/agents")) != "" {
		t.Error("l'Admin n'a pas de barre d'onglets mobile")
	}
}

func TestMobileTabs_ActiveTab(t *testing.T) {
	s := spacesServer(t)
	bar := mobileTabbar(page(t, s, "/emails"))
	i := strings.Index(bar, `href="/emails"`)
	if i < 0 {
		t.Fatal("onglet Emails absent")
	}
	end := strings.Index(bar[i:], ">")
	tag := bar[strings.LastIndex(bar[:i], "<a") : i+end]
	if !strings.Contains(tag, `class="active"`) || !strings.Contains(tag, `aria-current="page"`) {
		t.Errorf("l'onglet courant doit être marqué actif : %s", tag)
	}
	if strings.Count(bar, `aria-current="page"`) != 1 {
		t.Error("un seul onglet actif")
	}
}

func TestMobileTabs_MoreOpensFullNav(t *testing.T) {
	s := spacesServer(t)
	bar := mobileTabbar(page(t, s, "/tickets"))
	i := strings.Index(bar, `href="#app-nav"`)
	if i < 0 {
		t.Fatal("bouton « Plus » vers la barre des sections absent")
	}
	tag := bar[strings.LastIndex(bar[:i], "<a"):]
	tag = tag[:strings.Index(tag, ">")]
	if !strings.Contains(tag, `class="active"`) {
		t.Errorf("sur Tickets, « Plus » est l'onglet actif : %s", tag)
	}
	// Ticket « Améliorer l'ergonomie » : « Plus » ouvre le rail en tiroir.
	if !strings.Contains(tag, `data-action="toggle-nav"`) {
		t.Errorf("« Plus » doit ouvrir le rail des sections : %s", tag)
	}
}

// Les marges de sécurité de l'iPhone valent à toute largeur : un iPhone en
// paysage dépasse 700 px, avec l'encoche sur le côté.
func TestMobile_SafeAreaAtAllWidths(t *testing.T) {
	body := page(t, spacesServer(t), "/notes")
	firstMedia := strings.Index(body, "@media (max-width: 700px)")
	for _, sel := range []string{".page-wide", ".page-narrow"} {
		i := strings.Index(body, sel+" {")
		rule := cssRule(t, body, sel)
		if i > firstMedia {
			t.Errorf("%s : la règle doit précéder les règles mobiles (hors @media)", sel)
		}
		for _, want := range []string{"env(safe-area-inset-left)", "env(safe-area-inset-right)"} {
			if !strings.Contains(rule, want) {
				t.Errorf("%s : %s absent : %s", sel, want, rule)
			}
		}
	}
	if h := cssRule(t, body, "html.theme-user .app-header"); !strings.Contains(h, "padding-top: env(safe-area-inset-top)") {
		t.Errorf("en-tête sous l'encoche : %s", h)
	}
	// L'encoche n'est comptée qu'une fois : --header-h l'inclut (barre
	// latérale et fiche document s'y calent) et l'en-tête prend exactement
	// cette hauteur, sans la rajouter.
	vars := cssRule(t, body, "html.theme-user")
	if !strings.Contains(vars, "--header-h: calc(56px + env(safe-area-inset-top))") {
		t.Errorf("--header-h doit inclure l'encoche : %s", vars)
	}
	h := cssRule(t, body, "html.theme-user .app-header")
	if !strings.Contains(h, "height: var(--header-h);") {
		t.Errorf("l'en-tête doit avoir la hauteur --header-h : %s", h)
	}
	if hi := strings.Index(h, "height:"); hi >= 0 {
		decl := h[hi:]
		decl = decl[:strings.Index(decl+";", ";")]
		if strings.Contains(decl, "safe-area-inset-top") {
			t.Errorf("encoche comptée deux fois dans la hauteur de l'en-tête : %s", decl)
		}
	}
	drawer := cssRule(t, body, "html.nav-open .app-rail")
	rail := cssRule(t, body, ".app-rail")
	for _, want := range []string{"env(safe-area-inset-top)", "env(safe-area-inset-bottom)"} {
		if !strings.Contains(rail+drawer, want) {
			t.Errorf("rail : %s absent", want)
		}
	}
}

func TestMobile_TablesScroll(t *testing.T) {
	body := page(t, spacesServer(t), "/notes")
	if !strings.Contains(body, ".page-wide table, .page-narrow table { display: block; overflow-x: auto; }") {
		t.Error("sur téléphone, un tableau large défile au lieu d'élargir la page")
	}
}

func TestMobile_AdminUsable(t *testing.T) {
	body := page(t, spacesServer(t), "/admin/agents")
	i := strings.LastIndex(body, "@media (max-width: 700px)")
	if i < 0 {
		t.Fatal("règles mobiles absentes")
	}
	mobile := body[i:]
	for _, want := range []string{"html.theme-admin .app-header { height: auto;", "flex-wrap: wrap", "main.two-pane { flex-direction: column; height: auto; }"} {
		if !strings.Contains(mobile, want) {
			t.Errorf("Admin sur téléphone : %s absent", want)
		}
	}
}

func TestMobileTabs_CSSOnlyOnSmallScreens(t *testing.T) {
	body := page(t, spacesServer(t), "/notes")
	if !strings.Contains(body, ".mobile-tabbar { display: none; }") {
		t.Error("hors petit écran, la barre d'onglets mobile est masquée")
	}
	if !strings.Contains(body, "@media (max-width: 700px)") || !strings.Contains(body, "env(safe-area-inset-bottom)") {
		t.Error("règles mobiles (700 px, marges de sécurité de l'iPhone) attendues")
	}
	if !strings.Contains(body, "input, select, textarea { font-size: 16px; }") {
		t.Error("champs à 16 px sur mobile : sinon iOS zoome à chaque saisie")
	}
}

func TestLayout_SidebarDrawerMarkup(t *testing.T) {
	body := page(t, spacesServer(t), "/notes")
	for _, want := range []string{
		`<div class="sidebar-backdrop" data-action="toggle-sidebar"></div>`,
		`html.sidebar-open .sidebar {`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("tiroir de la barre latérale : %s absent", want)
		}
	}
	js := appJS(t)
	for _, want := range []string{`sidebar-open`, `matchMedia("(max-width: 1000px)")`} {
		if !strings.Contains(js, want) {
			t.Errorf("tiroir de la barre latérale : %s absent de app.js", want)
		}
	}
	if strings.Contains(body, "@media (max-width: 1000px) { .sidebar { display: none; } }") {
		t.Error("l'ancienne règle masquait la barre sans recours sur petit écran")
	}
}

func TestLayout_SidebarHiddenPreferenceUnchanged(t *testing.T) {
	js := appJS(t)
	for _, want := range []string{`localStorage.setItem("jarvis.sidebarHidden"`, `localStorage.getItem("jarvis.sidebarHidden")`, `toggle("sidebar-hidden")`} {
		if !strings.Contains(js, want) {
			t.Errorf("préférence du bureau : %s absent", want)
		}
	}
}

func TestManifest_ServedWithoutSession(t *testing.T) {
	s, _, _ := newAuthServer(t)
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/manifest.webmanifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, veut 200 sans session", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/manifest+json" {
		t.Errorf("Content-Type = %q", ct)
	}
	raw := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("manifeste illisible : %v", err)
	}
	str := func(k string) string { v, _ := raw[k].(string); return v }
	for k, want := range map[string]string{
		"name": "Jarvis", "short_name": "Jarvis", "start_url": "/", "scope": "/", "display": "standalone",
		"background_color": "#faf9f5", "theme_color": "#faf9f5", "lang": "fr",
	} {
		if str(k) != want {
			t.Errorf("%s = %q, veut %q", k, str(k), want)
		}
	}
	icons, _ := raw["icons"].([]any)
	sizes, maskable := map[string]bool{}, false
	for _, ic := range icons {
		m, _ := ic.(map[string]any)
		if m["type"] != "image/png" {
			t.Errorf("icône %v : PNG attendu", m)
		}
		sizes[m["sizes"].(string)] = true
		if p, _ := m["purpose"].(string); strings.Contains(p, "maskable") {
			maskable = true
		}
	}
	if !sizes["192x192"] || !sizes["512x512"] || !maskable {
		t.Errorf("icônes 192 et 512 (dont une maskable) attendues : %v", icons)
	}
}

func TestAppIcon_ServedWithoutSession(t *testing.T) {
	s, _, _ := newAuthServer(t)
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/app-icon/180.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, veut 200 sans session (iOS va chercher l'icône sans cookie)", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Errorf("Cache-Control = %q", cc)
	}
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || img.Bounds().Dx() != 180 {
		t.Errorf("PNG de 180 px attendu : %v", err)
	}
}

func TestAppIcon_UnknownSize404(t *testing.T) {
	s, _, _ := newAuthServer(t)
	for _, p := range []string{"/app-icon/181.png", "/app-icon/abc.png", "/app-icon/180", "/app-icon/2048.png"} {
		rec := httptest.NewRecorder()
		s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090"+p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s : code %d, veut 404 (liste blanche des tailles)", p, rec.Code)
		}
	}
}

func TestAppIcon_RenderedOnce(t *testing.T) {
	s := spacesServer(t)
	get := func() []byte {
		rec := httptest.NewRecorder()
		s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/app-icon/512.png", nil))
		return rec.Body.Bytes()
	}
	a, b := get(), get()
	if len(a) == 0 || !bytes.Equal(a, b) {
		t.Error("deux requêtes doivent rendre les mêmes octets")
	}
}
