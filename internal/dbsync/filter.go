package dbsync

import (
	"regexp"
	"slices"
)

// StateCollection : la collection, dans la base locale, où le réplicateur
// garde son jeton de reprise. Jamais répliquée.
const StateCollection = "_jarvis_sync"

// excludedPattern : les collections qui ne partent jamais vers la réplique
// ni dans une sauvegarde — collections du système, état du réplicateur
// (et ses variantes de test), et collections des instances de contrôle
// (essai à blanc du déploiement, relecture visuelle : jobs_deploycheck,
// emails_check, market_check_prices, accounts_check_users…).
const excludedPattern = `^system\.|^_jarvis_sync|(^|_)(deploy|visual)?check(_|\.|$)`

var excluded = regexp.MustCompile(excludedPattern)

// Replicated : vrai si la collection name fait partie des données de
// Jarvis à répliquer et à sauvegarder.
func Replicated(name string) bool {
	return name != "" && !excluded.MatchString(name)
}

// ExcludedPattern : le motif des collections jamais répliquées, pour un
// filtre côté serveur ($match du change stream).
func ExcludedPattern() string { return excludedPattern }

// Online : le filtre des collections tenues à jour sur la réplique —
// celles de Jarvis, moins localOnly (les documents de la bibliothèque :
// trop gros pour Atlas, gardés sur le serveur et dans ses sauvegardes).
func Online(localOnly []string) func(string) bool {
	return func(name string) bool { return Replicated(name) && !slices.Contains(localOnly, name) }
}
