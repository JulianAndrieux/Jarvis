package main

import (
	"strings"
	"testing"
)

// Ticket "Barre sections" : l'en-tête de l'application tient sur deux lignes
// fixes — la marque et les actions, puis les sections sur une ligne qui
// défile au lieu de passer à la ligne.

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

func TestSpaces_UserHeaderHasTwoRows(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/", "/documents", "/notes", "/emails", "/tickets", "/import"} {
		body := page(t, s, path)
		h := appHeader(t, body)
		top, nav := strings.Index(h, `class="header-top"`), strings.Index(h, `class="app-nav"`)
		if top < 0 || nav < 0 || top > nav {
			t.Errorf("%s: want the header-top row before the section bar", path)
			continue
		}
		row := h[top:nav]
		for _, want := range []string{`class="brand"`, "sidebar-toggle", `href="/admin"`} {
			if !strings.Contains(row, want) {
				t.Errorf("%s: %s not in the first row", path, want)
			}
		}
		links := navLinks(body)
		if strings.Contains(links, "sidebar-toggle") || strings.Contains(links, `href="/admin"`) {
			t.Errorf("%s: actions inside the section bar", path)
		}
		for _, href := range []string{"/", "/assistant", "/notes", "/emails", "/documents", "/markets", "/cameras", "/tickets", "/import", "/changes", "/activity"} {
			if !strings.Contains(links, `href="`+href+`"`) {
				t.Errorf("%s: section %s missing", path, href)
			}
		}
		// Ticket « Enlever tâches et simplifier notes » : plus d'onglet
		// Tâches, elles sont dans « À faire » de la page Notes.
		if strings.Contains(links, `href="/tasks"`) {
			t.Errorf("%s: l'onglet Tâches est encore dans la navigation", path)
		}
	}
}

// La barre des sections ne passe jamais à la ligne, et la hauteur déclarée
// (barre latérale collante, fiche document) est celle des deux lignes.
func TestSpaces_UserSectionBarNeverWraps(t *testing.T) {
	body := page(t, spacesServer(t), "/")
	nav := cssRule(t, body, "html.theme-user .app-nav")
	for _, want := range []string{"flex-wrap: nowrap", "overflow-x: auto", "height: 48px"} {
		if !strings.Contains(nav, want) {
			t.Errorf("section bar rule lacks %q: %s", want, nav)
		}
	}
	if theme := cssRule(t, body, "html.theme-user"); !strings.Contains(theme, "--header-h: 104px") {
		t.Errorf("header height must be both rows (56+48): %s", theme)
	}
	if top := cssRule(t, body, "html.theme-user .header-top"); !strings.Contains(top, "height: 56px") {
		t.Errorf("first row height: %s", top)
	}
}

func TestSpaces_AdminHeaderUnchanged(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/admin/architecture", "/admin/classes"} {
		body := page(t, s, path)
		if strings.Contains(appHeader(t, body), "header-top") {
			t.Errorf("%s: the admin header stays on one row", path)
		}
		links := navLinks(body)
		for _, href := range []string{"/admin/agents", "/admin/architecture", "/admin/classes", "/admin/model", "/admin/tests"} {
			if !strings.Contains(links, `href="`+href+`"`) {
				t.Errorf("%s: %s missing", path, href)
			}
		}
	}
}

// Sur une page étroite, la barre défile : l'onglet actif est ramené en vue.
func TestSpaces_ActiveSectionScrolledIntoView(t *testing.T) {
	body := page(t, spacesServer(t), "/tickets")
	if !strings.Contains(body, `id="app-nav"`) {
		t.Fatal("section bar has no id")
	}
	if !strings.Contains(navLinks(body), `href="/tickets" class="active"`) {
		t.Error("active section not marked")
	}
	end := strings.Index(body, "</nav>")
	if !strings.Contains(body[end:], "nav.scrollLeft") {
		t.Error("no script bringing the active section into view")
	}
}
