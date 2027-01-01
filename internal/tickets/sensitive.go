package tickets

import (
	"path"
	"strings"
)

// diffHeaderPath : le chemin (côté b/) d'un en-tête « diff --git a/x b/y »
// ; ok faux pour toute autre ligne.
func diffHeaderPath(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "diff --git a/")
	if !ok {
		return "", false
	}
	p := rest
	if i := strings.LastIndex(rest, " b/"); i >= 0 {
		p = rest[i+len(" b/"):]
		if p == "" {
			p = rest[:i]
		}
	}
	return p, true
}

// ChangedFiles : les fichiers touchés par un diff git, sans doublon, dans
// l'ordre d'apparition. Seuls les en-têtes « diff --git » comptent.
func ChangedFiles(diff string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(diff, "\n") {
		p, ok := diffHeaderPath(line)
		if !ok || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// Fichiers sensibles (ticket « Sécu validation-deploiement-sans-diff-visible ») :
// ceux qu'un humain doit relire en priorité avant « Mettre en service ».
// Les dossiers finissent par « / » : internal/deployer n'est pas
// internal/deploy.
var sensitiveDirs = []string{
	"scripts/",             // ce qui installe et déploie
	"internal/deploy/",     // ce qui met en service
	"internal/webguard/",   // ce qui garde l'accès web
	"internal/claudecode/", // ce qui parle à Claude et borne ses outils
	"internal/safecmd/",    // ce qui isole les sous-processus
	"internal/sandbox/",    // ce qui isole le code non fiable
}

var sensitiveExact = map[string]bool{
	"Makefile":              true, // ce que lancent build et tests
	"cmd/jarvisapp/main.go": true, // le démarrage et son câblage
}

// IsSensitivePath : le chemin est un fichier de module, ou un fichier qui
// déploie, garde le web, parle à Claude ou isole des processus.
func IsSensitivePath(p string) bool {
	if moduleFileNames[path.Base(p)] || sensitiveExact[p] {
		return true
	}
	for _, dir := range sensitiveDirs {
		if strings.HasPrefix(p, dir) {
			return true
		}
	}
	return false
}

// SensitiveFiles : les fichiers sensibles touchés par un diff, dans l'ordre.
func SensitiveFiles(diff string) []string {
	var out []string
	for _, p := range ChangedFiles(diff) {
		if IsSensitivePath(p) {
			out = append(out, p)
		}
	}
	return out
}
