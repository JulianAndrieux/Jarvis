package appmap

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeTree écrit un mini-dépôt dans un dossier jetable (pas de testdata/ :
// les normes qui parcourent les sources n'y verraient pas d'exemples).
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const miniDoc = "# Doc\n\n" +
	"## Contraintes et flux de données sortants\n\n" +
	"| # | Ce qui part | Vers | Option qui coupe |\n" +
	"|---|-------------|------|------------------|\n" +
	"| 1 |  rien (inférence)  | llama.cpp local | — |\n" +
	"| 2 | documents | MongoDB Atlas |  `--db-sync=false`  |\n\n" +
	"## Binaires\n\n" +
	"| Binaire | Rôle |\n|---|---|\n" +
	"| `cmd/jarvisapp` | L'application web |\n\n" +
	"## Paquets\n\n" +
	"**Domaine X**\n\n" +
	"| Paquet | Rôle | Ports |\n|---|---|---|\n" +
	"| `internal/a` | Rôle <script>A</script> | `Port` |\n\n" +
	"## Suite\n\n| `internal/b` | pas ici | — |\n"

func miniFiles() map[string]string {
	return map[string]string{
		"go.mod":                   "module example.test/mini\n\ngo 1.22\n",
		"internal/a/a.go":          "// Package a fait la lecture. Deuxième phrase.\npackage a\n\ntype Port interface{ X() }\n\ntype impl struct{}\n\ntype hidden interface{ Y() }\n",
		"internal/a/a_test.go":     "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
		"internal/b/b.go":          "package b\n\nimport (\n\t\"fmt\"\n\n\t\"example.test/mini/internal/a\"\n)\n\nvar _ a.Port\nvar _ = fmt.Sprint\n",
		"internal/b/testdata/x.go": "package broken {{{\n",
		"vendor/v/v.go":            "package v\n",
		"internal/.cache/c.go":     "package c\n",
		"cmd/jarvisapp/server.go": `package main

import "net/http"

type Server struct{}

func (s *Server) Routes() chi.Router {
	r.Get("/", s.handleHome)
	s.noteRoutes(r)
	return r
}

func (s *Server) noteRoutes(r chi.Router) {
	r.Get("/notes", s.handleNotes)
	r.Post("/notes/{id}", func(w http.ResponseWriter, r *http.Request) {})
	for _, p := range xs {
		r.Get(p, h)
	}
	q.Get("clé")
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {}
`,
		"cmd/jarvisapp/notes.go": `package main

import (
	"net/http"

	"example.test/mini/cmd/jarvisapp/templates"
	"example.test/mini/internal/b"
)

func (s *Server) handleNotes(w http.ResponseWriter, r *http.Request) { _ = b.X; _ = templates.Y }
`,
		"cmd/jarvisapp/notes_test.go": "package main\n\nfunc init() { r.Get(\"/test-only\", nil) }\n",
		"cmd/jarvisapp/flags.go": `package main

func flags() {
	fs.StringVar(&db.Notes, "notes-collection", "notes", "Collection MongoDB des notes")
	fs.StringVar(&db.Jobs, "mongo-collection", "jobs", "Collection MongoDB pour les jobs")
	fs.StringVar(&x, "vlm-url", "http://localhost", "Adresse du VLM")
}
`,
		"cmd/jarvisapp/templates/t.go":            "package templates\n\nvar Y int\n",
		"cmd/jarvisapp/templates/t_templ.go":      "package templates\n\nvar Z int\n\n\n\n\n\n\n\n\n\n",
		"docs/architecture-et-fonctionnalites.md": miniDoc,
	}
}

func buildMini(t *testing.T, change func(map[string]string)) *Map {
	t.Helper()
	files := miniFiles()
	if change != nil {
		change(files)
	}
	m, err := Build(writeTree(t, files))
	if err != nil {
		t.Fatalf("Build : %v", err)
	}
	return m
}

func TestBuild_Packages(t *testing.T) {
	m := buildMini(t, nil)
	if m.Module != "example.test/mini" {
		t.Errorf("module %q", m.Module)
	}
	var paths []string
	for _, p := range m.Packages {
		paths = append(paths, p.Path)
	}
	want := []string{"cmd/jarvisapp", "cmd/jarvisapp/templates", "internal/a", "internal/b"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paquets %v, veut %v (testdata, vendor et dossiers cachés ignorés, tri par chemin)", paths, want)
	}
	a, _ := m.Package("internal/a")
	if a.Name != "a" || a.Summary != "Package a fait la lecture." || a.Role != "Rôle <script>A</script>" || a.Domain != "Domaine X" {
		t.Errorf("a : %+v", a)
	}
	if a.Files != 1 || a.TestFiles != 1 || a.Lines <= 0 || !reflect.DeepEqual(a.Interfaces, []string{"Port"}) {
		t.Errorf("a : fichiers %d, tests %d, lignes %d, interfaces %v", a.Files, a.TestFiles, a.Lines, a.Interfaces)
	}
	if !reflect.DeepEqual(a.ImportedBy, []string{"internal/b"}) || a.Binary {
		t.Errorf("a : importé par %v, binaire %v", a.ImportedBy, a.Binary)
	}
	b, _ := m.Package("internal/b")
	if !reflect.DeepEqual(b.Imports, []string{"internal/a"}) {
		t.Errorf("b importe %v, veut seulement internal/a (bibliothèque standard exclue)", b.Imports)
	}
	app, _ := m.Package("cmd/jarvisapp")
	if !app.Binary || app.Domain != "Binaires" || app.Role != "L'application web" {
		t.Errorf("cmd/jarvisapp : %+v", app)
	}
	if !reflect.DeepEqual(app.Imports, []string{"cmd/jarvisapp/templates", "internal/b"}) {
		t.Errorf("cmd/jarvisapp importe %v", app.Imports)
	}
	tp, _ := m.Package("cmd/jarvisapp/templates")
	if tp.Files != 2 || tp.Lines != 3 {
		t.Errorf("templates : %d fichiers, %d lignes (un _templ.go compte comme fichier, pas en lignes)", tp.Files, tp.Lines)
	}
	if len(m.Warnings) != 0 {
		t.Errorf("avertissements inattendus : %v", m.Warnings)
	}
}

func route(m *Map, method, pattern string) (Route, bool) {
	for _, r := range m.Routes {
		if r.Method == method && r.Pattern == pattern {
			return r, true
		}
	}
	return Route{}, false
}

func TestBuild_Routes(t *testing.T) {
	m := buildMini(t, nil)
	if len(m.Routes) != 3 {
		t.Errorf("routes %+v, veut 3 (littéraux seulement, tests exclus)", m.Routes)
	}
	home, ok := route(m, "GET", "/")
	if !ok || home.Handler != "handleHome" || home.Group != "Routes" || home.File != "cmd/jarvisapp/server.go" {
		t.Errorf("GET / : %+v", home)
	}
	notes, ok := route(m, "GET", "/notes")
	if !ok || notes.Handler != "handleNotes" || notes.Group != "noteRoutes" || notes.File != "cmd/jarvisapp/notes.go" {
		t.Errorf("GET /notes : %+v", notes)
	}
	if !reflect.DeepEqual(notes.Uses, []string{"internal/b"}) {
		t.Errorf("GET /notes utilise %v, veut internal/b (templates exclu)", notes.Uses)
	}
	anon, ok := route(m, "POST", "/notes/{id}")
	if !ok || anon.Handler != "(fonction anonyme)" || anon.File != "cmd/jarvisapp/server.go" {
		t.Errorf("POST /notes/{id} : %+v", anon)
	}
	for _, r := range m.Routes {
		if r.Line <= 0 {
			t.Errorf("%s %s sans ligne", r.Method, r.Pattern)
		}
	}
}

func TestBuild_Collections(t *testing.T) {
	m := buildMini(t, nil)
	want := []Collection{
		{Name: "jobs", Flag: "mongo-collection", Description: "Collection MongoDB pour les jobs"},
		{Name: "notes", Flag: "notes-collection", Description: "Collection MongoDB des notes"},
	}
	if !reflect.DeepEqual(m.Collections, want) {
		t.Errorf("collections %+v, veut %+v", m.Collections, want)
	}
}

func TestBuild_CollectionPrefixes(t *testing.T) {
	m := buildMini(t, func(f map[string]string) {
		f["cmd/jarvisapp/flags.go"] = "package main\n\nfunc flags() {\n\tfs.StringVar(&x, \"accounts-prefix\", \"accounts_\", \"Préfixe des collections MongoDB des comptes\")\n\tfs.StringVar(&y, \"key-prefix\", \"k_\", \"Préfixe des clés\")\n}\n"
	})
	want := []Collection{{Name: "accounts_", Flag: "accounts-prefix", Description: "Préfixe des collections MongoDB des comptes", Prefix: true}}
	if !reflect.DeepEqual(m.Collections, want) {
		t.Errorf("collections %+v, veut %+v", m.Collections, want)
	}
}

func TestBuild_Flows(t *testing.T) {
	m := buildMini(t, nil)
	want := []Flow{
		{Num: "1", What: "rien (inférence)", To: "llama.cpp local", Cut: "—"},
		{Num: "2", What: "documents", To: "MongoDB Atlas", Cut: "--db-sync=false"},
	}
	if !reflect.DeepEqual(m.Flows, want) {
		t.Errorf("flux %+v, veut %+v", m.Flows, want)
	}
}

func TestBuild_MissingDocIsNotFatal(t *testing.T) {
	m := buildMini(t, func(f map[string]string) { delete(f, "docs/architecture-et-fonctionnalites.md") })
	a, ok := m.Package("internal/a")
	if !ok || a.Role != "" || len(m.Flows) != 0 {
		t.Errorf("sans doc : %+v, flux %v", a, m.Flows)
	}
	if len(m.Warnings) == 0 || !strings.Contains(strings.Join(m.Warnings, "\n"), DocPath) {
		t.Errorf("avertissements %v, veut un message qui nomme %s", m.Warnings, DocPath)
	}
}

func TestBuild_RenamedSectionsAreReported(t *testing.T) {
	m := buildMini(t, func(f map[string]string) {
		f["docs/architecture-et-fonctionnalites.md"] = "# Doc\n\n## Autre\n\nrien\n"
	})
	w := strings.Join(m.Warnings, "\n")
	if !strings.Contains(w, "## Paquets") || !strings.Contains(w, "## Contraintes et flux de données sortants") {
		t.Errorf("avertissements %v : une section absente doit être signalée", m.Warnings)
	}
}

func TestBuild_UnparsableFile(t *testing.T) {
	m := buildMini(t, func(f map[string]string) { f["internal/c/c.go"] = "package c\n\nfunc {{{\n" })
	if !strings.Contains(strings.Join(m.Warnings, "\n"), "internal/c/c.go") {
		t.Errorf("avertissements %v, veut le fichier illisible", m.Warnings)
	}
	if _, ok := m.Package("internal/a"); !ok {
		t.Error("les autres paquets doivent rester lus")
	}
}

func TestBuild_NotAModule(t *testing.T) {
	files := miniFiles()
	delete(files, "go.mod")
	m, err := Build(writeTree(t, files))
	if err == nil || m != nil || !strings.Contains(err.Error(), "go.mod") {
		t.Errorf("Build sans go.mod : %v, %v", m, err)
	}
	if _, err := Build(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("dossier absent : erreur attendue")
	}
}

func TestBuild_NoRoutesIsReported(t *testing.T) {
	m := buildMini(t, func(f map[string]string) {
		delete(f, "cmd/jarvisapp/server.go")
		delete(f, "cmd/jarvisapp/notes.go")
		delete(f, "cmd/jarvisapp/flags.go")
		delete(f, "cmd/jarvisapp/notes_test.go")
	})
	w := strings.Join(m.Warnings, "\n")
	if !strings.Contains(w, "route") || !strings.Contains(w, "flags.go") {
		t.Errorf("avertissements %v : ni routes ni flags.go doivent être signalés", m.Warnings)
	}
}

func TestMap_PackageAndRoutesUsing(t *testing.T) {
	m := buildMini(t, nil)
	if _, ok := m.Package("internal/b"); !ok {
		t.Error("internal/b introuvable")
	}
	if _, ok := m.Package("x"); ok {
		t.Error("x trouvé")
	}
	rs := m.RoutesUsing("internal/b")
	if len(rs) != 1 || rs[0].Pattern != "/notes" || rs[0].Method != "GET" {
		t.Errorf("RoutesUsing(internal/b) = %+v", rs)
	}
	var nilMap *Map
	if _, ok := nilMap.Package("internal/b"); ok || nilMap.RoutesUsing("internal/b") != nil {
		t.Error("une carte nil ne contient rien")
	}
}
