package templates

import "testing"

func TestIsMobileMoreActive(t *testing.T) {
	for _, a := range []string{"markets", "tickets", "upload", "changes", "activity"} {
		if !isMobileMoreActive(a) {
			t.Errorf("%s : hors de la barre du bas, « Plus » doit être actif", a)
		}
	}
	// Notes remplace Tâches dans la barre du bas (ticket « Enlever tâches
	// et simplifier notes ») : les tâches sont en tête de la page des notes.
	for _, a := range []string{"dashboard", "assistant", "notes", "emails", "documents"} {
		if isMobileMoreActive(a) {
			t.Errorf("%s a son propre onglet : « Plus » ne doit pas être actif", a)
		}
	}
}
