package templates

import "net/url"

// ProjectRow : un projet dans la liste.
type ProjectRow struct {
	ID          string
	Name        string
	Description string
	// Counts : ce que le projet regroupe, en une ligne.
	Counts string
}

// ProjectForm : la saisie d'un projet (rendue telle quelle après un refus).
type ProjectForm struct {
	Name, Description, Instructions string
	Error                           string
}

// ProjectsView : l'onglet Projets.
type ProjectsView struct {
	Projects []ProjectRow
	Form     ProjectForm
}

// ProjectItem : un élément rattaché, sur la fiche d'un projet.
type ProjectItem struct {
	Kind   string
	Target string
	Label  string
	Href   string
	Sub    string
	// Missing : l'élément a été supprimé depuis le rattachement.
	Missing bool
}

// ProjectOption : un choix dans une liste déroulante.
type ProjectOption struct {
	ID    string
	Label string
}

// ProjectView : la fiche d'un projet.
type ProjectView struct {
	ID   string
	Form ProjectForm
	// Saved : les champs tels qu'ils sont (Form porte la saisie).
	Description  string
	Instructions string
	Folders      []ProjectItem
	Notes        []ProjectItem
	Tasks        []ProjectItem
	// DoneTasks : tâches rattachées déjà faites (masquées).
	DoneTasks int
	Emails    []ProjectItem
	// MoreEmails : emails rattachés au-delà des derniers affichés.
	MoreEmails    int
	Conversations []ProjectItem
	FolderOptions []ProjectOption
	AssistantOn   bool
}

// ProjectLinksView : le bloc « Projets » de la fiche d'un élément.
type ProjectLinksView struct {
	Kind, Target, Back string
	In                 []ProjectOption
	Others             []ProjectOption
}

// ProjectsSlotURL : l'adresse du bloc « Projets » d'un élément.
func ProjectsSlotURL(kind, target, back string) string {
	u := "/projects/for?kind=" + url.QueryEscape(kind) + "&target=" + url.QueryEscape(target)
	if back != "" {
		u += "&back=" + url.QueryEscape(back)
	}
	return u
}
