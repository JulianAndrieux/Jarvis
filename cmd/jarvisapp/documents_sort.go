package main

import (
	"fmt"
	"net/http"
	"strings"
)

// handleDocumentsSort confie le tri d'un dossier à l'assistant (ticket
// « Utilise Claude pour trier les documents ») : une conversation s'ouvre
// sur une consigne écrite par Jarvis, par lots de 100 documents. Les
// suppressions de doublons attendront la validation de l'utilisateur.
func (s *Server) handleDocumentsSort(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	path := "/"
	if id := strings.TrimSpace(r.FormValue("folder")); id != "" {
		tree, err := s.Jobs.FolderTree(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		if _, ok := tree.Get(id); !ok {
			http.Error(w, "dossier introuvable", http.StatusNotFound)
			return
		}
		path = tree.Path(id)
	}
	conv, err := s.Assistant.Start(r.Context(), sortQuestion(path))
	if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/assistant/"+conv.ID, http.StatusSeeOther)
}

// sortBatch : documents traités par réponse de l'assistant, au plus.
const sortBatch = 100

// sortQuestion : la consigne de tri d'un dossier. Sa première ligne donne
// le titre de la conversation.
func sortQuestion(path string) string {
	if path == "" || path == "/" {
		return fmt.Sprintf("Tri des documents non rangés\n\n"+
			"Trie les documents non rangés de la bibliothèque (list_documents avec folder « / » et direct_only) : "+
			"crée au besoin des dossiers parlants avec create_folder (peu, par thème puis par année), range chaque document avec file_document, "+
			"puis cherche les doublons avec find_duplicate_documents et supprime-les avec delete_duplicate_document (ils attendront ma validation). "+
			"Traite au plus %d documents dans cette réponse, puis dis combien il en reste ; je te dirai de continuer.", sortBatch)
	}
	return fmt.Sprintf("Tri de %s\n\n"+
		"Trie les documents de %s (list_documents avec folder « %s ») : "+
		"crée au besoin des dossiers parlants avec create_folder (peu, par thème puis par année), range chaque document avec file_document, "+
		"puis cherche les doublons avec find_duplicate_documents et supprime-les avec delete_duplicate_document (ils attendront ma validation). "+
		"Traite au plus %d documents dans cette réponse, puis dis combien il en reste ; je te dirai de continuer.", path, path, path, sortBatch)
}
