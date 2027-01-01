package tickets

import (
	"errors"
	"slices"
	"strings"
)

// ErrSymlinkRefused : le diff ajoute ou modifie un lien symbolique
// versionné. go build compile un lien vers un fichier comme un source
// ordinaire, et sa cible n'est pas dans le commit relu : aucun clic ne lève
// ce refus (ticket « Sécu deploy-export-lien-symbolique-hors-commi »).
var ErrSymlinkRefused = errors.New("lien symbolique versionné : jamais mis en service, même validé — remplace-le par un vrai fichier (ticket « Sécu deploy-export-lien-symbolique-hors-commi »)")

// isSymlinkSection : la section de diff git (en-tête « diff --git »
// compris) crée un lien ou laisse un lien après modification. Seul
// l'en-tête étendu est lu, jusqu'à « --- », « +++ », « @@ » ou « Binary
// files » : une ligne de contenu ne compte jamais. Une suppression de lien
// (deleted file mode 120000) n'en est pas une.
func isSymlinkSection(section string) bool {
	lines := strings.Split(section, "\n")
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") ||
			strings.HasPrefix(l, "@@") || strings.HasPrefix(l, "Binary files") ||
			strings.HasPrefix(l, "diff --git ") {
			return false
		}
		if l == "new file mode 120000" || l == "new mode 120000" ||
			(strings.HasPrefix(l, "index ") && strings.HasSuffix(l, " 120000")) {
			return true
		}
	}
	return false
}

// SymlinkFiles : les liens symboliques qu'un diff git (format forcé de
// workspace.Manager.Diff) ajoute ou modifie, sans doublon, dans l'ordre
// d'apparition. Ce contrôle textuel sert à refuser tôt ; celui qui fait foi
// est workspace.Manager.Export (ls-tree du commit, puis le disque).
func SymlinkFiles(diff string) []string {
	var out []string
	var cur *strings.Builder
	curPath := ""
	flush := func() {
		if cur != nil && isSymlinkSection(cur.String()) && !slices.Contains(out, curPath) {
			out = append(out, curPath)
		}
	}
	for _, line := range strings.SplitAfter(diff, "\n") {
		if p, ok := diffHeaderPath(strings.TrimSuffix(line, "\n")); ok {
			flush()
			cur, curPath = &strings.Builder{}, p
		}
		if cur != nil {
			cur.WriteString(line)
		}
	}
	flush()
	return out
}
