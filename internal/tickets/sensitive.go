package tickets

import (
	"path"
	"slices"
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
// déploie, garde le web, parle à Claude ou isole des processus, ou un
// .gitattributes (qui change ce que montrent les diffs).
func IsSensitivePath(p string) bool {
	if IsAgentConfigPath(p) || IsGitAttributesPath(p) || moduleFileNames[path.Base(p)] || sensitiveExact[p] {
		return true
	}
	for _, dir := range sensitiveDirs {
		if strings.HasPrefix(p, dir) {
			return true
		}
	}
	return false
}

// SensitiveFiles : les fichiers sensibles touchés par un diff, dans l'ordre
// — liens symboliques ajoutés ou modifiés compris (ticket « Sécu
// deploy-export-lien-symbolique-hors-commi »).
func SensitiveFiles(diff string) []string {
	var out []string
	links := SymlinkFiles(diff)
	for _, p := range ChangedFiles(diff) {
		if IsSensitivePath(p) || slices.Contains(links, p) {
			out = append(out, p)
		}
	}
	return out
}

// MaxStoredDiff : au-delà, le diff gardé dans le ticket est coupé (clip) ;
// la liste complète des fichiers reste dans Ticket.ChangedFiles.
const MaxStoredDiff = 200_000

// MaxReviewDiff : au-delà (en octets, donc 150 000 runes au plus), le diff
// remis au relecteur est coupé ; le ticket attend alors un humain.
const MaxReviewDiff = 150_000

// ReviewDiff : le diff remis au relecteur — sans générés non sensibles,
// sensibles en tête, coupé à MaxReviewDiff —, si la coupure a eu lieu, et
// les fichiers sensibles qu'il ne montre pas en entier (ticket « Sécu
// relecture-auto-diff-tronque-fichiers-sen »), ou dont la section n'a
// aucune ligne de code (ticket « Sécu relecture-diff-masque-par-
// gitattributes »). paths : la liste complète
// des fichiers touchés, qui compte aussi ceux absents des en-têtes.
// generated : les fichiers prouvés générés (Manager.generatedFiles), seuls
// retirés ; le .templ source de chacun doit être montré en entier, sinon il
// est compté dans unseen (ticket « Sécu relecture-templ-source-ignoree-
// hors-diff »).
func ReviewDiff(diff string, paths, generated []string) (given string, clipped bool, unseen []string) {
	full := OrderForReview(withoutGenerated(diff, generated))
	given = clip(full, MaxReviewDiff)
	clipped = given != full
	shown := ChangedFiles(given)
	if clipped && len(shown) > 0 {
		shown = shown[:len(shown)-1] // sa section est coupée
	}
	codeless := codelessSections(given)
	for _, p := range sensitiveOf(diff, paths) {
		if !slices.Contains(shown, p) || codeless[p] {
			unseen = append(unseen, p)
		}
	}
	// Défense en profondeur (ticket « Sécu relecture-templ-source-ignoree-
	// hors-diff ») : un _templ.go retiré dont le .templ n'est pas montré en
	// entier n'a été relu sous aucune forme.
	for _, g := range generated {
		if !IsTemplGeneratedPath(g) {
			continue // jamais retiré par withoutGenerated
		}
		src := templSource(g)
		if (!slices.Contains(shown, src) || codeless[src]) && !slices.Contains(unseen, src) {
			unseen = append(unseen, src)
		}
	}
	return given, clipped, unseen
}

// codelessSections : les fichiers de diff dont la section ne montre aucune
// ligne de code — pas de hunk « @@ », ou « Binary files … differ » /
// « GIT binary patch » dans l'en-tête étendu, avant le premier hunk
// (ticket « Sécu relecture-diff-masque-par-gitattributes »). Défense en
// profondeur : Manager.Diff force déjà --text --no-textconv. Un chemin
// présent dans plusieurs sections n'est sans code que si aucune n'en a.
// Coût assumé (refus par défaut) : un changement de mode seul, un
// renommage à 100 % ou un fichier vide sensibles attendent aussi
// l'utilisateur en pilote automatique.
func codelessSections(diff string) map[string]bool {
	hasCode := map[string]bool{}
	cur, inHunk, binary, hunk := "", false, false, false
	started := false
	flush := func() {
		if started {
			hasCode[cur] = hasCode[cur] || (hunk && !binary)
		}
	}
	for _, line := range strings.Split(diff, "\n") {
		if p, ok := diffHeaderPath(line); ok {
			flush()
			cur, inHunk, binary, hunk, started = p, false, false, false, true
			continue
		}
		if !started {
			continue
		}
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk, hunk = true, true
		case !inHunk && (strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch"):
			binary = true
		}
	}
	flush()
	out := map[string]bool{}
	for p, code := range hasCode {
		if !code {
			out[p] = true
		}
	}
	return out
}

// sensitiveOf : les fichiers sensibles du diff puis ceux de paths, sans
// doublon.
func sensitiveOf(diff string, paths []string) []string {
	out := SensitiveFiles(diff)
	for _, p := range paths {
		if IsSensitivePath(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// OrderForReview remet les sections d'un diff git dans l'ordre de relecture
// avant la coupure (ticket « Sécu fichiers-sensibles-masques-par-diff-
// tronque ») : fichiers sensibles d'abord, puis fichiers ordinaires, puis
// fichiers générés, les plus gros, qui sautent les premiers. Générés :
// fichier *_templ.go non sensible, même chemin côté a/ et b/ ; un dossier
// nommé x_templ.go/ n'en est jamais un (ticket « Sécu relecture-auto-
// exclusion-templ-go-par-so »).
// Chaque section est reproduite telle quelle ; le préambule éventuel reste
// en tête ; un texte sans en-tête « diff --git » est rendu inchangé.
func OrderForReview(diff string) string {
	var preamble strings.Builder
	var groups [3][]string
	cur, group := (*strings.Builder)(nil), 0
	flush := func() {
		if cur != nil {
			g := group
			if isSymlinkSection(cur.String()) {
				g = 0 // un lien est toujours sensible, même nommé *_templ.go
			}
			groups[g] = append(groups[g], cur.String())
		}
	}
	for _, line := range strings.SplitAfter(diff, "\n") {
		if p, ok := diffHeaderPath(strings.TrimSuffix(line, "\n")); ok {
			flush()
			cur = &strings.Builder{}
			switch {
			case IsSensitivePath(p):
				group = 0
			case isGeneratedHeader(strings.TrimSuffix(line, "\n"), IsTemplGeneratedPath):
				group = 2
			default:
				group = 1
			}
		}
		if cur == nil {
			preamble.WriteString(line)
		} else {
			cur.WriteString(line)
		}
	}
	flush()
	if cur == nil {
		return diff
	}
	var out strings.Builder
	out.Grow(len(diff) + 1)
	out.WriteString(preamble.String())
	var sections []string
	for _, g := range groups {
		sections = append(sections, g...)
	}
	for i, s := range sections {
		out.WriteString(s)
		// git termine chaque ligne ; une dernière section sans fin de
		// ligne, déplacée, ne doit pas se coller à l'en-tête suivant.
		if i < len(sections)-1 && !strings.HasSuffix(s, "\n") {
			out.WriteString("\n")
		}
	}
	return out.String()
}
