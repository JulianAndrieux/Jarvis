package templates

import "testing"

func TestIsMobileMoreActive(t *testing.T) {
	for _, a := range []string{"notes", "markets", "tickets", "upload", "changes", "activity"} {
		if !isMobileMoreActive(a) {
			t.Errorf("%s : hors de la barre du bas, « Plus » doit être actif", a)
		}
	}
	for _, a := range []string{"dashboard", "assistant", "tasks", "emails", "documents"} {
		if isMobileMoreActive(a) {
			t.Errorf("%s a son propre onglet : « Plus » ne doit pas être actif", a)
		}
	}
}
