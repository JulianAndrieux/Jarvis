package claudecode

import "strings"

// envKeys : variables gardées telles quelles pour le CLI (SEC-03).
var envKeys = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "TZ": true, "TMPDIR": true, "TERM": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "no_proxy": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
}

// envPrefixes : familles gardées (authentification et réglages du CLI,
// locale, dossiers XDG).
var envPrefixes = []string{"ANTHROPIC_", "CLAUDE_", "LC_", "XDG_"}

// goKeys : chemins Go gardés pour une session de développement.
var goKeys = map[string]bool{"GOPATH": true, "GOCACHE": true, "GOMODCACHE": true, "GOROOT": true}

// devGoEnv : imposé à une session de développement (comme le Checker de
// workspace) : aucun téléchargement de module ni de chaîne d'outils.
var devGoEnv = []string{"GOPROXY=off", "GOFLAGS=-mod=readonly", "GOTOOLCHAIN=local"}

// sessionEnv : l'environnement d'une session de Claude Code, tiré de
// environ sur liste blanche ; dev ajoute les chemins Go et devGoEnv. Toute
// autre variable (MONGO_*, secrets, GOPROXY d'origine…) est retirée.
func sessionEnv(environ []string, dev bool) []string {
	var env []string
	seen := map[string]bool{}
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" || seen[k] {
			continue
		}
		keep := envKeys[k] || (dev && goKeys[k])
		for _, p := range envPrefixes {
			if strings.HasPrefix(k, p) {
				keep = true
			}
		}
		if keep {
			seen[k] = true
			env = append(env, kv)
		}
	}
	if dev {
		env = append(env, devGoEnv...)
	}
	return env
}
