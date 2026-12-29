package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
)

// Notes et tâches (jalon 32, simplifiées par le ticket « Enlever tâches
// et simplifier notes ») : une seule page, toutes les notes à la suite,
// modifiables sur place et archivables ; en tête, « À faire », toutes les
// tâches — dont celles nées des lignes « ^ » des notes. Plus d'onglet
// Tâches : ses adresses mènent à cette section.

func (s *Server) notesRoutes(r chi.Router) {
	r.Get("/notes", s.handleNotes)
	r.Post("/notes", s.handleNoteCreate)
	r.Get("/notes/{id}", s.handleNote)
	r.Post("/notes/{id}", s.handleNoteSave)
	r.Post("/notes/{id}/archive", s.handleNoteArchive)
	r.Post("/notes/{id}/unarchive", s.handleNoteUnarchive)
	r.Post("/notes/{id}/delete", s.handleNoteDelete)
	// L'ancien onglet Tâches : ses adresses (favoris, liens d'avant)
	// mènent à la section « À faire » de la page des notes.
	r.Get("/tasks", redirectToTodo)
	r.Get("/tasks/{id}", redirectToTodo)
	r.Post("/tasks", s.handleTaskAdd)
	r.Post("/tasks/{id}/toggle", s.handleTaskToggle)
	r.Post("/tasks/{id}/delete", s.handleTaskDelete)
	r.Get("/documents/{id}/links", s.handleDocumentLinks)
}

// todoAnchor : la section « À faire » de la page des notes.
const todoAnchor = "/notes#a-faire"

func redirectToTodo(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, todoAnchor, http.StatusMovedPermanently)
}

// noteAnchor : une note sur la page des notes (les archivées sont dans
// les archives).
func noteAnchor(n notes.Note) string {
	if n.Archived {
		return "/notes?archived=1#note-" + n.ID
	}
	return "/notes#note-" + n.ID
}

func (s *Server) notesEnabled(w http.ResponseWriter) bool {
	if s.Notes == nil {
		http.Error(w, "notes et tâches non configurées", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func renderPage(w http.ResponseWriter, r *http.Request, status int, c templ.Component, what string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := c.Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render %s: %v\n", what, err)
	}
}

func serverError(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// localBack : la page où revenir après une action, seulement si elle est
// dans l'application (jamais « //autre-site » ni une URL absolue).
func localBack(back, fallback string) string {
	if strings.HasPrefix(back, "/") && !strings.HasPrefix(back, "//") && !strings.ContainsAny(back, "\\\r\n") {
		return back
	}
	return fallback
}

// --- Notes ---

// noteEdit : la note ouverte dans l'éditeur, et après un conflit, la
// saisie de l'utilisateur à réafficher à côté de l'état enregistré.
type noteEdit struct {
	id          string
	title, text string
	conflict    *notes.Note
}

func (s *Server) handleNotes(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	v, err := s.notesPageView(r, noteEdit{id: r.URL.Query().Get("edit")})
	if err != nil {
		serverError(w, err)
		return
	}
	renderPage(w, r, http.StatusOK, templates.NotesPage(v), "notes")
}

// notesPageView assemble la page des notes. Un seul exemplaire, pour que
// la page rendue après un conflit d'enregistrement soit la page normale.
func (s *Server) notesPageView(r *http.Request, edit noteEdit) (templates.NotesPageView, error) {
	ctx := r.Context()
	db := s.Notes.DB(ctx)
	q := r.URL.Query()
	v := templates.NotesPageView{Search: q.Get("q"), ShowArchived: q.Get("archived") != "", EditID: edit.id}
	list, err := db.ListNotes(ctx, notes.NoteQuery{Search: v.Search, HideArchived: !v.ShowArchived, OnlyArchived: v.ShowArchived})
	if err != nil {
		return v, err
	}
	archived, err := db.ListNotes(ctx, notes.NoteQuery{OnlyArchived: true})
	if err != nil {
		return v, err
	}
	v.ArchivedCount = len(archived)
	tasks, err := db.ListTasks(ctx, notes.TaskQuery{})
	if err != nil {
		return v, err
	}
	for _, g := range s.taskGroups(ctx, tasks, taskContext{}) {
		if g.Bucket == notes.Done {
			done := g
			v.Done = &done
			continue
		}
		v.Todo = append(v.Todo, g)
	}
	taskDone := map[string]bool{}
	for _, t := range tasks {
		taskDone[t.ID] = t.Done
	}

	if edit.conflict != nil && !containsNote(list, edit.conflict.ID) {
		list = append([]notes.Note{*edit.conflict}, list...)
	}
	var docIDs, mailIDs []string
	for _, n := range list {
		docIDs = append(docIDs, n.DocIDs...)
		mailIDs = append(mailIDs, nonEmpty(n.MailID)...)
	}
	docNames := s.docNames(ctx, docIDs)
	mailSubjects := s.mailSubjects(ctx, mailIDs)
	for _, n := range list {
		item := templates.NoteItemView{
			ID: n.ID, Title: n.Title, Version: n.Version, Pinned: n.Pinned, Archived: n.Archived,
			Text:    notes.ActiveText(n),
			HTML:    projectinfo.RenderMarkdown(notes.RenderCaretLines(notes.ActiveText(n), caretState(n, taskDone))),
			Updated: n.UpdatedAt.Local().Format("02/01/2006 15:04"),
			MailID:  n.MailID, MailSubject: mailSubjects[n.MailID],
			Editing: n.ID == edit.id,
		}
		for _, d := range n.DocIDs {
			item.Docs = append(item.Docs, templates.DocLink{ID: d, Name: docNames[d]})
		}
		if edit.conflict != nil && n.ID == edit.conflict.ID {
			// Sa saisie, intacte ; la version portée devient celle du
			// store, pour qu'un second enregistrement délibéré passe.
			item.Title, item.Text, item.Version, item.Editing = edit.title, edit.text, edit.conflict.Version, true
			current := *edit.conflict
			v.Conflict = &current
			v.ConflictText = notes.ActiveText(current)
		}
		v.Items = append(v.Items, item)
	}
	return v, nil
}

// caretState : l'état de la tâche née de chaque ligne « ^ » de la note
// (inconnue si elle a été supprimée ou n'est pas encore créée).
func caretState(n notes.Note, taskDone map[string]bool) func(string) (bool, bool) {
	byLine := map[string]string{}
	for _, b := range notes.BlocksOf(n) {
		if b.Archived {
			continue
		}
		for _, ct := range b.CaretTasks {
			byLine[ct.Line] = ct.TaskID
		}
	}
	return func(line string) (bool, bool) {
		id, ok := byLine[line]
		if !ok {
			return false, false
		}
		done, known := taskDone[id]
		return done, known
	}
}

func containsNote(list []notes.Note, id string) bool {
	for _, n := range list {
		if n.ID == id {
			return true
		}
	}
	return false
}

func (s *Server) handleNoteCreate(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	n, err := s.Notes.NewNote(r.Context(), r.FormValue("doc"))
	if err != nil {
		serverError(w, err)
		return
	}
	// Elle s'ouvre directement dans l'éditeur : il n'y a rien à lire.
	http.Redirect(w, r, "/notes?edit="+n.ID+"#note-"+n.ID, http.StatusSeeOther)
}

// handleNote : l'adresse d'une note (liens d'un email, de l'assistant, du
// journal) mène à elle sur la page des notes.
func (s *Server) handleNote(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	ctx := r.Context()
	n, ok, err := s.Notes.DB(ctx).GetNote(ctx, chi.URLParam(r, "id"))
	if err != nil {
		serverError(w, err)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, noteAnchor(n), http.StatusSeeOther)
}

func (s *Server) handleNoteSave(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	title := r.FormValue("title")
	version, _ := strconv.Atoi(r.FormValue("version"))
	text := r.FormValue("text")
	if _, sent := r.Form["text"]; !sent {
		// Un formulaire sans texte (titre seul) ne l'efface pas.
		n, ok, err := s.Notes.DB(ctx).GetNote(ctx, id)
		if err != nil {
			serverError(w, err)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		text = notes.ActiveText(n)
	}

	n, err := s.Notes.SaveNoteText(ctx, id, version, title, text)
	var conflict *notes.Conflict
	if errors.As(err, &conflict) {
		// Sa saisie est réaffichée telle quelle, à côté de ce qui a été
		// enregistré entre-temps : jamais d'écrasement muet, jamais de
		// saisie perdue.
		current := conflict.Current
		v, verr := s.notesPageView(r, noteEdit{id: id, title: title, text: text, conflict: &current})
		if verr != nil {
			serverError(w, verr)
			return
		}
		renderPage(w, r, http.StatusConflict, templates.NotesPage(v), "note conflict")
		return
	}
	if err != nil && n.ID == "" {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		// La note est enregistrée ; une tâche « ^ » n'a pas pu être créée :
		// elle le sera au prochain enregistrement.
		fmt.Fprintf(os.Stderr, "jarvisapp: tâches de la note %s : %v\n", id, err)
	}
	http.Redirect(w, r, noteAnchor(n), http.StatusSeeOther)
}

func (s *Server) handleNoteArchive(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	if _, err := s.Notes.ArchiveNote(r.Context(), chi.URLParam(r, "id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Redirect(w, r, "/notes", http.StatusSeeOther)
}

func (s *Server) handleNoteUnarchive(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	n, err := s.Notes.UnarchiveNote(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Redirect(w, r, noteAnchor(n), http.StatusSeeOther)
}

func (s *Server) handleNoteDelete(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	if err := s.Notes.DeleteNote(r.Context(), chi.URLParam(r, "id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Redirect(w, r, localBack(r.FormValue("back"), "/notes"), http.StatusSeeOther)
}

// --- Tâches ---

func (s *Server) handleTaskAdd(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	if _, err := s.Notes.AddTask(r.Context(), r.FormValue("text"), r.FormValue("note"), r.FormValue("doc")); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, localBack(r.FormValue("back"), todoAnchor), http.StatusSeeOther)
}

func (s *Server) handleTaskToggle(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	if _, err := s.Notes.ToggleTask(r.Context(), chi.URLParam(r, "id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Redirect(w, r, localBack(r.FormValue("back"), todoAnchor), http.StatusSeeOther)
}

func (s *Server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	if err := s.Notes.DeleteTask(r.Context(), chi.URLParam(r, "id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Redirect(w, r, localBack(r.FormValue("back"), todoAnchor), http.StatusSeeOther)
}

// handleDocumentLinks : notes et tâches liées à un document (fragment
// chargé par la fiche du document).
func (s *Server) handleDocumentLinks(w http.ResponseWriter, r *http.Request) {
	if s.Notes == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	ns, err := s.Notes.DB(ctx).ListNotes(ctx, notes.NoteQuery{DocID: id})
	if err != nil {
		serverError(w, err)
		return
	}
	tasks, err := s.Notes.DB(ctx).ListTasks(ctx, notes.TaskQuery{DocID: id})
	if err != nil {
		serverError(w, err)
		return
	}
	v := templates.DocumentLinksView{DocID: id, Notes: noteCards(ns), Tasks: s.taskGroups(ctx, tasks, taskContext{docID: id})}
	renderPage(w, r, http.StatusOK, templates.DocumentLinks(v), "document links")
}

// --- Vues ---

// taskContext : la page qui affiche les tâches — sur la fiche d'un
// document (ou d'un email), le lien vers ce même document n'est pas
// répété sur chaque tâche.
type taskContext struct{ docID, mailID string }

func (s *Server) taskGroups(ctx context.Context, tasks []notes.Task, here taskContext) []templates.TaskGroupView {
	now := s.Notes.Clock()
	var noteIDs, docIDs, mailIDs []string
	for _, t := range tasks {
		if t.NoteID != "" {
			noteIDs = append(noteIDs, t.NoteID)
		}
		if t.DocID != "" {
			docIDs = append(docIDs, t.DocID)
		}
		if t.MailID != "" && t.MailID != here.mailID {
			mailIDs = append(mailIDs, t.MailID)
		}
	}
	noteTitles := s.noteTitles(ctx, noteIDs)
	docNames := s.docNames(ctx, docIDs)
	mailSubjects := s.mailSubjects(ctx, mailIDs)
	var out []templates.TaskGroupView
	for _, g := range notes.GroupTasks(tasks, now) {
		gv := templates.TaskGroupView{Bucket: g.Bucket, Label: g.Bucket.Label()}
		for _, t := range g.Tasks {
			if here.docID != "" && t.DocID == here.docID {
				t.DocID = ""
			}
			if here.mailID != "" && t.MailID == here.mailID {
				t.MailID = ""
			}
			gv.Tasks = append(gv.Tasks, templates.TaskView{
				ID: t.ID, Title: t.Title, Done: t.Done, Due: t.Due,
				DueLabel: notes.DueLabel(t.Due, now), Overdue: notes.BucketOf(t, now) == notes.Overdue,
				Priority: t.Priority,
				NoteID:   t.NoteID, NoteTitle: noteTitles[t.NoteID],
				DocID: t.DocID, DocName: docNames[t.DocID],
				MailID: t.MailID, MailSubject: mailSubjects[t.MailID],
			})
		}
		out = append(out, gv)
	}
	return out
}

<<<<<<< HEAD
func (s *Server) taskEditView(ctx context.Context, t notes.Task, errMsg string) templates.TaskEditView {
	v := templates.TaskEditView{Task: t, Docs: s.recentDocs(ctx), Error: errMsg, Agenda: s.taskAgenda(ctx, t.Due)}
	if all, err := s.Notes.DB(ctx).ListNotes(ctx, notes.NoteQuery{}); err == nil {
		for _, n := range all {
			v.Notes = append(v.Notes, templates.DocLink{ID: n.ID, Name: n.Title})
		}
	}
	return v
}

=======
>>>>>>> main
// noteTitles : le titre de chaque note demandée (vide si introuvable).
func (s *Server) noteTitles(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	for _, id := range ids {
		if _, done := out[id]; done {
			continue
		}
		n, ok, err := s.Notes.DB(ctx).GetNote(ctx, id)
		if err == nil && ok {
			out[id] = n.Title
		} else {
			out[id] = "note supprimée"
		}
	}
	return out
}

// docNames : le nom de fichier de chaque document demandé.
func (s *Server) docNames(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	for _, id := range ids {
		if _, done := out[id]; done {
			continue
		}
		j, ok, err := s.Jobs.Get(ctx, id)
		if err == nil && ok {
			out[id] = j.Filename
		} else {
			out[id] = "document supprimé"
		}
	}
	return out
}

// nonEmpty : id seul, ou rien s'il est vide.
func nonEmpty(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}

func noteCards(ns []notes.Note) []templates.NoteCard {
	out := make([]templates.NoteCard, 0, len(ns))
	for _, n := range ns {
		out = append(out, templates.NoteCard{ID: n.ID, Title: n.Title, Archived: n.Archived})
	}
	return out
}
