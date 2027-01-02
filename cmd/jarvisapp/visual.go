package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/deploy"
)

// Relecture visuelle (jalon 38) : la version du ticket et la version en
// service sont lancées côte à côte, isolées, le temps des captures.

// visualArgs : les options d'une version lancée pour une capture — celles
// du processus courant, mais le site de contrôle (socket, relais, base
// jetable), collections jetables, et rien qui agisse (modèles, dossier
// surveillé, copie locale, tickets).
func visualArgs(current []string, site checkTarget, jobsCollection, ticketsCollection string) []string {
	return deploy.OverrideFlags(current, withCheckIsolation(site, map[string]string{
		"mongo-collection":   jobsCollection + "_visualcheck",
		"tickets-collection": ticketsCollection + "_visualcheck",
		"models-file":        "",
		"watch-dir":          "",
		"out-dir":            "",
		"agent-dev":          "false",
		"deploy":             "false",
		"deploy-marker":      filepath.Join(os.TempDir(), "jarvis-visualcheck.json"),
		"ticket-pickup":      "0",
		"ticket-auto-retry":  "0",
	}))
}

// withCheckIsolation : une instance de contrôle (essai à blanc du
// déploiement, capture pour la relecture visuelle) ne doit toucher à rien
// de réel. Elle ne relève jamais la boîte mail et ne lit ni ne trie les
// vrais emails (jalon 39) ; elle ne lit ni les vraies notes ni les vraies
// tâches (le tableau de bord, première page visitée, les lit) ; elle
// n'écrit ni dans le journal des modifications ni dans les changesets, et
// surtout elle **n'a pas d'authentification** (jalon 51).
//
// Ce dernier point n'est pas un détail : avec l'authentification
// configurée, une instance de contrôle renverrait chacune de ses pages
// vers /login, et l'essai à blanc du déploiement échouerait
// systématiquement — plus aucun ticket ne pourrait être déployé.
//
// Surtout, elle n'a que la base jetable de son site (Sécu
// relecture-visuelle-env-hote-code-non-rel) : --mongo-uri la désigne,
// --mongo-local-uri est vidé (Atlas seul, qui est alors la base jetable ;
// MONGO_LOCAL_URI n'est pas dans son environnement), et elle écoute sur le
// socket du site, --addr annonçant le relais de l'hôte. Les collections
// *_check ne suffisent pas : le code du ticket peut ignorer ses options.
func withCheckIsolation(site checkTarget, overrides map[string]string) map[string]string {
	overrides["addr"] = site.Addr
	overrides["listen-socket"] = site.Socket
	overrides["mongo-uri"] = site.MongoURI
	overrides["mongo-local-uri"] = ""
	// Jamais de push vers GitHub depuis une instance de contrôle.
	overrides["ticket-auto-push"] = "false"
	// Bac à sable (SEC-17) : l'instance de contrôle y tourne déjà ; elle
	// n'en ouvre pas un second (sonde imbriquée).
	overrides["sandbox"] = "off"
	// Ni création ni lancement des tickets de l'audit (ticket « Sécurité et
	// qualité »).
	overrides["audit-tickets"] = "false"
	// Ni audit par l'agent sécurité (il lancerait Claude et créerait des
	// tickets), ni écriture de son état.
	overrides["security-audit"] = "false"
	overrides["security-audit-state"] = ""
	overrides["mail-config"] = ""
	// Réseau : éteint (features-file vide), sans clé et aucun état écrit.
	overrides["tailscale-api"] = ""
	overrides["network-state"] = ""
	// Agendas (ticket « Agenda ») : jamais téléchargés depuis une instance
	// de contrôle.
	overrides["calendar-config"] = ""
	// Supervision (ticket « Page admin ») : une instance de contrôle n'écrit
	// pas le journal de disponibilité (elle y ajouterait des sessions).
	overrides["availability-file"] = ""
	// Fonctionnalités optionnelles : ni lues ni écrites, toutes éteintes.
	overrides["features-file"] = ""
	overrides["mail-collection"] = "emails_check"
	overrides["mail-files-collection"] = "email_files_check"
	overrides["notes-collection"] = "notes_check"
	overrides["tasks-collection"] = "tasks_check"
	// Marchés (jalon 53) : la lecture de Polymarket reste active (publique,
	// sans compte, utile pour juger la page), la liste de suivi non.
	overrides["markets-collection"] = "market_watches_check"
	// Collecte (jalon 54) : jamais depuis une instance de contrôle — elle
	// interrogerait GDELT et les flux, et écrirait dans les vraies données.
	overrides["collect"] = "false"
	overrides["market-data-prefix"] = "market_check_"
	// Assistant (jalon 55) : jamais depuis une instance de contrôle — il
	// lancerait Claude et agirait sur des données.
	overrides["assistant"] = "false"
	overrides["assistant-collection"] = "assistant_check"
	// Consignes planifiées : jamais exécutées depuis une instance de
	// contrôle (elles lanceraient Claude à leur heure), même si un futur
	// câblage démarrait le planificateur hors de l'assistant.
	overrides["assistant-schedules"] = "false"
	overrides["assistant-schedules-collection"] = "assistant_schedules_check"
	// Réglages de l'assistant (validation des actions) : une instance de
	// contrôle ne lit ni n'écrit ceux des vrais users.
	overrides["assistant-settings-collection"] = "assistant_settings_check"
	// Préférences de l'assistant : une instance de contrôle ne lit ni
	// n'écrit celles des vrais users.
	overrides["assistant-preferences-collection"] = "assistant_preferences_check"
	// Dossiers de la bibliothèque : une instance de contrôle n'en crée ni
	// n'en renomme aucun de réel.
	overrides["folders-collection"] = "folders_check"
	// Projets : une instance de contrôle ne lit ni n'écrit les vrais.
	overrides["projects-collection"] = "projects_check"
	overrides["project-links-collection"] = "project_links_check"
	// Notifications : une instance de contrôle n'en publie ni n'en lit
	// aucune de réelle.
	overrides["notifications"] = "false"
	overrides["notifications-collection"] = "notifications_check"
	overrides["notification-settings-collection"] = "notification_settings_check"
	overrides["auth-config"] = ""
	// Adresse publique (ticket « Version iPhone ») : une instance de
	// contrôle n'est jamais exposée — et l'option exige l'authentification,
	// vidée juste au-dessus : la garder ferait refuser le démarrage.
	overrides["public-url"] = ""
	overrides["accounts-prefix"] = "accounts_check_"
	overrides["changes-collection"] = "changes_check"
	overrides["changeset-collection"] = "changeset_check"
	// Base (jalon 57) : une instance de contrôle utilise la base jetable de
	// son site ; elle ne réplique jamais, ne sauvegarde jamais, n'envoie
	// rien et ne touche pas au vrai marqueur de repli.
	overrides["db-sync"] = "false"
	overrides["backup"] = "false"
	overrides["backup-upload-cmd"] = ""
	overrides["db-fallback-marker"] = filepath.Join(os.TempDir(), "jarvis-check-db-fallback.json")
	return overrides
}

// launchIsolated démarre binary pour des captures et attend qu'il réponde.
// Avec un bac à sable (SEC-17), la version est enfermée sans réseau
// (isolatedCommand) ; dans tous les cas, elle n'a que son site de contrôle
// (base jetable, environnement sans secret) et se joint par le relais.
func launchIsolated(jobsCollection, ticketsCollection string, sb sandboxSetup) func(ctx context.Context, binary string) (string, func(), error) {
	return func(ctx context.Context, binary string) (string, func(), error) {
		if sb.SB == nil {
			slog.Warn("jarvisapp: relecture visuelle sans bac à sable : réseau partagé avec l'hôte")
		}
		site, err := startCheckSite(ctx, sb.Mongod)
		if err != nil {
			return "", nil, err
		}
		cmd, err := isolatedCommand(sb, binary, visualArgs(os.Args[1:], site.target(), jobsCollection, ticketsCollection), site.Dir)
		if err != nil {
			site.Stop()
			return "", nil, err
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			site.Stop()
			return "", nil, err
		}
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		stop := func() {
			syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				<-done
			}
			site.Stop()
		}
		base := "http://" + site.Addr
		deadline := time.Now().Add(90 * time.Second)
		for {
			if resp, err := http.Get(base + "/"); err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return base, stop, nil
				}
			}
			select {
			case <-done:
				stop()
				return "", nil, fmt.Errorf("la version %s s'est arrêtée au démarrage", filepath.Base(binary))
			default:
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				stop()
				return "", nil, fmt.Errorf("la version %s ne répond pas", filepath.Base(binary))
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
}
