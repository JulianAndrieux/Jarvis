package templates

// Jalon 33 : deux espaces. adminPages : les onglets de l'Admin (thème
// sombre, sous /admin) ; toutes les autres pages sont l'application.
// Activité et Environnements les rejoignent au ticket « Améliorer
// l'ergonomie ».
var adminPages = map[string]bool{
	"agents": true, "activity": true, "architecture": true, "classes": true,
	"model": true, "tests": true, "environments": true, "monitoring": true,
	"features": true, "appmap": true,
}

func isAdmin(active string) bool { return adminPages[active] }

// htmxConfig : la configuration d'htmx (audit SEC-02, CSP complète) — ni
// eval (hx-on, js:, filtres d'évènements) ni exécution des <script> des
// fragments reçus : la CSP les refuserait de toute façon, et aucune page
// n'en dépend (tout est dans static/app.js).
const htmxConfig = `{"allowEval":false,"allowScriptTags":false}`

// mobileTab : un onglet de la barre du bas (ticket « Version iPhone »).
type mobileTab struct{ Href, Icon, Label, Active string }

// mobileTabs : les sections du quotidien sur téléphone ; les autres
// restent dans la barre des sections du haut, que « Plus » fait voir.
var mobileTabs = []mobileTab{
	{"/", "📊", "Accueil", "dashboard"},
	{"/assistant", "💬", "Assistant", "assistant"},
	{"/notes", "📝", "Notes", "notes"},
	{"/emails", "📧", "Emails", "emails"},
	{"/documents", "📄", "Documents", "documents"},
}

// isMobileMoreActive : la page courante n'a pas d'onglet dans la barre du
// bas — « Plus » la représente.
func isMobileMoreActive(active string) bool {
	for _, t := range mobileTabs {
		if t.Active == active {
			return false
		}
	}
	return true
}

func themeClass(active string) string {
	if isAdmin(active) {
		return "theme-admin"
	}
	return "theme-user"
}
