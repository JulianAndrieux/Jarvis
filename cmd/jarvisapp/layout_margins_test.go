package main

import (
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
)

// Ticket « Améliorer l'ergonomie » : chaque page pose son contenu dans un
// conteneur (page-wide, page-narrow…), qui porte les marges — y compris
// celles de l'encoche de l'iPhone. Un contenu posé à même la colonne
// principale collerait aux bords de l'écran.

// firstContentClass : la classe de la première balise du contenu de la page
// (après la colonne principale de l'application, ou après l'en-tête de
// l'Admin), styles, scripts et commentaires ignorés.
func firstContentClass(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<div class="main-col">`)
	if start >= 0 {
		start += len(`<div class="main-col">`)
	} else {
		start = strings.Index(body, "</header>")
		if start < 0 {
			t.Fatal("ni colonne principale ni en-tête")
		}
		start += len("</header>")
	}
	rest := body[start:]
	for {
		rest = strings.TrimLeft(rest, " \t\r\n")
		switch {
		case strings.HasPrefix(rest, "<style"):
			rest = rest[strings.Index(rest, "</style>")+len("</style>"):]
		case strings.HasPrefix(rest, "<script"):
			rest = rest[strings.Index(rest, "</script>")+len("</script>"):]
		case strings.HasPrefix(rest, "<!--"):
			rest = rest[strings.Index(rest, "-->")+3:]
		case strings.HasPrefix(rest, "<"):
			tag := rest[:strings.Index(rest, ">")]
			i := strings.Index(tag, `class="`)
			if i < 0 {
				return ""
			}
			tag = tag[i+len(`class="`):]
			return tag[:strings.Index(tag, `"`)]
		default:
			t.Fatalf("texte hors balise au début du contenu : %.60q", rest)
		}
	}
}

func hasAnyClass(class string, want ...string) bool {
	for _, c := range strings.Fields(class) {
		for _, w := range want {
			if c == w {
				return true
			}
		}
	}
	return false
}

func TestUserPages_ContentInsideContainer(t *testing.T) {
	containers := []string{"page-wide", "page-narrow", "doc-shell"}
	check := func(s *Server, path string) {
		t.Helper()
		if c := firstContentClass(t, page(t, s, path)); !hasAnyClass(c, containers...) {
			t.Errorf("%s : contenu hors conteneur (classe %q)", path, c)
		}
	}
	s := spacesServer(t)
	for _, path := range []string{"/", "/notes", "/emails", "/documents", "/tickets", "/import", "/shortcuts"} {
		check(s, path)
	}
	as, _, _ := newAssistantServer(t, nil)
	check(as, "/assistant")
	check(newProjectsServer(t, false).s, "/projects")
	ms, _, _ := newMarketsServer(t)
	check(ms, "/markets")
	check(ms, "/markets/xi-out")
	// Les caméras ne répondent qu'aux appareils du tailnet.
	if c := firstContentClass(t, getFrom(newCamerasServer(t), "/cameras", "100.119.126.105:1").Body.String()); !hasAnyClass(c, containers...) {
		t.Errorf("/cameras : contenu hors conteneur (classe %q)", c)
	}
	if c := firstContentClass(t, getFrom(newNetworkServer(t), "/network", "100.119.126.105:1").Body.String()); !hasAnyClass(c, containers...) {
		t.Errorf("/network : contenu hors conteneur (classe %q)", c)
	}
	cs, _, _ := newChangesetServer(t)
	check(cs, "/changes")
}

func TestAdminPages_ContentInsideContainer(t *testing.T) {
	s := spacesServer(t)
	s.Journal = changes.NewFakeJournal()
	for path, containers := range map[string][]string{
		"/admin/activity":   {"page-wide", "page-narrow"},
		"/admin/agents":     {"page-wide", "page-narrow"},
		"/admin/classes":    {"two-pane"},
		"/admin/tests":      {"two-pane"},
		"/admin/model":      {"model-page"},
		"/admin/monitoring": {"page-wide"},
	} {
		if c := firstContentClass(t, page(t, s, path)); !hasAnyClass(c, containers...) {
			t.Errorf("%s : contenu hors conteneur (classe %q)", path, c)
		}
	}
	if c := firstContentClass(t, page(t, newAppMapServer(t), "/admin/map")); !hasAnyClass(c, "page-wide") {
		t.Errorf("/admin/map : contenu hors conteneur (classe %q)", c)
	}
	as, mgr, _ := newAuthServer(t)
	rec := getAs(as, signIn(t, mgr, "julian@example.test"), "/admin/environments")
	if c := firstContentClass(t, rec.Body.String()); !hasAnyClass(c, "page-wide", "page-narrow") {
		t.Errorf("/admin/environments : contenu hors conteneur (classe %q)", c)
	}
}
