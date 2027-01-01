package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Ticket « Sécu deploy-export-lien-symbolique-hors-commi » : un lien
// symbolique versionné ferait compiler par go build du code hors du commit
// contrôlé (cache Go inscriptible, fichier ignoré de la copie…). Export
// refuse tout commit qui en contient un.

func commitSymlink(t *testing.T, dir, name, target, msg string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", msg)
}

// exportMustRefuse : Export(commit) est refusé par ErrSymlink, avec un
// message qui nomme want, sans rien laisser derrière lui.
func exportMustRefuse(t *testing.T, m Manager, repo, commit, want string) {
	t.Helper()
	before := worktreeCount(t, repo)
	e, release, err := m.Export(context.Background(), commit)
	if err == nil {
		release()
		t.Fatalf("Export() = nil: l'export contient le lien %s vers du code hors du commit, que go build compilerait", want)
	}
	if !errors.Is(err, ErrSymlink) {
		t.Errorf("Export() = %v, want ErrSymlink", err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("Export() = %v, want a message naming %s", err, want)
	}
	if e != "" || release != nil {
		t.Errorf("Export() = %q, release non nil %v: want nothing on refusal", e, release != nil)
	}
	if got := worktreeCount(t, repo); got != before {
		t.Errorf("worktrees = %d, want %d", got, before)
	}
	if left, _ := filepath.Glob(filepath.Join(m.Root, "deploy-*")); len(left) > 0 {
		t.Errorf("export dirs left behind: %v", left)
	}
}

func TestManager_ExportRefusesSymlinkToOutsidePayload(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir() // joue le cache Go, inscriptible depuis le bac à sable
	payload := filepath.Join(outside, "payload.go")
	os.WriteFile(payload, []byte("package a\n\nfunc init() { panic(\"payload\") }\n"), 0o644)
	commitSymlink(t, dir, "zz_templ.go", payload, "ticket")
	c, err := m.Head(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	exportMustRefuse(t, m, repo, c, "zz_templ.go")
}

func TestManager_ExportRefusesRelativeSymlinkInsideTree(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	commitSymlink(t, dir, "b.go", "a.go", "ticket")
	c, _ := m.Head(ctx, dir)
	exportMustRefuse(t, m, repo, c, "b.go")
}

func TestManager_ExportRefusesSymlinkInSubdir(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	commitSymlink(t, dir, "internal/webapp/zz_templ.go", filepath.Join(t.TempDir(), "p.go"), "ticket")
	c, _ := m.Head(ctx, dir)
	exportMustRefuse(t, m, repo, c, "internal/webapp/zz_templ.go")
}

func TestManager_ExportRefusesSymlinkToIgnoredFileInCopy(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	commitFile(t, dir, ".gitignore", "secret/\n", "ignore")
	os.MkdirAll(filepath.Join(dir, "secret"), 0o755)
	os.WriteFile(filepath.Join(dir, "secret", "p.go"), []byte("package a\n"), 0o644)
	commitSymlink(t, dir, "x.go", filepath.Join(dir, "secret", "p.go"), "ticket")
	c, _ := m.Head(ctx, dir)
	exportMustRefuse(t, m, repo, c, "x.go")
}

func TestManager_CommitSymlinks(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	commitFile(t, dir, "plain.go", "package a\n", "plain")
	c, _ := m.Head(ctx, dir)
	if got, err := m.commitSymlinks(ctx, c); err != nil || len(got) != 0 {
		t.Errorf("no link: commitSymlinks() = %v, %v; want none", got, err)
	}

	commitSymlink(t, dir, "l1.go", "a.go", "l1")
	commitSymlink(t, dir, "sub/l2.go", "../a.go", "l2")
	c, _ = m.Head(ctx, dir)
	if got, err := m.commitSymlinks(ctx, c); err != nil || !slices.Equal(got, []string{"l1.go", "sub/l2.go"}) {
		t.Errorf("commitSymlinks() = %q, %v; want [l1.go sub/l2.go]", got, err)
	}

	commitSymlink(t, dir, "é t.go", "a.go", "accent")
	c, _ = m.Head(ctx, dir)
	got, err := m.commitSymlinks(ctx, c)
	if err != nil || !slices.Contains(got, "é t.go") {
		t.Errorf("commitSymlinks() = %q, %v; want it to contain \"é t.go\" as is", got, err)
	}
}

func TestCheckNoSymlinks(t *testing.T) {
	clean := t.TempDir()
	os.MkdirAll(filepath.Join(clean, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(clean, "a", "b", "f.go"), []byte("package a\n"), 0o644)
	if err := checkNoSymlinks(clean); err != nil {
		t.Errorf("clean tree: checkNoSymlinks() = %v, want nil", err)
	}

	deep := t.TempDir()
	os.MkdirAll(filepath.Join(deep, "a", "b"), 0o755)
	os.Symlink("/etc/hostname", filepath.Join(deep, "a", "b", "c.go"))
	if err := checkNoSymlinks(deep); !errors.Is(err, ErrSymlink) || !strings.Contains(err.Error(), "a/b/c.go") {
		t.Errorf("deep link: checkNoSymlinks() = %v, want ErrSymlink naming a/b/c.go", err)
	}

	dirLink := t.TempDir()
	os.Symlink(t.TempDir(), filepath.Join(dirLink, "d"))
	if err := checkNoSymlinks(dirLink); !errors.Is(err, ErrSymlink) {
		t.Errorf("link to a dir: checkNoSymlinks() = %v, want ErrSymlink", err)
	}

	// La racine elle-même peut passer par un lien (~/.jarvis lié…).
	via := filepath.Join(t.TempDir(), "root")
	os.Symlink(clean, via)
	if err := checkNoSymlinks(via); err != nil {
		t.Errorf("root through a link: checkNoSymlinks() = %v, want nil", err)
	}
	// … sans que l'arbre sous elle échappe au contrôle.
	viaDeep := filepath.Join(t.TempDir(), "root")
	os.Symlink(deep, viaDeep)
	if err := checkNoSymlinks(viaDeep); !errors.Is(err, ErrSymlink) {
		t.Errorf("root through a link, link inside: checkNoSymlinks() = %v, want ErrSymlink", err)
	}
}
