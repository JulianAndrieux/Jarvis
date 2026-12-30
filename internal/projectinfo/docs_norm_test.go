package projectinfo

// Norme (cf. jalon 9, « norme = un test ») : les deux documents de
// référence — l'architecture et l'audit sécurité/qualité — restent tenus à
// jour. Un paquet ajouté sans être décrit, un constat d'audit sans gravité
// ou qui cite un fichier disparu font échouer go test avec un message qui
// dit quoi faire.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	architectureDoc = "docs/architecture-et-fonctionnalites.md"
	auditDoc        = "docs/audit-securite-qualite.md"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("racine du dépôt introuvable depuis internal/projectinfo (%s) : %v", root, err)
	}
	return root
}

func readDoc(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatalf("%s illisible (%v) : crée ce document (cf. ticket « Audit sécurité et qualité »)", rel, err)
	}
	return string(b)
}

// h2 : les titres de niveau 2 du document, dans l'ordre.
func h2(doc string) []string {
	var out []string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "## ") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

// section : le texte sous le titre donné, jusqu'au titre de niveau 2 suivant.
func section(doc, title string) string {
	i := strings.Index(doc, "\n"+title+"\n")
	if i < 0 {
		return ""
	}
	rest := doc[i+len(title)+2:]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func requireSections(t *testing.T, rel string, want []string) {
	t.Helper()
	got := map[string]bool{}
	for _, h := range h2(readDoc(t, rel)) {
		got[h] = true
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("%s : section %q absente — ajoute-la (titre exact)", rel, w)
		}
	}
}

func TestArchitectureDoc_HasRequiredSections(t *testing.T) {
	requireSections(t, architectureDoc, []string{
		"## Vue d'ensemble",
		"## Contraintes et flux de données sortants",
		"## Binaires",
		"## Paquets",
		"## Chaîne de traitement des documents",
		"## Application web",
		"## Stockage et collections",
		"## Multi-environnement, comptes et changesets",
		"## Traitements de fond",
		"## Tickets et auto-développement",
		"## Assistant",
		"## Emails",
		"## Marchés et collecte",
		"## Déploiement, base locale et sauvegardes",
		"## Configuration",
		"## Tests et normes",
		"## Fonctionnalités par écran",
		"## Limites connues",
	})
}

// goPackages : les dossiers de cmd/ et internal/ qui contiennent au moins un
// fichier Go hors test, sous la forme "internal/nom".
func goPackages(t *testing.T) []string {
	t.Helper()
	root := repoRoot(t)
	var out []string
	for _, parent := range []string{"cmd", "internal"} {
		entries, err := os.ReadDir(filepath.Join(root, parent))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			files, err := os.ReadDir(filepath.Join(root, parent, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				n := f.Name()
				if !f.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
					out = append(out, parent+"/"+e.Name())
					break
				}
			}
		}
	}
	if len(out) < 10 {
		t.Fatalf("seulement %d paquets trouvés : le parcours de cmd/ et internal/ est cassé", len(out))
	}
	return out
}

func TestArchitectureDoc_NamesEveryPackage(t *testing.T) {
	doc := readDoc(t, architectureDoc)
	for _, p := range goPackages(t) {
		if !strings.Contains(doc, "`"+p+"`") {
			t.Errorf("paquet %s absent de %s : ajoute-le dans ## Paquets (rôle, dépendances, ports), écrit `%s`", p, architectureDoc, p)
		}
	}
}

func TestAuditDoc_HasRequiredSections(t *testing.T) {
	requireSections(t, auditDoc, []string{
		"## Résumé",
		"## Périmètre et méthode",
		"## Synthèse des constats",
		"## Sécurité",
		"## Qualité",
		"## Plan de remédiation",
		"## Annexes",
	})
}

var (
	findingTitle = regexp.MustCompile(`(?m)^### ((SEC|QUA)-\d{2}) — (.+)$`)
	severityLine = regexp.MustCompile(`(?m)^\*\*Gravité\*\* : (critique|haute|moyenne|faible|info)\b`)
	locationLine = regexp.MustCompile(`(?m)^\*\*Emplacement\*\* :(.*)$`)
	pathRef      = regexp.MustCompile("`([\\w./-]+\\.(?:go|templ|sh|md))(?::\\d+)?`")
	summaryRow   = regexp.MustCompile(`(?m)^\| ((?:SEC|QUA)-\d{2}) \|`)
)

type finding struct{ id, body string }

func findings(doc string) []finding {
	locs := findingTitle.FindAllStringSubmatchIndex(doc, -1)
	var out []finding
	for i, l := range locs {
		end := len(doc)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		body := doc[l[1]:end]
		if j := strings.Index(body, "\n## "); j >= 0 {
			body = body[:j]
		}
		out = append(out, finding{id: doc[l[2]:l[3]], body: body})
	}
	return out
}

func TestAuditDoc_FindingsAreComplete(t *testing.T) {
	doc := readDoc(t, auditDoc)
	root := repoRoot(t)
	seen := map[string]bool{}
	var sec, qua int
	for _, f := range findings(doc) {
		if seen[f.id] {
			t.Errorf("%s : identifiant %s utilisé deux fois", auditDoc, f.id)
		}
		seen[f.id] = true
		if strings.HasPrefix(f.id, "SEC") {
			sec++
		} else {
			qua++
		}
		if !severityLine.MatchString(f.body) {
			t.Errorf("%s : ligne « **Gravité** : critique|haute|moyenne|faible|info » manquante", f.id)
		}
		loc := locationLine.FindStringSubmatch(f.body)
		if loc == nil {
			t.Errorf("%s : ligne « **Emplacement** : » manquante", f.id)
		} else {
			paths := pathRef.FindAllStringSubmatch(loc[1], -1)
			if len(paths) == 0 {
				t.Errorf("%s : l'emplacement doit citer au moins un fichier entre backticks", f.id)
			}
			for _, p := range paths {
				if _, err := os.Stat(filepath.Join(root, p[1])); err != nil {
					t.Errorf("%s : l'emplacement cite %s, qui n'existe pas — mets à jour le constat (fichier déplacé ou corrigé ?)", f.id, p[1])
				}
			}
		}
		for _, label := range []string{"**Constat** :", "**Recommandation** :"} {
			if !strings.Contains(f.body, "\n"+label) {
				t.Errorf("%s : ligne « %s » manquante", f.id, label)
			}
		}
	}
	if sec < 10 || qua < 8 {
		t.Errorf("%s : %d constats SEC et %d QUA — au moins 10 et 8 attendus", auditDoc, sec, qua)
	}
}

func TestAuditDoc_SummaryListsEveryFinding(t *testing.T) {
	doc := readDoc(t, auditDoc)
	inSummary := map[string]bool{}
	for _, m := range summaryRow.FindAllStringSubmatch(section(doc, "## Synthèse des constats"), -1) {
		inSummary[m[1]] = true
	}
	detailed := map[string]bool{}
	for _, f := range findings(doc) {
		detailed[f.id] = true
		if !inSummary[f.id] {
			t.Errorf("%s : %s détaillé mais absent du tableau de « ## Synthèse des constats »", auditDoc, f.id)
		}
	}
	for id := range inSummary {
		if !detailed[id] {
			t.Errorf("%s : %s dans la synthèse mais sans section « ### %s — … »", auditDoc, id, id)
		}
	}
}
