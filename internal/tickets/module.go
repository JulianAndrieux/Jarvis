package tickets

import (
	"context"
	"errors"
	"path"
	"strings"
)

// Fichiers de module Go : les modifier fait entrer (ou sortir) une
// dépendance. Audit SEC-04 : aucune dépendance n'entre dans main sans
// regard humain (« éviter les dépendances qu'on ne pourrait pas remplacer
// en une journée »), même en pilote automatique.
var moduleFileNames = map[string]bool{"go.mod": true, "go.sum": true, "go.work": true, "go.work.sum": true}

// ErrModuleChangeNeedsApproval : le déployeur refuse une branche qui
// modifie un fichier de module sans validation explicite de l'utilisateur.
var ErrModuleChangeNeedsApproval = errors.New("modification des dépendances (go.mod/go.sum) : jamais mise en service sans ta validation — audit SEC-04")

// ModuleFiles : les fichiers de module modifiés par un diff git, à
// n'importe quel niveau de l'arborescence, sans doublon, dans l'ordre
// d'apparition. Seuls les en-têtes « diff --git » comptent : un
// « go.mod » écrit dans le contenu d'un fichier n'est pas une modification.
func ModuleFiles(diff string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(diff, "\n") {
		rest, ok := strings.CutPrefix(line, "diff --git a/")
		if !ok {
			continue
		}
		p := rest
		if i := strings.LastIndex(rest, " b/"); i >= 0 {
			p = rest[i+len(" b/"):]
			if p == "" {
				p = rest[:i]
			}
		}
		if moduleFileNames[path.Base(p)] && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

type moduleApprovalKey struct{}

// WithModuleChangesApproved : le déploiement porte la validation explicite
// de l'utilisateur — posée par son seul clic, jamais par le pilote
// automatique.
func WithModuleChangesApproved(ctx context.Context) context.Context {
	return context.WithValue(ctx, moduleApprovalKey{}, true)
}

// ModuleChangesApproved : le contexte porte la validation de l'utilisateur.
func ModuleChangesApproved(ctx context.Context) bool {
	v, _ := ctx.Value(moduleApprovalKey{}).(bool)
	return v
}
