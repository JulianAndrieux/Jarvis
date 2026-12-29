package templates

// Ticket « Accès rapide à Jarvis » : la fenêtre Ctrl+K et la page
// Raccourcis.

// QuickItem : un résultat de la recherche globale.
type QuickItem struct {
	Href   string
	Label  string
	Detail string
}

// QuickSection : les résultats d'une source (documents, emails…).
// More : il y en a d'autres (MoreHref : où les voir) ; Error : la source
// n'a pas pu être lue.
type QuickSection struct {
	Title    string
	Icon     string
	MoreHref string
	Items    []QuickItem
	More     bool
	Error    string
}

// QuickResultsView : le fragment de résultats. Hint : pas de recherche
// (requête trop courte), seulement une aide ; AskHref : ouvre l'assistant
// avec la saisie pré-remplie.
type QuickResultsView struct {
	Query    string
	Hint     string
	AskHref  string
	Sections []QuickSection
}

// ShortcutsView : la page Raccourcis. Bookmarklet vide : l'hôte de la
// requête n'a pas permis de construire le favori.
type ShortcutsView struct {
	Bookmarklet      string
	AssistantEnabled bool
}
