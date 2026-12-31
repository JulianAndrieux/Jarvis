package main

import (
	"os"
	"path/filepath"
)

// Audit SEC-05 : sans authentification, n'importe quelle requête qui
// parvient à créer un ticket mènerait, en pilote automatique, à du code
// déployé dans main puis poussé sur GitHub sans qu'un humain le voie. Le
// pilote s'arrête alors au diff, qui attend « Mettre en service ».

const deployHoldNoAuth = "authentification désactivée (~/.jarvis/oauth.json absent) : aucun ticket n'est mis en service ni poussé vers GitHub sans ta validation"

// deployWithoutAuthFile : sa présence lève la retenue sans authentification.
// Un choix explicite de l'utilisateur (31/12/2026), provisoire : le défaut
// reste la retenue. Un fichier plutôt qu'une option : l'unité systemd ne se
// modifie qu'en administrateur. Lu au démarrage ; l'effacer rétablit la
// retenue au redémarrage suivant.
const deployWithoutAuthFile = "deploiement-sans-connexion"

const deployWaivedLine = "ATTENTION — authentification désactivée, et retenue des déploiements levée par ~/.jarvis/" + deployWithoutAuthFile + " : les tickets sont mis en service et poussés sans validation"

// deployWaived : l'utilisateur a levé la retenue (fichier présent dans dir).
// Au moindre doute, non.
func deployWaived(dir string) bool {
	if dir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, deployWithoutAuthFile))
	return err == nil && st.Mode().IsRegular()
}

// deployHold : la raison de retenir les déploiements ("" : aucune).
func deployHold(hasAuth, waived bool) string {
	if hasAuth || waived {
		return ""
	}
	return deployHoldNoAuth
}

// autopilotStartupLine : ce que le journal de démarrage dit du pilote
// automatique ("" : rien à dire).
func autopilotStartupLine(autopilot, autoPush bool, hold string) string {
	switch {
	case hold != "" && (autopilot || autoPush):
		return "ATTENTION — " + hold + " ; un diff prêt attend « Mettre en service » sur la page du ticket"
	case hold == "" && autopilot:
		line := "pilote automatique des tickets activé (déploiement si vérification et relecture réussies"
		if autoPush {
			line += ", puis envoi vers GitHub"
		}
		return line + ")"
	}
	return ""
}
