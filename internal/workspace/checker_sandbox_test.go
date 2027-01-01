package workspace

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

// SEC-17 : avec un bac à sable, chaque commande de la vérification y est
// enfermée — sans réseau, ~/.jarvis masqué, seuls la copie de travail, un
// dossier temporaire propre à la commande et le cache Go dédié en écriture.
func TestChecker_RunsInSandbox(t *testing.T) {
	fake := sandboxtest.New(t)
	cache := filepath.Join(t.TempDir(), "gocache")
	dir := newModule(t, map[string]string{"a/a_test.go": `package a

import (
	"os"
	"testing"
)

func TestEnv(t *testing.T) {
	t.Fatalf("GOCACHE=%s TMPDIR=%s GOFLAGS=%s", os.Getenv("GOCACHE"), os.Getenv("TMPDIR"), os.Getenv("GOFLAGS"))
}
`})
	c := Checker{Sandbox: fake.Sandbox, GoCache: cache}
	report, pass := c.Tests(context.Background(), dir, "./...")
	if pass {
		t.Fatalf("le test témoin devait échouer :\n%s", report)
	}
	if !strings.Contains(report, "GOCACHE="+cache+" ") {
		t.Errorf("cache Go dédié absent :\n%s", report)
	}
	if !strings.Contains(report, "-buildvcs=false") {
		t.Errorf("GOFLAGS sans -buildvcs=false :\n%s", report)
	}
	m := regexp.MustCompile(`TMPDIR=(\S+)`).FindStringSubmatch(report)
	if m == nil {
		t.Fatalf("TMPDIR absent :\n%s", report)
	}
	tmp := m[1]
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("dossier temporaire %s gardé après la commande", tmp)
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("appels du bac à sable = %d", len(calls))
	}
	a := calls[0]
	for _, seq := range [][]string{{"--unshare-net"}, {"--bind", dir, dir}, {"--bind", cache, cache}, {"--bind", tmp, tmp}, {"--chdir", dir}} {
		if !sandboxtest.Has(a, seq...) {
			t.Errorf("%q absent : %q", seq, a)
		}
	}
	home, _ := os.UserHomeDir()
	if fi, err := os.Stat(filepath.Join(home, ".jarvis")); err == nil && fi.IsDir() && !sandboxtest.Has(a, "--tmpfs", filepath.Join(home, ".jarvis")) {
		t.Errorf("~/.jarvis non masqué : %q", a)
	}
}

func TestChecker_ReportNamesSandbox(t *testing.T) {
	clean := newModule(t, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 1 }\n"})
	report, pass := (Checker{Sandbox: sandboxtest.New(t).Sandbox}).Checks(context.Background(), clean)
	if !pass || !strings.HasPrefix(report, "bac à sable : bubblewrap (sans réseau, ~/.jarvis masqué)") {
		t.Errorf("rapport avec bac à sable :\n%s", report)
	}
	report, pass = (Checker{}).Checks(context.Background(), clean)
	if !pass || !strings.HasPrefix(report, "bac à sable : aucun") {
		t.Errorf("rapport sans bac à sable :\n%s", report)
	}
}

// Sans bac à sable : ni dossier temporaire propre, ni -buildvcs=false.
func TestChecker_NoSandboxKeepsEnvironment(t *testing.T) {
	env := (Checker{}).env("")
	for _, kv := range env {
		if strings.Contains(kv, "buildvcs") {
			t.Errorf("sans bac à sable : %s", kv)
		}
	}
	env = (Checker{GoCache: "/c"}).env("")
	found := false
	for _, kv := range env {
		if kv == "GOCACHE=/c" {
			found = true
		}
		if strings.HasPrefix(kv, "GOCACHE=") && kv != "GOCACHE=/c" {
			t.Errorf("deux GOCACHE : %s", kv)
		}
	}
	if !found {
		t.Errorf("GoCache ignoré : %q", env)
	}
}

// Ticket « Sécu sandbox-evasion-gitdir-worktree » : le .git de la copie
// est remonté en lecture seule après le --bind de la copie — Jarvis lance
// git dessus hors du bac à sable.
func TestChecker_SandboxProtectsGitFile(t *testing.T) {
	dir := newModule(t, map[string]string{"a/a.go": "package a\n"})
	gitFile := filepath.Join(dir, ".git")
	os.WriteFile(gitFile, []byte("gitdir: /x\n"), 0o644)
	fake := sandboxtest.New(t)
	(Checker{Sandbox: fake.Sandbox}).Tests(context.Background(), dir, "./...")
	a := fake.Calls()[0]
	rw, ro := argIndex(a, "--bind", dir, dir), argIndex(a, "--ro-bind", gitFile, gitFile)
	if rw < 0 || ro < rw {
		t.Errorf("le .git de la copie n'est pas en lecture seule après la copie (bind=%d ro-bind=%d) : %q", rw, ro, a)
	}

	bare := newModule(t, map[string]string{"a/a.go": "package a\n"})
	fake = sandboxtest.New(t)
	(Checker{Sandbox: fake.Sandbox}).Tests(context.Background(), bare, "./...")
	if g := filepath.Join(bare, ".git"); argIndex(fake.Calls()[0], "--ro-bind", g, g) >= 0 {
		t.Errorf("--ro-bind d'un .git absent : %q", fake.Calls()[0])
	}
}

// Ticket « Sécu sandbox-claude-project-settings-copie » : le code d'un
// ticket ne dépose aucun réglage de projet de Claude Code dans sa copie —
// <copie>/.claude est créé vide puis remonté en lecture seule après le
// --bind de la copie ; un .claude en lien symbolique n'est jamais monté.
func TestChecker_SandboxProtectsClaudeDir(t *testing.T) {
	dir := newModule(t, map[string]string{"a/a.go": "package a\n"})
	fake := sandboxtest.New(t)
	(Checker{Sandbox: fake.Sandbox}).Tests(context.Background(), dir, "./...")
	claudeDir := filepath.Join(dir, ".claude")
	fi, err := os.Lstat(claudeDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("%s pas créé en dossier : %v", claudeDir, err)
	}
	if entries, _ := os.ReadDir(claudeDir); len(entries) != 0 {
		t.Errorf("%s pas vide : %v", claudeDir, entries)
	}
	a := fake.Calls()[0]
	rw, ro := argIndex(a, "--bind", dir, dir), argIndex(a, "--ro-bind", claudeDir, claudeDir)
	if rw < 0 || ro < rw {
		t.Errorf("<copie>/.claude n'est pas en lecture seule après la copie (bind=%d ro-bind=%d) : %q", rw, ro, a)
	}

	linked := newModule(t, map[string]string{"a/a.go": "package a\n"})
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(linked, ".claude")); err != nil {
		t.Fatal(err)
	}
	fake = sandboxtest.New(t)
	report, pass := (Checker{Sandbox: fake.Sandbox}).Tests(context.Background(), linked, "./...")
	if pass {
		t.Errorf("un .claude en lien symbolique doit faire échouer la vérification :\n%s", report)
	}
	if n := len(fake.Calls()); n != 0 {
		t.Errorf("commande lancée malgré un .claude en lien (%d appels) : %q", n, fake.Calls())
	}
}

// argIndex : position de « flag a b » dans args (-1 : absent).
func argIndex(args []string, flag, a, b string) int {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == flag && args[i+1] == a && args[i+2] == b {
			return i
		}
	}
	return -1
}
