package tickets

import (
	"context"
	"errors"
	"path"
)

// Fichiers de module Go : les modifier fait entrer (ou sortir) une
// dépendance. Audit SEC-04 : aucune dépendance n'entre dans main sans
// regard humain (« éviter les dépendances qu'on ne pourrait pas remplacer
// en une journée »), même en pilote automatique.
var moduleFileNames = map[string]bool{"go.mod": true, "go.sum": true, "go.work": true, "go.work.sum": true}

// ErrModuleChangeNeedsApproval : le déployeur refuse une branche qui
// modifie un fichier de module sans validation explicite de l'utilisateur.
var ErrModuleChangeNeedsApproval = errors.New("modification des dépendances (go.mod/go.sum) : jamais mise en service sans ta validation — audit SEC-04")

// ModulePaths : les fichiers de module d'une liste de chemins, à
// n'importe quel niveau de l'arborescence, sans doublon, dans l'ordre
// reçu. C'est le contrôle qui décide (develop et Deployer), appliqué à
// Workspace.ChangedPaths : une liste au format stable, pas le texte d'un
// diff dont les préfixes dépendent de la configuration git (ticket « Sécu
// sec04-detection-go-mod-prefixes-git »).
func ModulePaths(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if moduleFileNames[path.Base(p)] && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// ModuleFiles : les fichiers de module modifiés par un diff git enregistré
// (t.Diff, produit avec les préfixes a/ b/ forcés). Seuls les en-têtes
// « diff --git » comptent : un « go.mod » écrit dans le contenu d'un
// fichier n'est pas une modification. Ne sert plus au contrôle qui
// décide de la mise en service : voir ModulePaths.
func ModuleFiles(diff string) []string {
	return ModulePaths(ChangedFiles(diff))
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
