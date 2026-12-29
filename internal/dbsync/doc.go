// Package dbsync tient Atlas à jour depuis la base MongoDB locale du
// serveur (ticket « MongoDB », jalon 57) : la base locale est celle que
// Jarvis utilise, Atlas en est une réplique, alimentée par les change
// streams de la base locale (Replicator) et remise en accord par une
// convergence complète (Mirror) quand l'historique du flux est perdu. Au
// démarrage, Decide choisit la base (locale, ou Atlas en repli si la base
// locale est injoignable) et ce qu'il faut faire avant de servir.
package dbsync
