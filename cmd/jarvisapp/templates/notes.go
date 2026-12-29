package templates

import (
	"net/url"
	"strconv"

	"github.com/JulianAndrieux/Jarvis/internal/notes"
)

// Notes et tâches (jalon 32 ; page unique depuis le ticket « Enlever
// tâches et simplifier notes ») : vues préparées par cmd/jarvisapp.

// DocLink : un document de la bibliothèque, par son nom.
type DocLink struct {
	ID   string
	Name string
}

// NoteCard : une note citée ailleurs (fiche d'un document ou d'un email).
type NoteCard struct {
	ID       string
	Title    string
	Archived bool
}

// NotesPageView : la page des notes — « À faire » en tête, puis toutes les
// notes actives (ou les archives), à la suite.
type NotesPageView struct {
	Search       string
	ShowArchived bool
	// ArchivedCount : le nombre de notes archivées (lien « Archives (N) »).
	ArchivedCount int
	// EditID : la note ouverte dans l'éditeur ("" : aucune).
	EditID string
	Items  []NoteItemView
	// Todo : les tâches ouvertes, par groupe ; Done : les terminées
	// (repliées), nil s'il n'y en a pas.
	Todo []TaskGroupView
	Done *TaskGroupView
	// Conflict : quelqu'un a modifié la note pendant la saisie — l'état
	// enregistré entre-temps (et son texte), à côté de la saisie de
	// l'utilisateur, qui n'est jamais perdue.
	Conflict     *notes.Note
	ConflictText string
}

// NoteItemView : une note sur la page. HTML est son texte rendu en
// Markdown (entièrement échappé, lignes « ^ » en cases) ; Text sert à
// l'éditeur.
type NoteItemView struct {
	ID       string
	Title    string
	Version  int
	Pinned   bool
	Archived bool
	Text     string
	HTML     string
	Updated  string
	Docs     []DocLink
	// MailID, MailSubject : l'email d'où vient la note ("" : aucun).
	MailID      string
	MailSubject string
	Editing     bool
}

// noteAnchorID : l'ancre d'une note sur la page.
func noteAnchorID(id string) string { return "note-" + id }

// notesSearchURL : la page des notes, archives ou non, recherche gardée.
func notesSearchURL(search string, archived bool) string {
	q := url.Values{}
	if search != "" {
		q.Set("q", search)
	}
	if archived {
		q.Set("archived", "1")
	}
	if len(q) == 0 {
		return "/notes"
	}
	return "/notes?" + q.Encode()
}

// noteEditURL : la page des notes, cette note ouverte dans l'éditeur (la
// recherche en cours gardée, pour que la note reste affichée).
func noteEditURL(search, id string) string {
	q := url.Values{"edit": {id}}
	if search != "" {
		q.Set("q", search)
	}
	return "/notes?" + q.Encode() + "#" + noteAnchorID(id)
}

// mdTool : un bouton de la barre d'outils Markdown de l'éditeur. Key
// est lu par le script (data-md).
type mdTool struct{ Key, Label, Title string }

var mdTools = []mdTool{
	{"bold", "B", "Gras (⌘/Ctrl+B)"},
	{"italic", "I", "Italique (⌘/Ctrl+I)"},
	{"strike", "S", "Barré"},
	{"h", "H", "Titre"},
	{"ul", "•", "Liste à puces"},
	{"caret", "^", "Tâche à faire"},
	{"code", "<>", "Code"},
	{"quote", "❝", "Citation"},
}

// TaskView : une tâche affichée.
type TaskView struct {
	ID        string
	Title     string
	Done      bool
	Due       string // "AAAA-MM-JJ"
	DueLabel  string // lisible (aujourd'hui, demain, lundi, 30/09)
	Overdue   bool
	Priority  notes.Priority
	NoteID    string
	NoteTitle string
	DocID     string
	DocName   string
	// MailID, MailSubject : l'email d'où vient la tâche (jalon 39).
	MailID      string
	MailSubject string
}

// TaskGroupView : un groupe de la todo.
type TaskGroupView struct {
	Bucket notes.Bucket
	Label  string
	Tasks  []TaskView
}

<<<<<<< HEAD
// NoteView : une note ouverte.
type NoteView struct {
	Note   notes.Note
	Blocks NoteBlocksView
	Docs   []DocLink
	Tasks  []TaskGroupView
	// Choices : documents proposés pour un nouveau lien.
	Choices []DocLink
	// MailSubject : l'objet de l'email d'où vient la note (Note.MailID).
	MailSubject string
	// Conflict : quelqu'un a modifié la note pendant la saisie. Note porte
	// alors ce que l'utilisateur venait d'écrire (sa saisie n'est jamais
	// perdue), et Conflict l'état enregistré entre-temps — les deux côtés,
	// pour qu'il choisisse.
	Conflict *notes.Note
}

// TaskEditView : le formulaire d'une tâche.
type TaskEditView struct {
	Task  notes.Task
	Notes []DocLink // notes proposées (même forme : identifiant + titre)
	Docs  []DocLink
	Error string
	// Agenda : les événements de l'agenda le jour de l'échéance (ticket
	// « Agenda » ; vide sans échéance ou sans agenda visible).
	Agenda []SideItem
}

=======
>>>>>>> main
// DocumentLinksView : notes et tâches liées à un document.
type DocumentLinksView struct {
	DocID string
	Notes []NoteCard
	Tasks []TaskGroupView
}

// quickAddHelp : la syntaxe de la saisie rapide.
const quickAddHelp = "En fin de saisie : aujourd'hui, demain, lundi…, 30/09 ou 30/09/2026 pour l'échéance ; ! pour une priorité haute, !basse pour une basse."

// caretHelp : la syntaxe des tâches écrites dans une note.
const caretHelp = "« ^ » en début de ligne crée une tâche à faire : ^ Appeler le plombier demain ! (échéance et ! comme la saisie rapide)."

// taskLink : où retrouver une tâche — sa note s'il en a une (la ligne
// « ^ » qui l'a créée), sinon « À faire » de la page des notes.
func taskLink(t TaskView) string {
	if t.NoteID != "" {
		return "/notes#" + noteAnchorID(t.NoteID)
	}
	return "/notes#a-faire"
}

// noteLink : une note citée ailleurs, sur la page des notes.
func noteLink(n NoteCard) string {
	if n.Archived {
		return "/notes?archived=1#note-" + n.ID
	}
	return "/notes#note-" + n.ID
}

// itoa : un entier dans un attribut de gabarit (la version de la note
// portée par le formulaire).
func itoa(n int) string { return strconv.Itoa(n) }
