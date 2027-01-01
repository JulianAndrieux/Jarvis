package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ticket « Sécu deploy-toctou » : le déploiement note le commit exact de
// la copie, exige qu'elle soit propre, puis vérifie et compile des exports
// de ce commit, jamais la copie elle-même.

func TestManager_HeadIsCopyCommit(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, dir, "a.go", "package a // t1\n", "ticket")
	got, err := m.Head(ctx, dir)
	if err != nil {
		t.Fatalf("Head() = %v", err)
	}
	if want := gitIn(t, dir, "rev-parse", "HEAD"); got != want {
		t.Errorf("Head() = %q, want %q", got, want)
	}
}

func TestManager_WorkClean(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	if err := m.WorkClean(ctx, dir); err != nil {
		t.Fatalf("clean copy: WorkClean() = %v", err)
	}
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a // non commité\n"), 0o644)
	if err := m.WorkClean(ctx, dir); err == nil || !strings.Contains(err.Error(), "a.go") {
		t.Errorf("modified tracked file: WorkClean() = %v, want an error naming a.go", err)
	}
	gitIn(t, dir, "checkout", "--", "a.go")
	os.WriteFile(filepath.Join(dir, "x.go"), []byte("package a\n"), 0o644)
	if err := m.WorkClean(ctx, dir); err == nil || !strings.Contains(err.Error(), "x.go") {
		t.Errorf("untracked file: WorkClean() = %v, want an error naming x.go", err)
	}
}

func worktreeCount(t *testing.T, repo string) int {
	return strings.Count(gitIn(t, repo, "worktree", "list", "--porcelain"), "worktree ")
}

func TestManager_ExportIsPristineCommit(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	commitFile(t, dir, "a.go", "v1", "ticket")
	c, err := m.Head(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("v2"), 0o644)
	os.WriteFile(filepath.Join(dir, "x.go"), []byte("package a\n"), 0o644)

	e, release, err := m.Export(ctx, c)
	if err != nil {
		t.Fatalf("Export() = %v", err)
	}
	if e == dir || !strings.HasPrefix(e, m.Root+string(filepath.Separator)) {
		t.Errorf("export dir = %q, want a new dir under %q", e, m.Root)
	}
	if b, _ := os.ReadFile(filepath.Join(e, "a.go")); string(b) != "v1" {
		t.Errorf("a.go in export = %q, want the committed v1", b)
	}
	if _, err := os.Stat(filepath.Join(e, "x.go")); err == nil {
		t.Error("untracked x.go copied into the export")
	}
	if got := gitIn(t, e, "rev-parse", "HEAD"); got != c {
		t.Errorf("export HEAD = %s, want %s", got, c)
	}
	// Un test a pu rendre un dossier non inscriptible : release nettoie.
	os.MkdirAll(filepath.Join(e, "ro", "sub"), 0o755)
	os.WriteFile(filepath.Join(e, "ro", "sub", "f"), []byte("x"), 0o644)
	os.Chmod(filepath.Join(e, "ro"), 0o500)

	release()
	if _, err := os.Stat(e); err == nil {
		t.Errorf("export %s left behind", e)
	}
	if strings.Contains(gitIn(t, repo, "worktree", "list", "--porcelain"), e) {
		t.Error("export still listed by git worktree list")
	}
}

func TestManager_ExportRejectsNonHash(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	before := worktreeCount(t, repo)
	for _, c := range []string{"", "main", "--orphan", "HEAD", strings.Repeat("g", 40)} {
		if _, _, err := m.Export(ctx, c); err == nil {
			t.Errorf("Export(%q) = nil, want a refusal", c)
		}
	}
	if got := worktreeCount(t, repo); got != before {
		t.Errorf("worktrees = %d, want %d", got, before)
	}
}

// La branche a bougé après le contrôle : main n'avance pas.
func TestManager_PromoteRefusesMovedBranch(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	commitFile(t, dir, "ticket.go", "package a\n", "ticket")
	if err := m.SyncWithBase(ctx, dir); err != nil {
		t.Fatal(err)
	}
	c, _ := m.Head(ctx, dir)
	commitFile(t, dir, "plus.go", "package a\n", "après le contrôle")
	before := gitIn(t, repo, "rev-parse", "main")
	if _, err := m.Promote(ctx, "t1", c); err == nil {
		t.Error("Promote() = nil, want a refusal: the branch moved since the check")
	}
	if got := gitIn(t, repo, "rev-parse", "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

func TestManager_PromoteRejectsNonHash(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")
	commitFile(t, dir, "ticket.go", "package a\n", "ticket")
	if _, err := m.Promote(ctx, "t1", "ticket/t1"); err == nil {
		t.Error("Promote() with a ref name = nil, want a refusal")
	}
}
