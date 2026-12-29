package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Projets (ticket « Projets ») : un projet regroupe des dossiers de
// documents, des emails, des notes et des tâches, et donne ses consignes à
// l'assistant. Créer et supprimer un projet sont des actions immédiates ;
// rattacher, détacher et modifier ses textes passent par le journal et le
// changeset (internal/projects).

// projectRecentEmails : les derniers emails affichés sur la fiche.
const projectRecentEmails = 10

func (s *Server) projectRoutes(r chi.Router) {
	r.Get("/projects", s.handleProjects)
	r.Post("/projects", s.handleProjectCreate)
	// Avant /projects/{id} : « for » et « links » ne sont pas des projets.
	r.Get("/projects/for", s.handleProjectsFor)
	r.Post("/projects/links", s.handleProjectAttach)
	r.Get("/projects/{id}", s.handleProject)
	r.Post("/projects/{id}", s.handleProjectSave)
	r.Post("/projects/{id}/links", s.handleProjectAttach)
	r.Post("/projects/{id}/links/remove", s.handleProjectDetach)
	r.Post("/projects/{id}/delete", s.handleProjectDelete)
}

func (s *Server) projectsEnabled(w http.ResponseWriter, r *http.Request) bool {
	if s.Projects == nil {
		http.NotFound(w, r)
		return false
	}
	return true
}

// projectError : la réponse à une erreur d'une action sur un projet.
func projectError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, projects.ErrNotFound), errors.Is(err, errItemNotFound):
		http.NotFound(w, r)
	case errors.Is(err, projects.ErrInvalidKind), errors.Is(err, projects.ErrInvalidName),
		errors.Is(err, projects.ErrTooLong), errors.Is(err, projects.ErrTooManyLinks),
		errors.Is(err, projects.ErrInvalidField):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		serverError(w, err)
	}
}

// formError : un refus à afficher sous le formulaire (saisie rendue).
func formError(err error) bool {
	return errors.Is(err, projects.ErrInvalidName) || errors.Is(err, projects.ErrTooLong)
}

// --- Liste ---

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	if !s.projectsEnabled(w, r) {
		return
	}
	s.renderProjects(w, r, http.StatusOK, templates.ProjectForm{})
}

func (s *Server) renderProjects(w http.ResponseWriter, r *http.Request, status int, form templates.ProjectForm) {
	ctx := r.Context()
	list, err := s.Projects.List(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	v := templates.ProjectsView{Form: form}
	for _, p := range list {
		links, err := s.Projects.Links(ctx, p.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		v.Projects = append(v.Projects, templates.ProjectRow{ID: p.ID, Name: p.Name, Description: p.Description, Counts: linkCounts(links)})
	}
	renderPage(w, r, status, templates.ProjectsPage(v), "projects")
}

// linkCounts : ce qu'un projet regroupe, en une ligne.
func linkCounts(links []projects.Link) string {
	n := map[projects.LinkKind]int{}
	for _, l := range links {
		n[l.Kind]++
	}
	var parts []string
	for _, c := range []struct {
		kind projects.LinkKind
		word string
	}{{projects.KindFolder, "dossier"}, {projects.KindEmail, "email"}, {projects.KindNote, "note"}, {projects.KindTask, "tâche"}} {
		if n[c.kind] > 0 {
			word := c.word
			if n[c.kind] > 1 {
				word += "s"
			}
			parts = append(parts, fmt.Sprintf("%d %s", n[c.kind], word))
		}
	}
	if len(parts) == 0 {
		return "vide"
	}
	return strings.Join(parts, " · ")
}

func (s *Server) handleProjectCreate(w http.ResponseWriter, r *http.Request) {
	if !s.projectsEnabled(w, r) {
		return
	}
	form := templates.ProjectForm{Name: r.FormValue("name"), Description: r.FormValue("description"), Instructions: r.FormValue("instructions")}
	p, err := s.Projects.Create(r.Context(), form.Name, form.Description, form.Instructions)
	if err != nil {
		if formError(err) {
			form.Error = err.Error()
			s.renderProjects(w, r, http.StatusBadRequest, form)
			return
		}
		projectError(w, r, err)
		return
	}
	http.Redirect(w, r, "/projects/"+p.ID, http.StatusSeeOther)
}

// --- Fiche ---

func (s *Server) handleProject(w http.ResponseWriter, r *http.Request) {
	if !s.projectsEnabled(w, r) {
		return
	}
	s.renderProject(w, r, http.StatusOK, nil)
}

// renderProject rend la fiche ; form, s'il est donné, remplace la saisie
// (après un refus).
func (s *Server) renderProject(w http.ResponseWriter, r *http.Request, status int, form *templates.ProjectForm) {
	ctx := r.Context()
	p, ok, err := s.Projects.Get(ctx, chi.URLParam(r, "id"))
	if err != nil {
		serverError(w, err)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	v, err := s.projectView(ctx, p)
	if err != nil {
		serverError(w, err)
		return
	}
	if form != nil {
		v.Form = *form
	}
	renderPage(w, r, status, templates.ProjectPage(v), "project")
}

func (s *Server) projectView(ctx context.Context, p projects.Project) (templates.ProjectView, error) {
	v := templates.ProjectView{
		ID:          p.ID,
		Form:        templates.ProjectForm{Name: p.Name, Description: p.Description, Instructions: p.Instructions},
		Description: p.Description, Instructions: p.Instructions,
		AssistantOn: s.Assistant != nil,
	}
	links, err := s.Projects.Links(ctx, p.ID)
	if err != nil {
		return v, err
	}
	folders := s.projectFolderTree(ctx)
	linkedFolders := map[string]bool{}
	now := time.Now()
	var openTasks []notes.Task
	taskItems := map[string]templates.ProjectItem{}
	var mails []mail.Mail
	var missingMails []templates.ProjectItem
	for _, l := range links {
		item := templates.ProjectItem{Kind: string(l.Kind), Target: l.Target, Label: l.Label}
		switch l.Kind {
		case projects.KindFolder:
			linkedFolders[l.Target] = true
			if folders != nil {
				if _, ok := folders.Get(l.Target); ok {
					item.Label, item.Href = folders.Path(l.Target), "/documents?folder="+l.Target
					v.Folders = append(v.Folders, item)
					continue
				}
			}
			item.Missing = true
			v.Folders = append(v.Folders, item)
		case projects.KindNote:
			n, ok, err := s.noteOf(ctx, l.Target)
			if err != nil {
				return v, err
			}
			if ok {
				item.Label, item.Href = n.Title, "/notes/"+n.ID
			} else {
				item.Missing = true
			}
			v.Notes = append(v.Notes, item)
		case projects.KindTask:
			t, ok, err := s.taskOf(ctx, l.Target)
			if err != nil {
				return v, err
			}
			switch {
			case !ok:
				item.Missing = true
				v.Tasks = append(v.Tasks, item)
			case t.Done:
				v.DoneTasks++
			default:
				item.Label, item.Href = t.Title, todoAnchor
				if t.Due != "" {
					item.Sub = notes.DueLabel(t.Due, now)
				}
				openTasks = append(openTasks, t)
				taskItems[t.ID] = item
			}
		case projects.KindEmail:
			m, ok, err := s.mailOf(ctx, l.Target)
			if err != nil {
				return v, err
			}
			if ok {
				mails = append(mails, m)
			} else {
				item.Missing = true
				missingMails = append(missingMails, item)
			}
		}
	}
	// Tâches ouvertes : dans l'ordre de la todo.
	for _, g := range notes.GroupTasks(openTasks, now) {
		for _, t := range g.Tasks {
			v.Tasks = append(v.Tasks, taskItems[t.ID])
		}
	}
	// Derniers emails : du plus récent au plus ancien.
	sort.SliceStable(mails, func(i, j int) bool { return mails[i].Date.After(mails[j].Date) })
	for i, m := range mails {
		if i >= projectRecentEmails {
			v.MoreEmails = len(mails) - projectRecentEmails
			break
		}
		label := m.Subject
		if strings.TrimSpace(label) == "" {
			label = "(sans objet)"
		}
		from := m.From.Name
		if from == "" {
			from = m.From.Email
		}
		v.Emails = append(v.Emails, templates.ProjectItem{Kind: string(projects.KindEmail), Target: m.ID, Label: label,
			Href: "/emails/" + m.ID, Sub: strings.TrimSpace(from + " · " + m.Date.Local().Format("02/01/2006"))})
	}
	v.Emails = append(v.Emails, missingMails...)
	if folders != nil {
		for _, e := range folders.All() {
			if !linkedFolders[e.Folder.ID] {
				v.FolderOptions = append(v.FolderOptions, templates.ProjectOption{ID: e.Folder.ID, Label: e.Path})
			}
		}
	}
	if s.Assistant != nil {
		convs, err := s.Assistant.List(ctx)
		if err != nil {
			return v, err
		}
		for _, c := range convs {
			if c.ProjectID == p.ID {
				v.Conversations = append(v.Conversations, templates.ProjectItem{Label: c.Title, Href: "/assistant/" + c.ID,
					Sub: c.UpdatedAt.Local().Format("02/01 15:04")})
			}
		}
	}
	return v, nil
}

// projectFolderTree : l'arbre des dossiers de la portée (nil : pas de
// dossiers, ou illisible).
func (s *Server) projectFolderTree(ctx context.Context) *webapp.FolderTree {
	if !s.foldersEnabled() {
		return nil
	}
	t, err := s.Jobs.FolderTree(ctx)
	if err != nil {
		return nil
	}
	return t
}

func (s *Server) handleProjectSave(w http.ResponseWriter, r *http.Request) {
	if !s.projectsEnabled(w, r) {
		return
	}
	id := chi.URLParam(r, "id")
	form := templates.ProjectForm{Name: r.FormValue("name"), Description: r.FormValue("description"), Instructions: r.FormValue("instructions")}
	if _, err := s.Projects.Save(r.Context(), id, form.Name, form.Description, form.Instructions); err != nil {
		if formError(err) {
			form.Error = err.Error()
			s.renderProject(w, r, http.StatusBadRequest, &form)
			return
		}
		projectError(w, r, err)
		return
	}
	http.Redirect(w, r, "/projects/"+id, http.StatusSeeOther)
}

func (s *Server) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	if !s.projectsEnabled(w, r) {
		return
	}
	if err := s.Projects.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		projectError(w, r, err)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// --- Rattachements ---

// errItemNotFound : l'élément à rattacher n'existe pas (ou pas ici).
var errItemNotFound = errors.New("élément introuvable")

// projectIDOf : le projet visé, dans l'adresse ou (bloc d'une fiche) dans
// le formulaire.
func projectIDOf(r *http.Request) string {
	if id := chi.URLParam(r, "id"); id != "" {
		return id
	}
	return r.FormValue("project_id")
}

func (s *Server) handleProjectAttach(w http.ResponseWriter, r *http.Request) {
	if !s.projectsEnabled(w, r) {
		return
	}
	ctx := r.Context()
	id := projectIDOf(r)
	kind := projects.LinkKind(r.FormValue("kind"))
	if !projects.ValidKind(kind) {
		http.Error(w, "genre d'élément inconnu", http.StatusBadRequest)
		return
	}
	if _, ok, err := s.Projects.Get(ctx, id); err != nil {
		serverError(w, err)
		return
	} else if !ok {
		http.NotFound(w, r)
		return
	}
	target := strings.TrimSpace(r.FormValue("target"))
	label, err := s.linkLabel(ctx, kind, target)
	if err != nil {
		projectError(w, r, err)
		return
	}
	if err := s.Projects.Attach(ctx, id, kind, target, label); err != nil && !errors.Is(err, projects.ErrLinkExists) {
		projectError(w, r, err)
		return
	}
	http.Redirect(w, r, localBack(r.FormValue("back"), "/projects/"+id), http.StatusSeeOther)
}

func (s *Server) handleProjectDetach(w http.ResponseWriter, r *http.Request) {
	if !s.projectsEnabled(w, r) {
		return
	}
	id := projectIDOf(r)
	kind := projects.LinkKind(r.FormValue("kind"))
	if !projects.ValidKind(kind) {
		http.Error(w, "genre d'élément inconnu", http.StatusBadRequest)
		return
	}
	if err := s.Projects.Detach(r.Context(), id, kind, strings.TrimSpace(r.FormValue("target"))); err != nil {
		projectError(w, r, err)
		return
	}
	http.Redirect(w, r, localBack(r.FormValue("back"), "/projects/"+id), http.StatusSeeOther)
}

// handleProjectsFor : le bloc « Projets » de la fiche d'un élément — ses
// projets (détachables) et les autres (à rattacher). Sans projets : rien.
func (s *Server) handleProjectsFor(w http.ResponseWriter, r *http.Request) {
	if s.Projects == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	kind := projects.LinkKind(q.Get("kind"))
	if !projects.ValidKind(kind) {
		http.Error(w, "genre d'élément inconnu", http.StatusBadRequest)
		return
	}
	target := q.Get("target")
	in, err := s.Projects.ProjectsOf(ctx, kind, target)
	if err != nil {
		serverError(w, err)
		return
	}
	all, err := s.Projects.List(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	v := templates.ProjectLinksView{Kind: string(kind), Target: target, Back: localBack(q.Get("back"), "")}
	member := map[string]bool{}
	for _, p := range in {
		member[p.ID] = true
		v.In = append(v.In, templates.ProjectOption{ID: p.ID, Label: p.Name})
	}
	for _, p := range all {
		if !member[p.ID] {
			v.Others = append(v.Others, templates.ProjectOption{ID: p.ID, Label: p.Name})
		}
	}
	renderPage(w, r, http.StatusOK, templates.ProjectLinksBlock(v), "projects block")
}

// linkLabel : le libellé de l'élément à rattacher, lu dans son service avec
// la portée de la requête — un élément introuvable (ou d'un autre
// environnement) : errItemNotFound.
func (s *Server) linkLabel(ctx context.Context, kind projects.LinkKind, target string) (string, error) {
	if target == "" {
		return "", errItemNotFound
	}
	switch kind {
	case projects.KindNote:
		n, ok, err := s.noteOf(ctx, target)
		if err != nil || !ok {
			return "", orNotFound(err)
		}
		return n.Title, nil
	case projects.KindTask:
		t, ok, err := s.taskOf(ctx, target)
		if err != nil || !ok {
			return "", orNotFound(err)
		}
		return t.Title, nil
	case projects.KindEmail:
		m, ok, err := s.mailOf(ctx, target)
		if err != nil || !ok {
			return "", orNotFound(err)
		}
		if strings.TrimSpace(m.Subject) != "" {
			return m.Subject, nil
		}
		return m.From.Email, nil
	case projects.KindFolder:
		tree := s.projectFolderTree(ctx)
		if tree == nil {
			return "", errItemNotFound
		}
		if _, ok := tree.Get(target); !ok {
			return "", errItemNotFound
		}
		return tree.Path(target), nil
	}
	return "", projects.ErrInvalidKind
}

func orNotFound(err error) error {
	if err != nil {
		return err
	}
	return errItemNotFound
}

func (s *Server) noteOf(ctx context.Context, id string) (notes.Note, bool, error) {
	if s.Notes == nil {
		return notes.Note{}, false, nil
	}
	return s.Notes.DB(ctx).GetNote(ctx, id)
}

func (s *Server) taskOf(ctx context.Context, id string) (notes.Task, bool, error) {
	if s.Notes == nil {
		return notes.Task{}, false, nil
	}
	return s.Notes.DB(ctx).GetTask(ctx, id)
}

func (s *Server) mailOf(ctx context.Context, id string) (mail.Mail, bool, error) {
	if s.Mail == nil {
		return mail.Mail{}, false, nil
	}
	return s.Mail.DB(ctx).Get(ctx, id)
}
