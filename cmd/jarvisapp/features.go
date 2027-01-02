package main

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/features"
)

// Page Fonctionnalités de l'Admin : les options d'activation (règle forte
// de CLAUDE.md), allumées ou éteintes sans redémarrage. Réservée au
// propriétaire comme tout /admin (requiresOwner).

func (s *Server) featureRoutes(r chi.Router) {
	r.Get("/admin/features", s.handleFeatures)
	r.Post("/admin/features/{id}", s.handleFeatureSet)
}

func (s *Server) handleFeatures(w http.ResponseWriter, r *http.Request) {
	host, err := os.Hostname()
	if err != nil {
		host = "machine inconnue"
	}
	renderAgentPage(w, r, http.StatusOK, templates.FeaturesPage(host, s.Features.List()), "fonctionnalités")
}

// handleFeatureSet reçoit l'état voulu, jamais une bascule : un double clic
// ou une page périmée ne peut pas faire l'inverse de ce qui est affiché.
func (s *Server) handleFeatureSet(w http.ResponseWriter, r *http.Request) {
	id, want := chi.URLParam(r, "id"), r.FormValue("on")
	if want != "true" && want != "false" {
		http.Error(w, "état attendu : on=true ou on=false", http.StatusBadRequest)
		return
	}
	if err := s.Features.Set(id, want == "true"); errors.Is(err, features.ErrUnknown) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		slog.ErrorContext(r.Context(), "jarvisapp: fonctionnalité non enregistrée", "feature", id, "err", err)
		http.Error(w, "Réglage non enregistré, rien n'a changé.", http.StatusInternalServerError)
		return
	}
	slog.InfoContext(r.Context(), "jarvisapp: fonctionnalité réglée", "feature", id, "on", want)
	http.Redirect(w, r, "/admin/features", http.StatusSeeOther)
}

// openFeatures ne fait jamais échouer le démarrage : fichier illisible =
// tout éteint.
func openFeatures(path string) *features.Service {
	s, err := features.Open(path, features.Declared())
	if err != nil {
		slog.Error("jarvisapp: toutes les fonctionnalités optionnelles sont éteintes", "err", err)
	}
	return s
}

// defaultFeaturesFile : ~/.jarvis/features.json ("" si le dossier personnel
// est inconnu : réglages en mémoire).
func defaultFeaturesFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "features.json")
}
