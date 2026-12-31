package main

import (
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Norme (SEC-16) : une route GET ne déclare pas d'action. Une action se
// déclare en POST ou DELETE, où le contrôle d'origine la protège
// (TestMutatingRoutes_RejectCrossSiteRequests) ; un GET, lui, se déclenche
// par un simple lien ou une image d'un autre site.

// actionWords : verbes qui, dans un chemin, désignent une action. Liste
// indicative : un verbe absent passe sans être vu.
var actionWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`delete remove commit discard toggle archive unarchive
		paid unpaid reprocess retriage run refresh reset sync approve accept cancel develop
		analyze push resume resurrect deploy retry watch unwatch invite switch logout rename
		move sort ai draft seen retain ignore upload import update tags comment create save
		send mark seed`) {
		actionWords[w] = true
	}
}

// getWriters : les GET autorisés à écrire, chacun justifié.
var getWriters = map[string]string{
	"/auth/local":               "consomme le jeton de secours à usage unique et ouvre une session — c'est un lien",
	"/auth/callback":            "fin du flux OAuth, protégé par state + PKCE",
	"/documents/{id}/thumbnail": "miniature calculée et mémorisée au premier affichage, sans effet métier",
}

// getActionNamedPages : des pages dont le nom ressemble à un verbe mais
// qui n'écrivent rien.
var getActionNamedPages = map[string]string{
	"/import": "page Importer (formulaire) ; le dépôt est POST /jobs",
}

// actionWord découpe un chemin en mots (séparateurs / - _ ., paramètres
// {…} et * ignorés) et rend le premier verbe d'action trouvé.
func actionWord(route string) (string, bool) {
	for _, seg := range strings.Split(strings.ToLower(route), "/") {
		if seg == "" || seg == "*" || (strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}")) {
			continue
		}
		for _, w := range strings.FieldsFunc(seg, func(r rune) bool {
			return r == '-' || r == '_' || r == '.'
		}) {
			if actionWords[w] {
				return w, true
			}
		}
	}
	return "", false
}

func TestActionWord(t *testing.T) {
	flagged := map[string]string{
		"/documents/{id}/delete":         "delete",
		"/changes/commit":                "commit",
		"/emails/{id}/archive-no-reply":  "archive",
		"/logout":                        "logout",
		"/tasks/{id}/toggle":             "toggle",
		"/import":                        "import",
		"/assistant/{id}/changes/commit": "commit",
	}
	for route, word := range flagged {
		got, ok := actionWord(route)
		if !ok || got != word {
			t.Errorf("actionWord(%q) = %q, %v ; veut %q, true", route, got, ok, word)
		}
	}
	for _, route := range []string{
		"/documents/{id}/pdf", "/admin/tests", "/assistant/{id}/thread",
		"/app-icon/{file}", "/static/*", "/events/since", "/manifest.webmanifest",
		"/documents/{delete}", "/",
	} {
		if got, ok := actionWord(route); ok {
			t.Errorf("actionWord(%q) = %q, true ; veut false", route, got)
		}
	}
}

func TestGETRoutes_DeclareNoAction(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	seen := map[string]bool{}
	err := chi.Walk(s.Routes(), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method != http.MethodGet && method != http.MethodHead {
			return nil
		}
		seen[route] = true
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk : %v", err)
	}
	if len(seen) == 0 {
		t.Fatal("aucune route GET vue : le test ne prouve rien")
	}
	routes := make([]string, 0, len(seen))
	for r := range seen {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	for _, route := range routes {
		if _, ok := getWriters[route]; ok {
			continue
		}
		if _, ok := getActionNamedPages[route]; ok {
			continue
		}
		if w, ok := actionWord(route); ok {
			t.Errorf("GET %s contient le mot d'action %q : une action se déclare en POST ou DELETE "+
				"(contrôle d'origine, TestMutatingRoutes_RejectCrossSiteRequests). Si ce GET n'écrit rien, "+
				"ou écrit sans danger, ajoute-le à getActionNamedPages ou getWriters avec sa justification", route, w)
		}
	}
	for _, list := range []map[string]string{getWriters, getActionNamedPages} {
		for route := range list {
			if !seen[route] {
				t.Errorf("%s n'est plus une route GET : retire-la de la liste", route)
			}
		}
	}
	t.Logf("%d routes GET vérifiées", len(seen))
}
