package templates

// CalendarSettingsView : la page des agendas. Jamais l'adresse d'un
// agenda : seulement son nom et son serveur.
type CalendarSettingsView struct {
	Sources []CalendarSourceView
	// Error : refus du dernier enregistrement ; Name : le nom saisi, gardé
	// (l'adresse, elle, n'est jamais renvoyée).
	Error string
	Name  string
	// ConfigError : configuration illisible (mauvaise clé…).
	ConfigError string
}

// CalendarSourceView : un agenda configuré.
type CalendarSourceView struct {
	Name        string
	Masked      string
	LastOK      string
	Error       string
	Events      int
	Skipped     int
	Unsupported int
}
