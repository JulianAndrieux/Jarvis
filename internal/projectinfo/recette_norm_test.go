package projectinfo

// Norme (cf. jalon 9, « norme = un test ») sur la liste de recette
// (docs/recette.md, constat QUA-05 de l'audit) : chaque point a son geste,
// son résultat attendu et la date de sa dernière vérification ; les
// commandes `go test -tags=X ./paquet/` citées visent un paquet qui a encore
// des tests sous ce tag ; chaque thème du constat QUA-05 a au moins un point.
// La norme garantit la forme et des commandes non périmées, pas que la
// recette ait été faite.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

const recetteDoc = "docs/recette.md"

var (
	recettePoint   = regexp.MustCompile(`(?m)^### (REC-\d{2}) — (.+)$`)
	recetteGeste   = regexp.MustCompile(`(?m)^\*\*Geste\*\* : \S`)
	recetteAttendu = regexp.MustCompile(`(?m)^\*\*Attendu\*\* : \S`)
	recetteDate    = regexp.MustCompile(`(?m)^\*\*Dernière vérification\*\* : (jamais|\d{4}-\d{2}-\d{2})(?:\s|$|[.,;:—(])`)
	recetteGoTest  = regexp.MustCompile("go test[^`\\n]*?-tags=(\\w+)[^`\\n]*")
	recettePkgPath = regexp.MustCompile("\\./((?:internal|cmd)/[\\w/-]+?)/?(?:\\s|$|`)")
	recetteBuild   = regexp.MustCompile(`^//go:build (\w+)\s*$`)
)

type recetteEntry struct{ id, title, body string }

// recettePoints : les points `### REC-NN — titre`, chacun avec son corps
// (jusqu'au point suivant, ou au premier titre de niveau 2).
func recettePoints(doc string) []recetteEntry {
	locs := recettePoint.FindAllStringSubmatchIndex(doc, -1)
	var out []recetteEntry
	for i, l := range locs {
		end := len(doc)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		body := doc[l[1]:end]
		if j := strings.Index(body, "\n## "); j >= 0 {
			body = body[:j]
		}
		out = append(out, recetteEntry{id: doc[l[2]:l[3]], title: doc[l[4]:l[5]], body: body})
	}
	return out
}

// recetteDateOf : la date de dernière vérification d'un point ("jamais" ou
// AAAA-MM-JJ), ok=false si la ligne manque ou est mal formée.
func recetteDateOf(body string) (string, bool) {
	m := recetteDate.FindStringSubmatch(body)
	if m == nil {
		return "", false
	}
	return m[1], true
}

type recetteCommand struct{ tag, pkg string }

// recetteCommands : chaque paquet cité par une commande `go test -tags=X`.
func recetteCommands(text string) []recetteCommand {
	var out []recetteCommand
	for _, m := range recetteGoTest.FindAllStringSubmatch(text, -1) {
		for _, p := range recettePkgPath.FindAllStringSubmatch(m[0]+" ", -1) {
			out = append(out, recetteCommand{tag: m[1], pkg: p[1]})
		}
	}
	return out
}

// recetteTags : les tags des lignes `//go:build <tag>` (un seul mot — une
// contrainte composée est ignorée, aucune n'existe aujourd'hui) des fichiers
// de test du dossier.
func recetteTags(dir string) (map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	tags := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(b), "\n") {
			if m := recetteBuild.FindStringSubmatch(line); m != nil {
				tags[m[1]] = true
			}
		}
	}
	return tags, nil
}

const recetteSample = "# Recette\n\n## Points de recette\n\n" +
	"### REC-01 — Contrats sur Atlas\n" +
	"**Geste** : `go test -tags=integration ./internal/a/ ./internal/b/`\n" +
	"**Attendu** : vert.\n" +
	"**Dernière vérification** : jamais\n\n" +
	"### REC-02 — iPhone\n" +
	"**Geste** : ouvrir.\n" +
	"**Attendu** : lisible.\n" +
	"**Dernière vérification** : 2026-12-31\n\n" +
	"## Annexe\n\nhors point\n"

func TestRecettePoints_SplitsEntries(t *testing.T) {
	got := recettePoints(recetteSample)
	if len(got) != 2 {
		t.Fatalf("%d points, 2 attendus : %+v", len(got), got)
	}
	if got[0].id != "REC-01" || got[0].title != "Contrats sur Atlas" || got[1].id != "REC-02" {
		t.Errorf("identifiants ou titres mal lus : %+v", got)
	}
	if strings.Contains(got[0].body, "REC-02") {
		t.Errorf("le corps du premier point contient le second : %q", got[0].body)
	}
	if strings.Contains(got[1].body, "hors point") {
		t.Errorf("un titre de niveau 2 doit terminer le dernier point : %q", got[1].body)
	}
	cmds := recetteCommands(got[0].body)
	want := []recetteCommand{{"integration", "internal/a"}, {"integration", "internal/b"}}
	if len(cmds) != len(want) || cmds[0] != want[0] || cmds[1] != want[1] {
		t.Errorf("commandes lues %+v, attendu %+v", cmds, want)
	}
}

func TestRecetteDate_AcceptsJamaisAndISODate(t *testing.T) {
	for body, want := range map[string]string{
		"**Dernière vérification** : jamais\n":              "jamais",
		"**Dernière vérification** : 2026-12-31\n":          "2026-12-31",
		"**Dernière vérification** : 2026-12-31 (échec)\n":  "2026-12-31",
		"x\n**Dernière vérification** : jamais — à faire\n": "jamais",
	} {
		if got, ok := recetteDateOf(body); !ok || got != want {
			t.Errorf("%q : lu %q (%v), attendu %q", body, got, ok, want)
		}
	}
	for _, body := range []string{
		"**Dernière vérification** : 31/12/2026\n",
		"**Dernière vérification** : bientôt\n",
		"**Attendu** : vert.\n",
	} {
		if got, ok := recetteDateOf(body); ok {
			t.Errorf("%q : accepté (%q), aurait dû être refusé", body, got)
		}
	}
}

func TestRecetteTags_ReadsSingleWordConstraints(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"a_test.go": "//go:build integration\n\npackage x\n",
		"b_test.go": "//go:build claude && linux\n\npackage x\n",
		"c.go":      "//go:build news\n\npackage x\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tags, err := recetteTags(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !tags["integration"] || tags["claude"] || tags["news"] {
		t.Errorf("tags lus : %v (attendu : integration seulement)", tags)
	}
}

func TestRecetteDoc_HasRequiredSections(t *testing.T) {
	requireSections(t, recetteDoc, []string{
		"## Comment s'en servir",
		"## Points de recette",
	})
}

func TestRecetteDoc_PointsAreComplete(t *testing.T) {
	points := recettePoints(readDoc(t, recetteDoc))
	if len(points) < 12 {
		t.Fatalf("%s : %d points, au moins 12 attendus (un par thème du constat QUA-05)", recetteDoc, len(points))
	}
	limit := time.Now().AddDate(0, 0, 1)
	prev := ""
	for _, p := range points {
		if p.id <= prev {
			t.Errorf("%s : %s après %s — identifiants uniques et croissants (ne renumérote jamais, ajoute à la fin)", recetteDoc, p.id, prev)
		}
		prev = p.id
		if !recetteGeste.MatchString(p.body) {
			t.Errorf("%s : ligne « **Geste** : … » manquante", p.id)
		}
		if !recetteAttendu.MatchString(p.body) {
			t.Errorf("%s : ligne « **Attendu** : … » manquante", p.id)
		}
		d, ok := recetteDateOf(p.body)
		if !ok {
			t.Errorf("%s : ligne « **Dernière vérification** : jamais|AAAA-MM-JJ » manquante ou mal formée", p.id)
			continue
		}
		if d == "jamais" {
			continue
		}
		when, err := time.Parse("2006-01-02", d)
		if err != nil {
			t.Errorf("%s : date %q invalide — mets `jamais` ou la date du jour où tu l'as faite", p.id, d)
		} else if when.After(limit) {
			t.Errorf("%s : date %s dans le futur — mets `jamais` ou la date du jour où tu l'as faite", p.id, d)
		}
	}
}

func TestRecetteDoc_GoTestCommandsExist(t *testing.T) {
	root := repoRoot(t)
	cmds := recetteCommands(readDoc(t, recetteDoc))
	if len(cmds) < 5 {
		t.Fatalf("%s : %d paquets trouvés dans des commandes `go test -tags=…` — au moins 5 attendus (lecteur des commandes cassé ?)", recetteDoc, len(cmds))
	}
	cache := map[string]map[string]bool{}
	for _, c := range cmds {
		tags, ok := cache[c.pkg]
		if !ok {
			var err error
			tags, err = recetteTags(filepath.Join(root, c.pkg))
			if err != nil {
				t.Errorf("%s : la commande cite ./%s/, illisible (%v) — commande périmée, mets-la à jour", recetteDoc, c.pkg, err)
				cache[c.pkg] = nil
				continue
			}
			cache[c.pkg] = tags
		}
		if tags != nil && !tags[c.tag] {
			t.Errorf("%s : `go test -tags=%s ./%s/` — commande périmée : le paquet n'a plus de test sous ce tag", recetteDoc, c.tag, c.pkg)
		}
	}
}

func TestRecetteDoc_CoversQUA05(t *testing.T) {
	var titles []string
	for _, p := range recettePoints(readDoc(t, recetteDoc)) {
		titles = append(titles, strings.ToLower(p.title))
	}
	all := strings.Join(titles, "\n")
	themes := map[string][]string{
		"contrats Mongo sur Atlas":      {"atlas"},
		"connexion Google":              {"google"},
		"quota Atlas":                   {"quota"},
		"limite d'usage de Claude":      {"limite d'usage"},
		"assistant avec modèles locaux": {"modèle local", "modèles locaux"},
		"glisser-déposer":               {"glisser-déposer"},
		"webkitdirectory":               {"webkitdirectory"},
		"brouillons sur Gmail":          {"gmail"},
		"réplication":                   {"réplication"},
		"sauvegarde":                    {"sauvegarde"},
		"iPhone par Tailscale Serve":    {"iphone"},
	}
	var names []string
	for n := range themes {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		found := false
		for _, kw := range themes[n] {
			if strings.Contains(all, kw) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s : aucun point ne couvre « %s » (constat QUA-05) — ajoute un point dont le titre contient %q", recetteDoc, n, themes[n])
		}
	}
}
