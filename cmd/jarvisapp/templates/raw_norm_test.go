package templates

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Norme (SEC-09) : templ.Raw insère du HTML sans l'échapper. Il n'est
// permis que dans les fichiers listés ici, avec leur nombre exact d'usages
// et la preuve que ce qu'ils insèrent est échappé ou produit par Jarvis.
var allowedTemplRaw = map[string]struct {
	count int
	proof string
}{
	"cmd/jarvisapp/templates/architecture.go":    {1, "projectinfo.RenderMarkdown échappe tout (internal/projectinfo, tests du Markdown)"},
	"cmd/jarvisapp/templates/code.go":            {1, "codeHTML : jetons de internal/highlight échappés un à un"},
	"cmd/jarvisapp/templates/diff.go":            {2, "littéral constant ; lignes du diff échappées, testé avec un <script> (jalon 28)"},
	"cmd/jarvisapp/templates/notes.templ":        {1, "it.HTML = projectinfo.RenderMarkdown(...), construit dans cmd/jarvisapp/notes.go"},
	"cmd/jarvisapp/templates/architecture.templ": {1, "v.SVG = projectinfo.RenderSVG, textes échappés"},
	"cmd/jarvisapp/templates/upload.templ":       {1, "constante uploadPathsScript, écrite dans le code"},
}

const templImport = "github.com/a-h/templ"

var (
	templRawRe   = regexp.MustCompile(`\btempl\s*\.\s*Raw\b`)
	templAliasRe = regexp.MustCompile(`import\s+(\.|\w+)\s+"github\.com/a-h/templ"`)
)

// scanTemplRaw compte les appels à templ.Raw dans les sources écrites à la
// main (.go et .templ, sans tests ni fichiers générés) et signale tout
// import de templ sous un alias, qui échapperait à la recherche.
func scanTemplRaw(root string) (map[string]int, []string, error) {
	counts := map[string]int{}
	var aliases []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "testdata" ||
				name == "node_modules" || name == "bin" || name == "dist" || name == "data") {
				return filepath.SkipDir
			}
			return nil
		}
		isGo := strings.HasSuffix(name, ".go")
		isTempl := strings.HasSuffix(name, ".templ")
		if (!isGo && !isTempl) || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_templ.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if n := len(templRawRe.FindAllIndex(src, -1)); n > 0 {
			counts[rel] = n
		}
		if isGo {
			f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if p == templImport && imp.Name != nil && imp.Name.Name != "templ" && imp.Name.Name != "_" {
					aliases = append(aliases, rel)
				}
			}
		} else {
			for _, m := range templAliasRe.FindAllSubmatch(src, -1) {
				if string(m[1]) != "templ" && string(m[1]) != "_" {
					aliases = append(aliases, rel)
				}
			}
		}
		return nil
	})
	return counts, aliases, err
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod introuvable")
		}
		dir = parent
	}
}

func TestTemplRaw_OnlyInAllowedFiles(t *testing.T) {
	counts, aliases, err := scanTemplRaw(moduleRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) == 0 {
		t.Fatal("aucun usage de templ.Raw trouvé : la norme ne voit pas le code")
	}
	files := make([]string, 0, len(counts))
	for f := range counts {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		allowed, ok := allowedTemplRaw[f]
		if !ok {
			t.Errorf("nouvel usage de templ.Raw dans %s : préfère { … } de templ (qui échappe). "+
				"Sinon, prouve que le contenu est échappé ou produit par Jarvis, ajoute un test "+
				"d'échappement (avec un <script>), puis ajoute le fichier à allowedTemplRaw avec sa preuve", f)
			continue
		}
		if counts[f] != allowed.count {
			t.Errorf("%s : %d usage(s) attendu(s), %d trouvé(s) — prouve l'échappement du nouvel usage "+
				"ou mets à jour allowedTemplRaw", f, allowed.count, counts[f])
		}
	}
	for f, allowed := range allowedTemplRaw {
		if _, ok := counts[f]; !ok {
			t.Errorf("%s : %d usage(s) attendu(s), aucun trouvé — retire-le de allowedTemplRaw", f, allowed.count)
		}
	}
	for _, f := range aliases {
		t.Errorf("%s importe templ sous un alias : la norme ne verrait plus templ.Raw, importe-le sous son nom", f)
	}
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanTemplRaw_FindsUsagesAndAliases(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n")
	writeFile(t, root, "a/x.go", "package a\n\nimport \"github.com/a-h/templ\"\n\nvar A = templ.Raw(\"x\")\nvar B = templ . Raw(\"y\")\n")
	writeFile(t, root, "a/x_templ.go", "package a\n\nvar C = templ.Raw(\"généré\")\n")
	writeFile(t, root, "a/x_test.go", "package a\n\nvar D = templ.Raw(\"test\")\n")
	writeFile(t, root, "a/y.templ", "package a\n\ntempl Y(v string) {\n\t@templ.Raw(v)\n}\n")
	writeFile(t, root, "b/z.go", "package b\n\nimport t \"github.com/a-h/templ\"\n\nvar E = t.Raw(\"caché\")\n")
	writeFile(t, root, "b/w.templ", "package b\n\nimport u \"github.com/a-h/templ\"\n")
	writeFile(t, root, ".git/h.go", "package h\n\nvar F = templ.Raw(\"git\")\n")
	writeFile(t, root, "testdata/w.go", "package w\n\nvar G = templ.Raw(\"données\")\n")

	counts, aliases, err := scanTemplRaw(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"a/x.go": 2, "a/y.templ": 1}
	if !reflect.DeepEqual(counts, want) {
		t.Errorf("counts = %v, veut %v", counts, want)
	}
	if len(aliases) != 2 || !strings.Contains(strings.Join(aliases, " "), "b/z.go") ||
		!strings.Contains(strings.Join(aliases, " "), "b/w.templ") {
		t.Errorf("aliases = %v, veut b/z.go et b/w.templ", aliases)
	}
}
