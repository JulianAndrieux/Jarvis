package main

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

func (s *Server) changesetRoutes(r chi.Router) {
	r.Get("/changes", s.handleChanges)
	r.Post("/changes/commit", s.handleChangesCommit)
	r.Post("/changes/discard", s.handleChangesDiscardAll)
	r.Post("/changes/{id}/discard", s.handleChangesDiscard)
	r.Post("/changes/{id}/commit", s.handleChangesCommitOne)
}

// changesetOff : le changeset n'existe que si un magasin d'opérations en
// attente est configuré. Sans lui, les écritures sont directes, et cette
// page n'aurait rien à montrer — mieux vaut 404 que laisser croire qu'on
// met des modifications de côté.
func (s *Server) changesetOff(w http.ResponseWriter, r *http.Request) bool {
	if s.Changeset == nil || s.Committer == nil {
		http.NotFound(w, r)
		return true
	}
	return false
}

// pendingOps : mes opérations en attente, tous genres confondus.
func (s *Server) pendingOps(r *http.Request) ([]changes.Op, error) {
	scope := scopeOf(r)
	if s.Changeset == nil || scope.Background() {
		return nil, nil
	}
	return s.Changeset.Pending(r.Context(), scope.Env, scope.User)
}

func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	if s.changesetOff(w, r) {
		return
	}
	s.renderChanges(w, r, nil, -1, 0)
}

func (s *Server) handleChangesCommit(w http.ResponseWriter, r *http.Request) {
	if s.changesetOff(w, r) {
		return
	}
	res, err := s.Committer.Commit(r.Context(), scopeOf(r))
	if err != nil {
		serverError(w, err)
		return
	}
	// Les conflits sont affichés en place, avec les deux valeurs : c'est une
	// décision à prendre, pas une erreur à annoncer.
	s.renderChanges(w, r, conflictMap(res), res.Applied, len(res.Conflicts))
}

func (s *Server) handleChangesDiscardAll(w http.ResponseWriter, r *http.Request) {
	if s.changesetOff(w, r) {
		return
	}
	scope := scopeOf(r)
	if err := s.Changeset.DropAll(r.Context(), scope.Env, scope.User); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/changes", http.StatusSeeOther)
}

func (s *Server) handleChangesDiscard(w http.ResponseWriter, r *http.Request) {
	if s.changesetOff(w, r) {
		return
	}
	// Abandonner une création emporte ce qui la suit sur la même entité.
	scope := scopeOf(r)
	if _, err := changes.Discard(r.Context(), s.Changeset, scope.Env, scope.User, chi.URLParam(r, "id")); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/changes", http.StatusSeeOther)
}

// renderChanges affiche les opérations en attente, en y reportant les
// conflits du commit qui vient d'avoir lieu (committed < 0 : aucun).
func (s *Server) renderChanges(w http.ResponseWriter, r *http.Request, conflicts map[string]changes.Conflict, committed, conflicted int) {
	ops, err := s.pendingOps(r)
	if err != nil {
		serverError(w, err)
		return
	}
	view := templates.ChangesView{Committed: committed, Conflicted: conflicted, AutoCommit: s.AutoCommit}
	// Les dossiers se lisent en chemins (l'arbre tel que je le vois, mes
	// renommages en attente compris).
	tree := s.folderTree(r)
	for _, op := range ops {
		view.Entries = append(view.Entries, pendingEntry(op, tree, conflicts))
	}
	renderPage(w, r, http.StatusOK, templates.ChangesPage(view), "changes")
}

// folderTree : l'arbre des dossiers tel que je le vois, nil s'il est
// illisible ou absent (un libellé neutre plutôt qu'un identifiant brut).
func (s *Server) folderTree(r *http.Request) *webapp.FolderTree {
	if !s.foldersEnabled() {
		return nil
	}
	t, err := s.Jobs.FolderTree(r.Context())
	if err != nil {
		return nil
	}
	return t
}

// pendingEntry : une opération en attente prête à afficher — dans l'onglet
// Changements comme sous une réponse de l'assistant.
func pendingEntry(op changes.Op, tree *webapp.FolderTree, conflicts map[string]changes.Conflict) templates.PendingEntry {
	e := templates.PendingEntry{
		ID:        op.ID,
		Kind:      string(op.Kind),
		Label:     op.Label,
		What:      describeFolderOp(op, tree),
		When:      op.At.Local().Format("02/01 15:04"),
		Href:      entityHref(op),
		Assistant: op.By == changes.ByAssistant,
		Held:      op.Hold,
	}
	if conv := assistantConvOf(op); conv != "" {
		if href := "/assistant/" + conv; localBack(href, "") != "" {
			e.ConvHref = href
		}
	}
	if c, ok := conflicts[op.ID]; ok {
		e.Conflict = c.Reason
		e.Current = shortJSON(c.Current)
	}
	return e
}

// assistantConvOf : la conversation de l'assistant qui a produit
// l'opération ("" : une modification humaine).
func assistantConvOf(op changes.Op) string {
	if op.By != changes.ByAssistant {
		return ""
	}
	conv, _, ok := strings.Cut(op.Ref, "/")
	if !ok {
		return ""
	}
	return conv
}

// conflictMap : les conflits d'un commit, par opération.
func conflictMap(res changes.CommitResult) map[string]changes.Conflict {
	byOp := map[string]changes.Conflict{}
	for _, c := range res.Conflicts {
		byOp[c.Op.ID] = c
	}
	return byOp
}

// handleChangesCommitOne valide une seule opération (et celles qui la
// précèdent sur la même entité, dont elle dépend).
func (s *Server) handleChangesCommitOne(w http.ResponseWriter, r *http.Request) {
	if s.changesetOff(w, r) {
		return
	}
	res, err := s.Committer.CommitOps(r.Context(), scopeOf(r), chi.URLParam(r, "id"))
	if err != nil {
		serverError(w, err)
		return
	}
	s.renderChanges(w, r, conflictMap(res), res.Applied, len(res.Conflicts))
}

// pendingCount : le nombre de modifications en attente, pour le compteur de
// la barre latérale — à part, les actions de l'assistant à valider (held),
// qui n'attendent pas un commit mais une décision. Une erreur laisse les
// compteurs à zéro plutôt que de casser la barre — même principe que ses
// autres sources.
func (s *Server) pendingCount(r *http.Request) (pending, held int) {
	ops, err := s.pendingOps(r)
	if err != nil {
		return 0, 0
	}
	for _, op := range ops {
		if op.Hold {
			held++
		} else {
			pending++
		}
	}
	return pending, held
}
