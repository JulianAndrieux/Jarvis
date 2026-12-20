package main

import (
	"net/http"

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
	byOp := map[string]changes.Conflict{}
	for _, c := range res.Conflicts {
		byOp[c.Op.ID] = c
	}
	s.renderChanges(w, r, byOp, res.Applied, len(res.Conflicts))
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
	scope := scopeOf(r)
	if err := s.Changeset.Drop(r.Context(), scope.Env, scope.User, chi.URLParam(r, "id")); err != nil {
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
	// renommages en attente compris) ; sans arbre lisible, un libellé
	// neutre plutôt qu'un identifiant brut.
	var tree *webapp.FolderTree
	if s.foldersEnabled() {
		if t, err := s.Jobs.FolderTree(r.Context()); err == nil {
			tree = t
		}
	}
	for _, op := range ops {
		e := templates.PendingEntry{
			ID:    op.ID,
			Kind:  string(op.Kind),
			Label: op.Label,
			What:  describeFolderOp(op, tree),
			When:  op.At.Local().Format("02/01 15:04"),
			Href:  entityHref(op),
		}
		if c, ok := conflicts[op.ID]; ok {
			e.Conflict = c.Reason
			e.Current = shortJSON(c.Current)
		}
		view.Entries = append(view.Entries, e)
	}
	renderPage(w, r, http.StatusOK, templates.ChangesPage(view), "changes")
}

// pendingCount : le nombre de modifications en attente, pour le compteur de
// la barre latérale. Une erreur laisse le compteur à zéro plutôt que de
// casser la barre — même principe que ses autres sources.
func (s *Server) pendingCount(r *http.Request) int {
	ops, err := s.pendingOps(r)
	if err != nil {
		return 0
	}
	return len(ops)
}
