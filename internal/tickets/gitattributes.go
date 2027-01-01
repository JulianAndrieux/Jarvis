package tickets

import (
	"errors"
	"path"
)

// Attributs git (ticket « Sécu relecture-diff-masque-par-gitattributes ») :
// un .gitattributes, à n'importe quel niveau, change ce que montrent les
// diffs (-diff, binary, textconv) et ce que git extrait (eol,
// working-tree-encoding, ident). Écrit par le code du ticket, il n'entre
// jamais dans main sans le clic de l'utilisateur.
const gitAttributesName = ".gitattributes"

// ErrGitAttributesNeedsApproval : le déployeur refuse une branche qui
// modifie un .gitattributes sans validation de l'utilisateur.
var ErrGitAttributesNeedsApproval = errors.New("attributs git (.gitattributes) : jamais mis en service sans ta validation — ticket « Sécu relecture-diff-masque-par-gitattributes »")

// IsGitAttributesPath : le fichier est un .gitattributes (seul le nom du
// fichier compte, pas un dossier de ce nom).
func IsGitAttributesPath(p string) bool {
	return p != "" && path.Base(p) == gitAttributesName
}

// GitAttributesPaths : les .gitattributes d'une liste de chemins, sans
// doublon, dans l'ordre reçu ; nil si aucun.
func GitAttributesPaths(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if IsGitAttributesPath(p) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
