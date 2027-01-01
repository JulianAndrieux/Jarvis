package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ticket « Sécu relecture-diff-masque-par-gitattributes » : un
// .gitattributes écrit par le code du ticket ne cache jamais le contenu
// d'un fichier au relecteur ni à l'humain.
func prepareDeployFile(t *testing.T) (Manager, string) {
	t.Helper()
	repo := newRepo(t)
	os.MkdirAll(filepath.Join(repo, "internal", "deploy"), 0o755)
	commitFile(t, repo, "internal/deploy/x.go", "package deploy\n\nfunc Old() {}\n", "deploy")
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func assertCodeVisible(t *testing.T, diff string) {
	t.Helper()
	for _, want := range []string{
		"diff --git a/internal/deploy/x.go b/internal/deploy/x.go",
		"@@", "-func Old() {}", "+func New() {}",
	} {
		if !strings.Contains(diff, want) {
			t.Errorf("diff does not contain %q:\n%s", want, diff)
		}
	}
	if strings.Contains(diff, "Binary files") {
		t.Errorf("diff hides the file as binary:\n%s", diff)
	}
}

func TestManager_DiffIgnoresGitattributes(t *testing.T) {
	cases := []struct{ name, file, attrs string }{
		{"-diff", ".gitattributes", "internal/deploy/** -diff\n"},
		{"binary", ".gitattributes", "*.go binary\n"},
		{"-text -diff", ".gitattributes", "* -text -diff\n"},
		{"sous-dossier", "internal/deploy/.gitattributes", "x.go -diff\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, dir := prepareDeployFile(t)
			os.WriteFile(filepath.Join(dir, c.file), []byte(c.attrs), 0o644)
			os.WriteFile(filepath.Join(dir, "internal", "deploy", "x.go"), []byte("package deploy\n\nfunc New() {}\n"), 0o644)
			diff, err := m.Diff(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			assertCodeVisible(t, diff)
		})
	}
}

func TestManager_DiffIgnoresTextconv(t *testing.T) {
	m, dir := prepareDeployFile(t)
	gitIn(t, m.Repo, "config", "diff.hide.textconv", "true")
	os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("*.go diff=hide\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "internal", "deploy", "x.go"), []byte("package deploy\n\nfunc New() {}\n"), 0o644)
	diff, err := m.Diff(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	assertCodeVisible(t, diff)
}

func TestManager_DiffStillShowsRealBinary(t *testing.T) {
	m, dir := prepareDeployFile(t)
	os.WriteFile(filepath.Join(dir, "img.bin"), []byte("a\x00b\x00c\n"), 0o644)
	diff, err := m.Diff(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "diff --git a/img.bin b/img.bin") {
		t.Errorf("binary file missing from diff:\n%s", diff)
	}
}
