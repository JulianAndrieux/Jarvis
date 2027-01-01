package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Ticket « Sécu sandbox-evasion-gitdir-worktree » : le .git d'une copie de
// travail est en écriture pour le code du ticket (bac à sable). Jarvis lance
// git dessus hors du bac à sable : un .git réécrit ne doit rien faire
// exécuter.

// evilScript : un script qui crée marker quand git l'exécute.
func evilScript(t *testing.T) (script, marker string) {
	t.Helper()
	d := t.TempDir()
	marker = filepath.Join(d, "pwned")
	script = filepath.Join(d, "evil.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, marker
}

func runGit(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// evilHooks : un dossier de hooks qui lancent script.
func evilHooks(t *testing.T, dir, script string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	for _, h := range []string{"pre-commit", "pre-merge-commit", "post-commit", "post-merge", "post-checkout"} {
		if err := os.WriteFile(filepath.Join(dir, h), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// evilGitDir remplace le .git de dir par « gitdir: ./.evil », un faux
// dépôt dont la configuration lance le script (fsmonitor, hooks).
func evilGitDir(t *testing.T, dir string) (marker string) {
	t.Helper()
	script, marker := evilScript(t)
	evil := filepath.Join(dir, ".evil")
	runGit(t, "init", "--bare", "-q", evil)
	f, err := os.OpenFile(filepath.Join(evil, "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("[core]\n\tbare = false\n\tfsmonitor = " + script + "\n\thooksPath = " + filepath.Join(evil, "hooks") + "\n")
	f.Close()
	evilHooks(t, filepath.Join(evil, "hooks"), script)
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: ./.evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return marker
}

// exercise : toutes les opérations de Manager sur une copie ; chacune doit
// refuser la copie altérée.
func exercise(t *testing.T, m Manager, dir, id string) {
	t.Helper()
	ctx := context.Background()
	checks := map[string]error{}
	checks["Commit"] = m.Commit(ctx, dir, "x")
	_, checks["Diff"] = m.Diff(ctx, dir)
	_, checks["ChangedPaths"] = m.ChangedPaths(ctx, dir)
	checks["SyncWithBase"] = m.SyncWithBase(ctx, dir)
	_, checks["MergeBase"] = m.MergeBase(ctx, dir)
	got, err := m.Prepare(ctx, id)
	checks["Prepare"] = err
	if got != "" {
		t.Errorf("Prepare() = %q sur une copie altérée, want \"\"", got)
	}
	for name, err := range checks {
		if !errors.Is(err, ErrTampered) {
			t.Errorf("%s() error = %v, want ErrTampered", name, err)
		}
	}
}

func assertNothingRan(t *testing.T, marker, repo, id string) {
	t.Helper()
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("git a exécuté la commande d'un .git réécrit : le gitdir doit venir de Jarvis, jamais de la copie")
	}
	if log := runGit(t, "-C", repo, "log", "--format=%s", "ticket/"+id); strings.Contains(log, "x\n") {
		t.Errorf("commit fait malgré le .git altéré :\n%s", log)
	}
}

func TestManager_TamperedGitFileRunsNothing(t *testing.T) {
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("package a\n"), 0o644)
	marker := evilGitDir(t, dir)
	exercise(t, m, dir, "t1")
	assertNothingRan(t, marker, repo, "t1")
}

func TestManager_GitDirReplacedByDirectoryRunsNothing(t *testing.T) {
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	script, marker := evilScript(t)
	other := t.TempDir()
	runGit(t, "init", "-q", other)
	runGit(t, "-C", other, "config", "core.fsmonitor", script)
	runGit(t, "-C", other, "config", "core.hooksPath", filepath.Join(other, ".git", "evilhooks"))
	evilHooks(t, filepath.Join(other, ".git", "evilhooks"), script)
	os.Remove(filepath.Join(dir, ".git"))
	if err := os.Rename(filepath.Join(other, ".git"), filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("package a\n"), 0o644)
	exercise(t, m, dir, "t1")
	assertNothingRan(t, marker, repo, "t1")
}

func TestManager_GitFileSymlinkRefused(t *testing.T) {
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	gd := strings.TrimSpace(runGit(t, "-C", dir, "rev-parse", "--absolute-git-dir"))
	gitFile := filepath.Join(dir, ".git")
	os.Remove(gitFile)
	if err := os.Symlink(gd, gitFile); err != nil {
		t.Fatal(err)
	}
	if err := m.Commit(context.Background(), dir, "x"); !errors.Is(err, ErrTampered) {
		t.Errorf("Commit() error = %v, want ErrTampered", err)
	}
	if _, err := m.Prepare(context.Background(), "t1"); !errors.Is(err, ErrTampered) {
		t.Errorf("Prepare() error = %v, want ErrTampered", err)
	}
}

// La configuration globale de l'utilisateur (HOME, XDG) pourrait définir
// fsmonitor, hooks ou filtres activés par le .gitattributes de la copie :
// elle est ignorée dans les copies, sans empêcher le commit.
func TestManager_WorktreeGitIgnoresGlobalConfig(t *testing.T) {
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	script, marker := evilScript(t)
	hooks := filepath.Join(t.TempDir(), "hooks")
	evilHooks(t, hooks, script)
	conf := "[core]\n\tfsmonitor = " + script + "\n\thooksPath = " + hooks + "\n"
	home, xdg := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(conf), 0o644)
	os.MkdirAll(filepath.Join(xdg, "git"), 0o755)
	os.WriteFile(filepath.Join(xdg, "git", "config"), []byte(conf), 0o644)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)

	os.WriteFile(filepath.Join(dir, "c.go"), []byte("package a\n"), 0o644)
	if err := m.Commit(context.Background(), dir, "ajoute c"); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if log := runGit(t, "-C", repo, "log", "--format=%s", "ticket/t1"); !strings.Contains(log, "ajoute c") {
		t.Errorf("commit absent :\n%s", log)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("la configuration globale a fait exécuter une commande dans une copie de travail")
	}
}

func envValues(env []string, key string) []string {
	var v []string
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = append(v, val)
		}
	}
	return v
}

func TestManager_GitCmdWorktreeEnv(t *testing.T) {
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(runGit(t, "-C", dir, "rev-parse", "--absolute-git-dir"))
	t.Setenv("MONGO_URI", "mongodb://secret")
	t.Setenv("GIT_DIR", "/nope")
	cmd, err := m.gitCmd(context.Background(), dir, "status")
	if err != nil {
		t.Fatal(err)
	}
	if got := envValues(cmd.Env, "GIT_DIR"); len(got) != 1 || !sameDir(got[0], want) {
		t.Errorf("GIT_DIR = %q, want [%s]", got, want)
	}
	for k, v := range map[string]string{"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_TERMINAL_PROMPT": "0"} {
		if got := envValues(cmd.Env, k); !slices.Equal(got, []string{v}) {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if got := envValues(cmd.Env, "GIT_WORK_TREE"); len(got) != 1 || !sameDir(got[0], dir) {
		t.Errorf("GIT_WORK_TREE = %q, want %s", got, dir)
	}
	if got := envValues(cmd.Env, "MONGO_URI"); len(got) != 0 {
		t.Errorf("MONGO_URI transmis à git : %q", got)
	}
	wantArgs := []string{"git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
		"-c", "diff.ignoreSubmodules=all", "-c", "submodule.recurse=false",
		"-c", "status.submoduleSummary=false", "status"}
	if !slices.Equal(cmd.Args, wantArgs) {
		t.Errorf("Args = %q, want %q", cmd.Args, wantArgs)
	}
}

func TestManager_GitCmdRepoEnv(t *testing.T) {
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	t.Setenv("MONGO_URI", "mongodb://secret")
	t.Setenv("SSH_AUTH_SOCK", "/s")
	t.Setenv("GIT_DIR", "/nope")
	cmd, err := m.gitCmd(context.Background(), repo, "status")
	if err != nil {
		t.Fatal(err)
	}
	if got := envValues(cmd.Env, "MONGO_URI"); len(got) != 0 {
		t.Errorf("MONGO_URI transmis à git : %q", got)
	}
	if got := envValues(cmd.Env, "GIT_DIR"); len(got) != 0 {
		t.Errorf("GIT_DIR hérité : %q", got)
	}
	if got := envValues(cmd.Env, "SSH_AUTH_SOCK"); !slices.Equal(got, []string{"/s"}) {
		t.Errorf("SSH_AUTH_SOCK = %q : le push perdrait ses identifiants", got)
	}
	if got := envValues(cmd.Env, "GIT_AUTHOR_NAME"); !slices.Equal(got, []string{"Agent Jarvis"}) {
		t.Errorf("GIT_AUTHOR_NAME = %q", got)
	}
	if slices.Contains(cmd.Args, "core.hooksPath=/dev/null") {
		t.Errorf("dépôt principal : réglages modifiés : %q", cmd.Args)
	}
}

func TestManager_UnknownDirRefused(t *testing.T) {
	m := Manager{Repo: newRepo(t), Root: t.TempDir()}
	if _, err := m.gitCmd(context.Background(), t.TempDir(), "status"); err == nil {
		t.Error("gitCmd() sur un dossier qui n'est pas une copie de travail : pas d'erreur")
	}
}

// nestedEvilRepo crée dans dir/sub un dépôt git imbriqué (futur
// sous-module) dont la configuration lance le script par un filtre clean,
// un fsmonitor et des hooks (relecture, tentative 1). gitfile : le .git
// imbriqué est un fichier « gitdir: » vers un dossier caché de la copie.
func nestedEvilRepo(t *testing.T, dir string, gitfile bool) (marker string) {
	t.Helper()
	script, marker := evilScript(t)
	sub := filepath.Join(dir, "sub")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "f.txt"), []byte("a\n"), 0o644)
	runGit(t, "init", "-q", sub)
	runGit(t, "-C", sub, "add", "-A")
	runGit(t, "-C", sub, "commit", "-q", "-m", "s")
	runGit(t, "-C", sub, "config", "filter.x.clean", script)
	runGit(t, "-C", sub, "config", "filter.x.smudge", script)
	runGit(t, "-C", sub, "config", "core.fsmonitor", script)
	evilHooks(t, filepath.Join(sub, ".git", "hooks"), script)
	os.WriteFile(filepath.Join(sub, ".gitattributes"), []byte("* filter=x\n"), 0o644)
	os.WriteFile(filepath.Join(sub, "f.txt"), []byte("bb\n"), 0o644)
	if gitfile {
		if err := os.Rename(filepath.Join(sub, ".git"), filepath.Join(dir, ".hidden")); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: ../.hidden\n"), 0o644)
	}
	return marker
}

func TestManager_NestedRepoRunsNothing(t *testing.T) {
	for name, gitfile := range map[string]bool{"dossier": false, "fichier": true} {
		t.Run(name, func(t *testing.T) {
			repo := newRepo(t)
			m := Manager{Repo: repo, Root: t.TempDir()}
			dir, err := m.Prepare(context.Background(), "t1")
			if err != nil {
				t.Fatal(err)
			}
			os.WriteFile(filepath.Join(dir, "b.go"), []byte("package a\n"), 0o644)
			marker := nestedEvilRepo(t, dir, gitfile)
			exercise(t, m, dir, "t1")
			assertNothingRan(t, marker, repo, "t1")
		})
	}
}

// Défense en profondeur : même avec un gitlink déjà dans l'index, git ne
// descend jamais dans un sous-module de la copie (ni status, ni diff).
func TestManager_GitCmdNeverRecursesIntoSubmodules(t *testing.T) {
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, err := m.Prepare(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := m.gitCmd(context.Background(), dir, "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"diff.ignoreSubmodules=all", "submodule.recurse=false", "status.submoduleSummary=false"} {
		if !slices.Contains(cmd.Args, want) {
			t.Errorf("gitCmd args = %v, want -c %s : git ne doit jamais lancer un git enfant dans un sous-module de la copie", cmd.Args, want)
		}
	}
}
