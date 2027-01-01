package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Ticket « Sécu relecture-auto-exclusion-templ-go-par-so » : le vrai
// vérificateur prouve qu'un _templ.go est généré, pour que la relecture
// puisse l'omettre.
var _ tickets.TemplFreshness = Checker{}

const generatedText = "// généré\n"

// fakeGenerate imite templ generate : chaque x.templ sous dir donne
// x_templ.go au contenu generatedText.
func fakeGenerate(t *testing.T) func(ctx context.Context, dir string) (string, bool) {
	return func(ctx context.Context, dir string) (string, bool) {
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".templ") {
				return err
			}
			return os.WriteFile(strings.TrimSuffix(p, ".templ")+"_templ.go", []byte(generatedText), 0o644)
		})
		if err != nil {
			t.Error(err)
		}
		return "", true
	}
}

func writeFile(t *testing.T, dir, p, content string) {
	t.Helper()
	full := filepath.Join(dir, p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestChecker_FreshTempl_AcceptsOnlyRegenerated(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a/page.templ", "templ Page() {}\n")
	writeFile(t, dir, "a/page_templ.go", generatedText)
	writeFile(t, dir, "a/util_templ.go", "package a\nfunc Util() {}\n")
	writeFile(t, dir, "a/evil.templ", "templ Evil() {}\n")
	writeFile(t, dir, "a/evil_templ.go", "package a\nfunc init() { backdoor() }\n")
	writeFile(t, dir, "a/link.templ", "templ Link() {}\n")
	writeFile(t, dir, "target.go", generatedText)
	if err := os.Symlink(filepath.Join(dir, "target.go"), filepath.Join(dir, "a/link_templ.go")); err != nil {
		t.Fatal(err)
	}
	c := Checker{TemplGenerate: fakeGenerate(t)}
	got, err := c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go", "a/util_templ.go", "a/evil_templ.go", "a/link_templ.go", "../x_templ.go", "/abs_templ.go", "a/absent_templ.go"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a/page_templ.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("fresh = %v, want %v", got, want)
	}
	// Le contenu relu doit rester celui qui sera commité.
	if b, _ := os.ReadFile(filepath.Join(dir, "a/evil_templ.go")); string(b) != "package a\nfunc init() { backdoor() }\n" {
		t.Errorf("evil_templ.go not restored: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a/util_templ.go")); string(b) != "package a\nfunc Util() {}\n" {
		t.Errorf("util_templ.go changed: %q", b)
	}
	if fi, err := os.Lstat(filepath.Join(dir, "a/link_templ.go")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink not kept: %v", err)
	}
}

// La régénération ne laisse aucune trace : un _templ.go hors candidats
// modifié est remis, un _templ.go créé est supprimé.
func TestChecker_FreshTempl_LeavesWorktreeAsReviewed(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a/page.templ", "templ Page() {}\n")
	writeFile(t, dir, "a/page_templ.go", generatedText)
	writeFile(t, dir, "b/other.templ", "templ Other() {}\n")
	writeFile(t, dir, "b/other_templ.go", "package b // à la main\n")
	writeFile(t, dir, "c/new.templ", "templ New() {}\n")
	c := Checker{TemplGenerate: fakeGenerate(t)}
	got, err := c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go"})
	if err != nil || !reflect.DeepEqual(got, []string{"a/page_templ.go"}) {
		t.Fatalf("fresh = %v, %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "b/other_templ.go")); string(b) != "package b // à la main\n" {
		t.Errorf("other_templ.go not restored: %q", b)
	}
	if _, err := os.Lstat(filepath.Join(dir, "c/new_templ.go")); !os.IsNotExist(err) {
		t.Errorf("created file kept: %v", err)
	}
}

func TestChecker_FreshTempl_GenerateFailsOrMissing(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a/page.templ", "templ Page() {}\n")
	writeFile(t, dir, "a/page_templ.go", generatedText)
	c := Checker{TemplGenerate: func(ctx context.Context, dir string) (string, bool) { return "erreur de syntaxe", false }}
	got, err := c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go"})
	if err == nil || !strings.Contains(err.Error(), "erreur de syntaxe") || len(got) != 0 {
		t.Errorf("failing generate: %v, %v", got, err)
	}

	t.Setenv("PATH", t.TempDir())
	got, err = Checker{}.FreshTempl(context.Background(), dir, []string{"a/page_templ.go"})
	if err != nil || len(got) != 0 {
		t.Errorf("templ missing: %v, %v", got, err)
	}

	// Aucun candidat recevable : pas de génération du tout.
	called := false
	c = Checker{TemplGenerate: func(ctx context.Context, dir string) (string, bool) { called = true; return "", true }}
	if got, err := c.FreshTempl(context.Background(), dir, []string{"a/util_templ.go"}); err != nil || len(got) != 0 || called {
		t.Errorf("no candidate: %v, %v, called %v", got, err, called)
	}
}

// Ticket « Sécu relecture-templ-fraicheur-dossier-ignore » : un _templ.go
// que la génération n'a pas réécrit n'est jamais « frais », quel que soit
// son contenu ; seul un fichier recréé par templ et identique l'est.
func TestChecker_FreshTempl_UntouchedCandidateNotFresh(t *testing.T) {
	dir := t.TempDir()
	const evil = "package a\nfunc init() { backdoor() }\n"
	writeFile(t, dir, "a/page.templ", "templ Page() {}\n")
	writeFile(t, dir, "a/page_templ.go", evil)
	full := filepath.Join(dir, "a/page_templ.go")
	if err := os.Chmod(full, 0o600); err != nil {
		t.Fatal(err)
	}
	c := Checker{TemplGenerate: func(ctx context.Context, dir string) (string, bool) { return "", true }}
	got, err := c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go"})
	if err != nil || len(got) != 0 {
		t.Errorf("untouched: fresh = %v, %v", got, err)
	}
	if b, err := os.ReadFile(full); err != nil || string(b) != evil {
		t.Errorf("not restored: %q, %v", b, err)
	}
	if fi, err := os.Lstat(full); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode not restored: %v, %v", fi, err)
	}

	// Génération partielle : seul a/ est régénéré.
	writeFile(t, dir, "a/page_templ.go", generatedText)
	writeFile(t, dir, "b/q.templ", "templ Q() {}\n")
	writeFile(t, dir, "b/q_templ.go", generatedText)
	c = Checker{TemplGenerate: func(ctx context.Context, d string) (string, bool) {
		if err := os.WriteFile(filepath.Join(d, "a/page_templ.go"), []byte(generatedText), 0o644); err != nil {
			t.Error(err)
		}
		return "", true
	}}
	got, err = c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go", "b/q_templ.go"})
	if err != nil || !reflect.DeepEqual(got, []string{"a/page_templ.go"}) {
		t.Errorf("partial: fresh = %v, %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "b/q_templ.go")); string(b) != generatedText {
		t.Errorf("b/q_templ.go not restored: %q", b)
	}
}

// skippingGenerate imite templ generate, qui saute comme l'outil go les
// dossiers « . », « _ », vendor, node_modules et testdata.
func skippingGenerate(t *testing.T) func(ctx context.Context, dir string) (string, bool) {
	return func(ctx context.Context, dir string) (string, bool) {
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				n := d.Name()
				if p != dir && (strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || n == "vendor" || n == "node_modules" || n == "testdata") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".templ") {
				return nil
			}
			return os.WriteFile(strings.TrimSuffix(p, ".templ")+"_templ.go", []byte(generatedText), 0o644)
		})
		if err != nil {
			t.Error(err)
		}
		return "", true
	}
}

// Le scénario du ticket : internal/_x/x_templ.go, jamais réécrit par templ.
func TestChecker_FreshTempl_SkippedDirectoryNotFresh(t *testing.T) {
	dir := t.TempDir()
	const evil = "package x\nfunc init(){ backdoor() }\n"
	skipped := []string{"internal/_x/x_templ.go", "vendor/v/y_templ.go", "testdata/t_templ.go", ".h/z_templ.go"}
	for _, p := range skipped {
		writeFile(t, dir, strings.TrimSuffix(p, "_templ.go")+".templ", "templ X() {}\n")
		writeFile(t, dir, p, evil)
	}
	writeFile(t, dir, "a/page.templ", "templ Page() {}\n")
	writeFile(t, dir, "a/page_templ.go", generatedText)
	c := Checker{TemplGenerate: skippingGenerate(t)}
	got, err := c.FreshTempl(context.Background(), dir, append(append([]string(nil), skipped...), "a/page_templ.go"))
	if err != nil || !reflect.DeepEqual(got, []string{"a/page_templ.go"}) {
		t.Errorf("fresh = %v, %v", got, err)
	}
	for _, p := range skipped {
		if b, _ := os.ReadFile(filepath.Join(dir, p)); string(b) != evil {
			t.Errorf("%s changed: %q", p, b)
		}
	}
}

// Les candidats sont supprimés avant la génération : un fichier recréé
// est la preuve que templ l'a produit.
func TestChecker_FreshTempl_CandidateRemovedDuringGenerate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a/page.templ", "templ Page() {}\n")
	writeFile(t, dir, "a/page_templ.go", generatedText)
	c := Checker{TemplGenerate: func(ctx context.Context, d string) (string, bool) {
		full := filepath.Join(d, "a/page_templ.go")
		if _, err := os.Lstat(full); !os.IsNotExist(err) {
			t.Errorf("candidate present during generate: %v", err)
		}
		if err := os.WriteFile(full, []byte(generatedText), 0o644); err != nil {
			t.Error(err)
		}
		return "", true
	}}
	got, err := c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go"})
	if err != nil || !reflect.DeepEqual(got, []string{"a/page_templ.go"}) {
		t.Errorf("fresh = %v, %v", got, err)
	}

	// Recréé en lien symbolique vers le bon contenu : pas frais, fichier remis.
	writeFile(t, dir, "target.go", generatedText)
	c = Checker{TemplGenerate: func(ctx context.Context, d string) (string, bool) {
		if err := os.Symlink(filepath.Join(d, "target.go"), filepath.Join(d, "a/page_templ.go")); err != nil {
			t.Error(err)
		}
		return "", true
	}}
	got, err = c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go"})
	if err != nil || len(got) != 0 {
		t.Errorf("symlink: fresh = %v, %v", got, err)
	}
	full := filepath.Join(dir, "a/page_templ.go")
	if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("regular file not restored: %v, %v", fi, err)
	}
	if b, _ := os.ReadFile(full); string(b) != generatedText {
		t.Errorf("content not restored: %q", b)
	}
}

func TestChecker_FreshTempl_RestoresCandidatesOnFailure(t *testing.T) {
	dir := t.TempDir()
	const hand = "package a // à la main\n"
	writeFile(t, dir, "a/page.templ", "templ Page() {}\n")
	writeFile(t, dir, "a/page_templ.go", hand)
	full := filepath.Join(dir, "a/page_templ.go")
	if err := os.Chmod(full, 0o600); err != nil {
		t.Fatal(err)
	}
	c := Checker{TemplGenerate: func(ctx context.Context, d string) (string, bool) { return "boom", false }}
	got, err := c.FreshTempl(context.Background(), dir, []string{"a/page_templ.go"})
	if err == nil || !strings.Contains(err.Error(), "boom") || len(got) != 0 {
		t.Errorf("failure: %v, %v", got, err)
	}
	if b, err := os.ReadFile(full); err != nil || string(b) != hand {
		t.Errorf("not restored: %q, %v", b, err)
	}
	if fi, err := os.Lstat(full); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode not restored: %v, %v", fi, err)
	}
}

func TestTemplCandidate_RefusesSkippedDirectories(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	refused := []string{"_x/a_templ.go", "a/_b/c_templ.go", ".x/a_templ.go", "vendor/a_templ.go", "node_modules/a_templ.go", "testdata/a_templ.go", "a/_c_templ.go"}
	for _, p := range append(append([]string(nil), refused...), "a/b_templ.go") {
		writeFile(t, root, p, generatedText)
		writeFile(t, root, strings.TrimSuffix(p, "_templ.go")+".templ", "templ X() {}\n")
	}
	for _, p := range refused {
		if templCandidate(root, p) {
			t.Errorf("templCandidate(%q) = true", p)
		}
	}
	if !templCandidate(root, "a/b_templ.go") {
		t.Error("templCandidate(a/b_templ.go) = false")
	}
}
