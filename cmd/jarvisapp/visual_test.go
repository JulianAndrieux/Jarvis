package main

import (
	"slices"
	"strings"
	"testing"
)

// Jalon 38 : une version lancée pour une capture est isolée — port libre,
// collections jetables, ni modèles, ni dossier surveillé, ni copie locale,
// ni développement ni déploiement de tickets.
func TestVisualArgs_Isolated(t *testing.T) {
	current := []string{"--addr", "127.0.0.1:8090", "--mongo-collection", "jobs", "--tickets-collection", "tickets",
		"--models-file", "/home/x/.jarvis/models.json", "--watch-dir", "/home/x/Inbox", "--out-dir", "/data",
		"--mail-config", "/home/x/.jarvis/mail.json", "--mail-collection", "emails",
		"--notes-collection", "notes", "--tasks-collection", "tasks", "--calendar-config", "/home/x/.jarvis/calendar.json"}
	got := strings.Join(visualArgs(current, testTarget, "jobs", "tickets"), " ")
	for _, want := range []string{"127.0.0.1:9999", "--calendar-config=", "jobs_visualcheck", "tickets_visualcheck", "--models-file=", "--watch-dir=", "--out-dir=", "--agent-dev=false", "--deploy=false", "--mail-config=", "--mail-collection=emails_check", "--ticket-pickup=0", "--ticket-auto-retry=0", "--ticket-auto-push=false", "--audit-tickets=false", "--security-audit=false", "--security-audit-state=", "--notes-collection=notes_check", "--tasks-collection=tasks_check", "--markets-collection=market_watches_check", "--collect=false", "--market-data-prefix=market_check_", "--assistant=false", "--assistant-collection=assistant_check", "--assistant-schedules=false", "--assistant-schedules-collection=assistant_schedules_check", "--assistant-settings-collection=assistant_settings_check", "--assistant-preferences-collection=assistant_preferences_check", "--folders-collection=folders_check", "--projects-collection=projects_check", "--project-links-collection=project_links_check", "--notifications=false", "--notifications-collection=notifications_check", "--notification-settings-collection=notification_settings_check"} {
		if !strings.Contains(got, want) {
			t.Errorf("args lack %q: %s", want, got)
		}
	}
	for _, unwanted := range []string{"8090", "models.json", "Inbox", "/data", "mail.json", "calendar.json", "--mail-collection emails", "--notes-collection notes", "--tasks-collection tasks"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("args keep %q: %s", unwanted, got)
		}
	}
}

// Ticket « Version iPhone » : une instance de contrôle n'est jamais
// exposée par l'adresse publique (elle journaliserait une adresse qui ne
// la sert pas, et l'option exige l'authentification, vidée ici).
func TestCheckArgs_NeverPublic(t *testing.T) {
	current := []string{"--addr", "127.0.0.1:8090", "--public-url", "https://jarvis.tail1234.ts.net"}
	for name, got := range map[string][]string{
		"visual": visualArgs(current, testTarget, "jobs", "tickets"),
		"smoke":  smokeArgs(current, testTarget, "jobs", "tickets"),
	} {
		joined := strings.Join(got, " ")
		if !strings.Contains(joined, "--public-url=") || strings.Contains(joined, "ts.net") {
			t.Errorf("%s : l'adresse publique doit être vidée : %s", name, joined)
		}
	}
}

// L'essai à blanc d'un déploiement : même isolement (jamais la boîte mail,
// ni les modèles, ni les vraies collections). Le tableau de bord (ticket
// "Revoir ordre des sections") lit désormais notes et tâches : elles sont
// isolées comme le reste.
func TestSmokeArgs_Isolated(t *testing.T) {
	current := []string{"--addr", "127.0.0.1:8090", "--mongo-collection", "jobs", "--tickets-collection", "tickets",
		"--models-file", "/home/x/.jarvis/models.json", "--mail-config", "/home/x/.jarvis/mail.json", "--mail-collection", "emails",
		"--notes-collection", "notes", "--tasks-collection", "tasks", "--calendar-config", "/home/x/.jarvis/calendar.json"}
	got := strings.Join(smokeArgs(current, testTarget, "jobs", "tickets"), " ")
	for _, want := range []string{"127.0.0.1:9999", "--calendar-config=", "jobs_deploycheck", "tickets_deploycheck", "--models-file=", "--mail-config=", "--mail-collection=emails_check", "--watch-dir=", "--ticket-pickup=0", "--ticket-auto-retry=0", "--ticket-auto-push=false", "--audit-tickets=false", "--security-audit=false", "--security-audit-state=", "--notes-collection=notes_check", "--tasks-collection=tasks_check", "--markets-collection=market_watches_check", "--collect=false", "--market-data-prefix=market_check_", "--assistant=false", "--assistant-collection=assistant_check", "--assistant-schedules=false", "--assistant-schedules-collection=assistant_schedules_check", "--assistant-settings-collection=assistant_settings_check", "--assistant-preferences-collection=assistant_preferences_check", "--folders-collection=folders_check", "--projects-collection=projects_check", "--project-links-collection=project_links_check", "--notifications=false", "--notifications-collection=notifications_check", "--notification-settings-collection=notification_settings_check"} {
		if !strings.Contains(got, want) {
			t.Errorf("args lack %q: %s", want, got)
		}
	}
	for _, unwanted := range []string{"8090", "models.json", "mail.json", "calendar.json", "--mail-collection emails", "--notes-collection notes", "--tasks-collection tasks"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("args keep %q: %s", unwanted, got)
		}
	}
}

// Une instance de contrôle (essai à blanc du déploiement, capture) ne doit
// toucher à rien de réel : ni la boîte mail, ni le journal, ni les
// changesets, ni les comptes — et surtout, elle ne doit pas exiger de
// connexion, sinon toutes ses pages répondraient une redirection vers
// /login et aucun déploiement ne passerait jamais.
func TestCheckIsolation_NeTouchePasAuReel(t *testing.T) {
	for name, argsOf := range map[string]func([]string, checkTarget, string, string) []string{
		"essai à blanc":      smokeArgs,
		"relecture visuelle": visualArgs,
	} {
		t.Run(name, func(t *testing.T) {
			got := argsOf([]string{
				"--mongo-collection", "jobs",
				"--auth-config", "/Users/julian/.jarvis/oauth.json",
				"--changes-collection", "changes",
				"--changeset-collection", "changeset",
				"--accounts-prefix", "accounts_",
				"--mail-config", "/Users/julian/.jarvis/mail.json",
				"--calendar-config", "/Users/julian/.jarvis/calendar.json",
				"--availability-file", "/Users/julian/.jarvis/availability.json",
			}, testTarget, "jobs", "tickets")
			joined := strings.Join(got, " ")
			for _, forbidden := range []string{
				"/Users/julian/.jarvis/availability.json",
				"/Users/julian/.jarvis/oauth.json",
				"/Users/julian/.jarvis/mail.json",
				"/Users/julian/.jarvis/calendar.json",
			} {
				if strings.Contains(joined, forbidden) {
					t.Errorf("les options contiennent encore %q :\n%s", forbidden, joined)
				}
			}
			for _, want := range []string{
				"--auth-config=", // vidé : pas de connexion exigée
				"changes_check",
				"changeset_check",
				"accounts_check_",
				"emails_check",
				"--calendar-config=",   // vidé : aucun agenda téléchargé
				"--availability-file=", // vidé : la disponibilité réelle n'est pas faussée
			} {
				if !strings.Contains(joined, want) {
					t.Errorf("les options doivent contenir %q :\n%s", want, joined)
				}
			}
			// Et les collections réelles ne doivent pas être visées.
			if strings.Contains(joined, "--changes-collection=changes ") || strings.HasSuffix(joined, "--changes-collection=changes") {
				t.Errorf("le journal réel est visé :\n%s", joined)
			}
		})
	}
}

// Sécu relecture-visuelle-env-hote-code-non-rel : les collections *_check
// ne cloisonnent rien (le code du ticket peut les ignorer). Une instance
// de contrôle ne reçoit que l'URI de sa base jetable : jamais celle
// d'Atlas ni celle de la base locale, même passées en option ; elle
// écoute sur le socket de son site et annonce l'adresse du relais.
func TestCheckIsolation_ScratchDatabaseOnly(t *testing.T) {
	current := []string{"--mongo-uri", "mongodb+srv://u:s3cr3t@atlas/", "--mongo-local-uri=mongodb://127.0.0.1:27017/?replicaSet=rs0", "--addr", "127.0.0.1:8090"}
	for name, argsOf := range map[string]func([]string, checkTarget, string, string) []string{
		"essai à blanc":      smokeArgs,
		"relecture visuelle": visualArgs,
	} {
		got := argsOf(current, testTarget, "jobs", "tickets")
		joined := strings.Join(got, " ")
		for _, bad := range []string{"s3cr3t", "27017", "replicaSet", "8090"} {
			if strings.Contains(joined, bad) {
				t.Errorf("%s : %q transmis : %s", name, bad, joined)
			}
		}
		for _, want := range []string{"--mongo-uri=" + testTarget.MongoURI, "--mongo-local-uri=", "--listen-socket=" + testTarget.Socket, "--addr=" + testTarget.Addr} {
			if !slices.Contains(got, want) {
				t.Errorf("%s : %q absent : %s", name, want, joined)
			}
		}
	}
}
