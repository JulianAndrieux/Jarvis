package tickets

import (
	"context"
	"path"
	"slices"
	"strings"
)

// Fichiers générés par templ, retirés du diff relu (ticket « Sécu
// relecture-auto-exclusion-templ-go-par-so »). Avant, toute section dont
// l'en-tête contenait « _templ.go » disparaissait : un dossier
// internal/foo_templ.go/ ou un x_templ.go écrit à la main, compilés comme
// le reste, échappaient au seul contrôle du pilote automatique. Désormais
// un fichier n'est retiré que si le vérificateur prouve qu'il est la sortie
// exacte de templ generate ; sans preuve, il reste sous les yeux du
// relecteur (refus par défaut).

// TemplFreshness : facultative sur un Verifier (workspace.Checker en
// production). FreshTempl rend, parmi paths, ceux qu'une nouvelle
// exécution de templ generate dans dir a recréés et qui sont identiques
// octet pour octet au fichier d'origine, à côté d'un .templ frère, sans
// lien symbolique (ticket « Sécu relecture-templ-fraicheur-dossier-ignore »).
type TemplFreshness interface {
	FreshTempl(ctx context.Context, dir string, paths []string) ([]string, error)
}

// IsTemplGeneratedPath : p peut être un fichier généré par templ — nom de
// fichier (pas de dossier) en *_templ.go, chemin relatif et propre, non
// sensible. Ce n'est qu'un candidat : seul FreshTempl prouve.
func IsTemplGeneratedPath(p string) bool {
	base := path.Base(p)
	if !strings.HasSuffix(base, "_templ.go") || base == "_templ.go" {
		return false
	}
	if p != path.Clean(p) || path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	if templSkippedByTool(p) {
		return false
	}
	return !IsSensitivePath(p)
}

// templSkippedByTool : un élément de p (dossier ou fichier) que templ
// generate et les motifs ./... sautent, mais qu'un import explicite fait
// compiler (« . » ou « _ » en tête, vendor, node_modules, testdata). Un
// _templ.go qui s'y trouve n'est jamais réécrit par templ : il reste relu
// (ticket « Sécu relecture-templ-fraicheur-dossier-ignore »). Même règle
// que workspace.templSkippedPath, à garder alignée.
func templSkippedByTool(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "_") ||
			s == "vendor" || s == "node_modules" || s == "testdata" {
			return true
		}
	}
	return false
}

// templSource : le .templ dont templ generate tire p (x_templ.go → x.templ).
func templSource(p string) string { return strings.TrimSuffix(p, "_templ.go") + ".templ" }

// templCandidates : les chemins de paths qui peuvent être générés, sans
// doublon, dans l'ordre — seulement si leur .templ figure lui-même dans
// paths (ticket « Sécu relecture-templ-source-ignoree-hors-diff »). paths
// vient de ChangedPaths (git add -A puis diff --cached) : un .templ qui n'y
// est pas est soit ignoré par git (ni relu, ni commité — du Go arbitraire
// recopié dans le _templ.go échapperait à tout contrôle), soit inchangé.
// Dans les deux cas le relecteur ne le voit pas : le _templ.go reste relu.
func templCandidates(paths []string) []string {
	var out []string
	for _, p := range paths {
		if IsTemplGeneratedPath(p) && slices.Contains(paths, templSource(p)) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// generatedFiles : les fichiers de paths que la relecture peut ne pas
// montrer — candidats (leur .templ est dans paths, voir templCandidates)
// que le vérificateur prouve identiques à la sortie de templ generate ; la
// provenance est vérifiée ici, FreshTempl ne prouve que la fraîcheur. nil
// sans candidat, sans
// TemplFreshness ou en cas d'erreur : rien n'est alors retiré.
func (m *Manager) generatedFiles(ctx context.Context, dir string, paths []string) []string {
	cands := templCandidates(paths)
	if len(cands) == 0 {
		return nil
	}
	tf, ok := m.Verifier.(TemplFreshness)
	if !ok {
		return nil
	}
	fresh, err := tf.FreshTempl(ctx, dir, cands)
	if err != nil {
		m.logErr(ctx, "", "tickets: fichiers templ non vérifiés, tous relus", err)
		return nil
	}
	var out []string
	for _, p := range cands {
		if slices.Contains(fresh, p) {
			out = append(out, p)
		}
	}
	return out
}

// isGeneratedHeader : line est exactement « diff --git a/P b/P » avec
// generated(P). Un renommage (a/ ≠ b/) ou un en-tête ambigu n'est jamais
// considéré comme généré.
func isGeneratedHeader(line string, generated func(string) bool) bool {
	rest, ok := strings.CutPrefix(line, "diff --git a/")
	if !ok || len(rest)%2 == 0 {
		return false
	}
	// rest = P + " b/" + P : longueur 2·len(P) + 3.
	n := (len(rest) - 3) / 2
	if n <= 0 || rest[n:n+3] != " b/" {
		return false
	}
	p := rest[:n]
	return rest[n+3:] == p && generated(p)
}
