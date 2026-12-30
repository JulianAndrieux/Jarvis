package dbsync

import "testing"

// Les collections des instances de contrôle (essai à blanc, relecture
// visuelle : cf. withCheckIsolation, deploy.go, visual.go) et les
// collections internes ne partent jamais vers la réplique.
func TestReplicated(t *testing.T) {
	for _, name := range []string{
		"jobs", "jobs_files.chunks", "jobs_files.files", "emails", "email_files", "market_prices",
		"accounts_users", "tickets", "folders", "jobs_test", "notes", "tasks", "changeset",
		"assistant_conversations", "market_watches", "checklists", "paychecks",
		"notifications", "notification_settings",
	} {
		if !Replicated(name) {
			t.Errorf("Replicated(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"system.views", "system.profile", "_jarvis_sync", "_jarvis_sync_test",
		"jobs_deploycheck", "jobs_deploycheck_files.files", "tickets_deploycheck",
		"jobs_visualcheck", "jobs_visualcheck_files.chunks", "tickets_visualcheck",
		"emails_check", "email_files_check", "notes_check", "tasks_check",
		"market_watches_check", "market_check_prices", "market_check_news",
		"accounts_check_users", "changes_check", "changeset_check", "folders_check", "assistant_check",
		"notifications_check", "notification_settings_check",
	} {
		if Replicated(name) {
			t.Errorf("Replicated(%q) = true, want false", name)
		}
	}
}

// Les documents restent sur le serveur ; le reste part vers la réplique.
func TestOnline_KeepsLocalOnlyCollectionsHome(t *testing.T) {
	online := Online([]string{"jobs", "jobs_files.files", "jobs_files.chunks"})
	for name, want := range map[string]bool{"jobs": false, "jobs_files.chunks": false, "emails": true, "folders": true, "jobs_test": true, "emails_check": false} {
		if online(name) != want {
			t.Errorf("Online(%q) = %v, want %v", name, !want, want)
		}
	}
	if !Online(nil)("jobs") {
		t.Error("no local-only collection: jobs must be replicated")
	}
}
