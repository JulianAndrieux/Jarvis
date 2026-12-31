package main

import (
	"strings"
	"testing"
)

// Ticket « Améliorer l'ergonomie » : les sections de l'application sont dans
// un rail vertical à gauche (inspiré de Claude desktop) ; l'en-tête du haut
// ne garde que les actions, sur une ligne fine.

// appHeader : l'en-tête de la page.
func appHeader(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<header class="app-header">`)
	if i < 0 {
		t.Fatal("no app header")
	}
	j := strings.Index(body[i:], "</header>")
	return body[i : i+j]
}

// cssRule : le texte d'une règle CSS, du sélecteur au '}' suivant.
func cssRule(t *testing.T, body, selector string) string {
	t.Helper()
	i := strings.Index(body, selector+" {")
	if i < 0 {
		t.Fatalf("CSS rule %q missing", selector)
	}
	j := strings.Index(body[i:], "}")
	return body[i : i+j]
}

// railOf : le rail de gauche de l'application.
func railOf(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<aside class="app-rail" id="app-rail">`)
	if i < 0 {
		t.Fatal("no left rail")
	}
	j := strings.Index(body[i:], "</aside>")
	return body[i : i+j]
}

func TestSpaces_UserNavHasNoChangesTab(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/", "/notes", "/documents"} {
		links := navLinks(page(t, s, path))
		for _, gone := range []string{`href="/changes"`, `href="/activity"`, `href="/admin/activity"`} {
			if strings.Contains(links, gone) {
				t.Errorf("%s: %s still in the sections", path, gone)
			}
		}
	}
}

func TestSpaces_UserRailNavigation(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/", "/documents", "/notes", "/emails", "/tickets", "/import"} {
		body := page(t, s, path)
		rail := strings.Index(body, `<aside class="app-rail" id="app-rail">`)
		head := strings.Index(body, `<header class="app-header">`)
		if rail < 0 || head < 0 || rail > head {
			t.Errorf("%s: want the rail before the header", path)
			continue
		}
		r := railOf(t, body)
		for _, want := range []string{`class="brand"`, `href="/assistant?new=1" class="rail-new"`, "Nouvelle conversation", `<nav class="app-nav" id="app-nav"`} {
			if !strings.Contains(r, want) {
				t.Errorf("%s: %s not in the rail", path, want)
			}
		}
		end := strings.Index(r, "</nav>")
		if end < 0 || !strings.Contains(r[end:], `href="/admin"`) {
			t.Errorf("%s: the Admin link must sit after the sections, at the bottom of the rail", path)
		}
		links := navLinks(body)
		for _, href := range []string{"/", "/assistant", "/projects", "/notes", "/emails", "/documents", "/markets", "/cameras", "/tickets", "/import", "/notifications"} {
			if !strings.Contains(links, `href="`+href+`"`) {
				t.Errorf("%s: section %s missing", path, href)
			}
		}
		for _, gone := range []string{"/changes", "/activity", "/tasks", "/admin"} {
			if strings.Contains(links, `href="`+gone+`"`) {
				t.Errorf("%s: %s must not be a section", path, gone)
			}
		}
		h := appHeader(t, body)
		for _, want := range []string{"sidebar-toggle", "quick-open-btn", "rail-toggle"} {
			if !strings.Contains(h, want) {
				t.Errorf("%s: %s not in the header", path, want)
			}
		}
		if strings.Contains(h, `class="app-nav"`) {
			t.Errorf("%s: the sections left the header", path)
		}
	}
}

func TestSpaces_UserRailCSS(t *testing.T) {
	body := page(t, spacesServer(t), "/")
	theme := cssRule(t, body, "html.theme-user")
	for _, want := range []string{"--header-h: calc(56px + env(safe-area-inset-top))", "--rail-w: 248px"} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme lacks %q: %s", want, theme)
		}
	}
	rail := cssRule(t, body, ".app-rail")
	for _, want := range []string{"position: sticky", "height: 100dvh", "overflow-y: auto", "width: var(--rail-w)"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail rule lacks %q: %s", want, rail)
		}
	}
	if nav := cssRule(t, body, "html.theme-user .app-nav"); !strings.Contains(nav, "flex-direction: column") {
		t.Errorf("sections stacked vertically: %s", nav)
	}
	if strings.Contains(body, "104px") {
		t.Error("the two-row header height (104px) is gone")
	}
}

func TestSpaces_RailCollapsePreference(t *testing.T) {
	body := page(t, spacesServer(t), "/notes")
	for _, want := range []string{
		`html.rail-collapsed .app-rail {`, `html.nav-open .app-rail {`,
		`<div class="rail-backdrop" data-action="toggle-nav"></div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rail collapse / drawer: %s missing", want)
		}
	}
	js := appJS(t)
	for _, want := range []string{
		`localStorage.setItem("jarvis.railCollapsed"`, `localStorage.getItem("jarvis.railCollapsed")`,
		`toggle("rail-collapsed")`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("rail collapse: %s missing from app.js", want)
		}
	}
}

func TestSpaces_ActiveSectionMarked(t *testing.T) {
	body := page(t, spacesServer(t), "/tickets")
	if !strings.Contains(navLinks(body), `href="/tickets" class="active"`) {
		t.Error("active section not marked")
	}
	if strings.Contains(body, "nav.scrollLeft") {
		t.Error("the horizontal-scroll script has no purpose in a vertical rail")
	}
}

func TestSpaces_UserPalette(t *testing.T) {
	body := page(t, spacesServer(t), "/")
	theme := cssRule(t, body, "html.theme-user")
	for _, want := range []string{"--bg: #faf9f5", "--accent: #b5522c"} {
		if !strings.Contains(theme, want) {
			t.Errorf("palette lacks %q: %s", want, theme)
		}
	}
	if !strings.Contains(cssRule(t, body, ".page-title h2"), "ui-serif") {
		t.Error("page titles in serif")
	}
}

func TestSpaces_AdminHeaderUnchanged(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/admin/architecture", "/admin/classes"} {
		body := page(t, s, path)
		if strings.Contains(appHeader(t, body), "header-top") || strings.Contains(body, `class="app-rail"`) {
			t.Errorf("%s: the admin header stays on one row, without rail", path)
		}
		links := navLinks(body)
		for _, href := range []string{"/admin/agents", "/admin/activity", "/admin/architecture", "/admin/classes", "/admin/model", "/admin/tests"} {
			if !strings.Contains(links, `href="`+href+`"`) {
				t.Errorf("%s: %s missing", path, href)
			}
		}
	}
}
