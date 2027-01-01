package tickets

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
)

// ErrCgoRefused : le diff (ou l'arbre à compiler) ajoute du cgo ou un
// source non Go. Un préambule cgo peut inclure un en-tête par chemin
// absolu, hors du commit relu, et la compilation de production tourne hors
// du bac à sable : aucun clic ne lève ce refus (ticket « Sécu
// deploy-cgo-include-hors-commit »).
var ErrCgoRefused = errors.New("cgo ou source non Go : jamais mis en service, même validé — le projet n'utilise pas cgo ; écris ce code en Go pur (ticket « Sécu deploy-cgo-include-hors-commit »)")

// nonGoSourceExts : les extensions que le go tool compile, assemble ou lie
// à côté des .go (go help filetype, plus .syso). La Go assembly (.s) passe
// elle aussi par le préprocesseur (#include).
var nonGoSourceExts = map[string]bool{
	".c": true, ".cc": true, ".cpp": true, ".cxx": true,
	".h": true, ".hh": true, ".hpp": true, ".hxx": true,
	".m": true, ".f": true, ".F": true, ".for": true, ".f90": true,
	".s": true, ".S": true, ".sx": true,
	".swig": true, ".swigcxx": true, ".syso": true,
}

// ignoredByGoTool : un segment du chemin que le go tool ne compile jamais,
// c'est-à-dire un dossier « . » (un chemin d'import n'a jamais d'élément
// qui commence par un point). testdata, vendor et les dossiers « _ » ne
// sont ignorés que par les motifs ./... : un import explicite (ou le
// vendoring) les compile, ils ne sont donc pas exemptés.
func ignoredByGoTool(p string) bool {
	segs := strings.Split(p, "/")
	for _, s := range segs[:len(segs)-1] {
		if strings.HasPrefix(s, ".") {
			return true
		}
	}
	return false
}

// IsNonGoSourcePath : p (relatif, séparateurs « / ») est un source non Go
// que le go tool compilerait ou lierait.
func IsNonGoSourcePath(p string) bool {
	return !ignoredByGoTool(p) && nonGoSourceExts[path.Ext(p)]
}

var (
	// cgoImportRe : une ligne d'import du pseudo-paquet "C" (seule, dans
	// un bloc, ou nommée).
	cgoImportRe = regexp.MustCompile(`^\s*(import\s*\(?\s*)?(\w+\s+)?"C"\s*\)?\s*;?\s*(//.*)?$`)
	// cgoDirectiveRe : une directive #cgo, en commentaire // ou /* */.
	cgoDirectiveRe = regexp.MustCompile(`^\s*(//|/?\*+)?\s*#\s*cgo\b`)
)

// isCgoSection : la section de diff git de p ajoute du cgo ou un source
// non Go. Une suppression n'en est pas une.
func isCgoSection(p, section string) bool {
	lines := strings.Split(section, "\n")
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") ||
			strings.HasPrefix(l, "@@") || strings.HasPrefix(l, "Binary files") {
			break
		}
		if strings.HasPrefix(l, "deleted file mode") {
			return false
		}
	}
	if IsNonGoSourcePath(p) {
		return true
	}
	if !strings.HasSuffix(p, ".go") || ignoredByGoTool(p) {
		return false
	}
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "+++ ") {
			continue
		}
		added, ok := strings.CutPrefix(l, "+")
		if ok && (cgoImportRe.MatchString(added) || cgoDirectiveRe.MatchString(added)) {
			return true
		}
	}
	return false
}

// CgoFiles : les fichiers d'un diff git (format forcé de
// workspace.Manager.Diff) qui ajoutent du cgo (import "C", directive
// #cgo) ou un source non Go, sans doublon, dans l'ordre d'apparition. Ce
// contrôle textuel sert à refuser tôt ; celui qui fait foi est
// CGO_ENABLED=0 et deploy.checkNoCgo (l'arbre exporté).
func CgoFiles(diff string) []string {
	var out []string
	var cur *strings.Builder
	curPath := ""
	flush := func() {
		if cur != nil && isCgoSection(curPath, cur.String()) && !slices.Contains(out, curPath) {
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
