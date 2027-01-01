package claudecode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

// Ticket « Sécu sandbox-claude-project-settings-copie » : le code d'un
// ticket peut déposer des réglages de projet de Claude Code dans sa copie
// (.claude/settings.json : env ANTHROPIC_BASE_URL, apiKeyHelper,
// permissions…). Aucune session ne démarre sur un tel dossier.

func TestRefuseProjectSettings(t *testing.T) {
	if err := refuseProjectSettings(t.TempDir()); err != nil {
		t.Errorf("empty dir: %v", err)
	}
	empty := t.TempDir()
	os.Mkdir(filepath.Join(empty, ".claude"), 0o755)
	if err := refuseProjectSettings(empty); err != nil {
		t.Errorf("empty .claude dir: %v", err)
	}
	for _, c := range []struct {
		name  string
		setup func(dir string)
		rel   string
	}{
		{"settings", func(d string) { writeIn(d, ".claude/settings.json") }, ".claude/settings.json"},
		{"local", func(d string) { writeIn(d, ".claude/settings.local.json") }, ".claude/settings.local.json"},
		{"agents", func(d string) { writeIn(d, ".claude/agents/x.md") }, ".claude"},
		{"file", func(d string) { os.WriteFile(filepath.Join(d, ".claude"), []byte("x"), 0o644) }, ".claude"},
		{"symlink", func(d string) { os.Symlink(t.TempDir(), filepath.Join(d, ".claude")) }, ".claude"},
		{"mcp", func(d string) { writeIn(d, ".mcp.json") }, ".mcp.json"},
		{"local md", func(d string) { writeIn(d, "CLAUDE.local.md") }, "CLAUDE.local.md"},
	} {
		dir := t.TempDir()
		c.setup(dir)
		err := refuseProjectSettings(dir)
		if !errors.Is(err, ErrProjectSettings) {
			t.Errorf("%s: err = %v, want ErrProjectSettings", c.name, err)
			continue
		}
		if !strings.Contains(err.Error(), c.rel) {
			t.Errorf("%s: err = %v, want it to name %s", c.name, err, c.rel)
		}
	}
}

func writeIn(dir, rel string) {
	p := filepath.Join(dir, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://x"}}`), 0o644)
}

// Reproduction de la faille : avant le correctif, la session démarrait sur
// la copie piégée (et Claude Code y chargeait les réglages de projet).
func TestCLI_RunRefusesProjectSettings(t *testing.T) {
	for _, sandboxed := range []bool{false, true} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		dir := t.TempDir()
		writeIn(dir, ".claude/settings.json")
		witness := filepath.Join(t.TempDir(), "ran")
		fake := sandboxtest.New(t)
		cli := CLI{Binary: okClaude(t, witness), Sandbox: fake.Sandbox, GoCache: filepath.Join(t.TempDir(), "c")}
		_, err := cli.Run(context.Background(), Request{Dir: dir, Prompt: "x", Edit: true, Sandboxed: sandboxed}, noStep)
		if !errors.Is(err, ErrProjectSettings) {
			t.Errorf("sandboxed=%v: err = %v, want ErrProjectSettings", sandboxed, err)
		}
		if _, err := os.Stat(witness); !os.IsNotExist(err) {
			t.Errorf("sandboxed=%v: claude was launched on a copy with project settings", sandboxed)
		}
	}
}

// En développement, <copie>/.claude est créé vide et monté en lecture
// seule après la copie : ni le code du ticket ni Claude piégé n'y écrivent.
func TestCLI_SandboxedEdit_ProtectsProjectClaudeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := t.TempDir()
	setup, err := CLI{GoCache: filepath.Join(t.TempDir(), "c")}.sandboxPolicy(Request{Dir: dir, Edit: true})
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Finish(context.Background())
	claudeDir := filepath.Join(dir, ".claude")
	if fi, err := os.Lstat(claudeDir); err != nil || !fi.IsDir() {
		t.Fatalf(".claude not created as a directory: %v", err)
	}
	if !slices.Contains(setup.Policy.Protect, claudeDir) {
		t.Errorf("Protect = %v, want %s", setup.Policy.Protect, claudeDir)
	}
	for _, rel := range []string{".claude/settings.json", ".claude/settings.local.json"} {
		if effectivelyWritable(setup.Policy, filepath.Join(dir, rel)) {
			t.Errorf("%s writable in the sandbox", rel)
		}
	}
	if !effectivelyWritable(setup.Policy, filepath.Join(dir, "a.go")) {
		t.Error("the working copy is no longer writable")
	}

	// Avec le vrai ordre des montages (faux bwrap) : le --ro-bind vient
	// après le --bind de la copie.
	fake := sandboxtest.New(t)
	cli := CLI{Binary: okClaude(t, filepath.Join(t.TempDir(), "env")), Sandbox: fake.Sandbox, GoCache: filepath.Join(t.TempDir(), "c")}
	dir2 := t.TempDir()
	if _, err := cli.Run(context.Background(), Request{Dir: dir2, Prompt: "x", Edit: true, Sandboxed: true}, noStep); err != nil {
		t.Fatal(err)
	}
	a := fake.Calls()[0]
	abs, _ := filepath.Abs(dir2)
	bind, ro := -1, -1
	for i := 0; i+2 < len(a); i++ {
		if a[i] == "--bind" && a[i+1] == abs && a[i+2] == abs {
			bind = i
		}
		if a[i] == "--ro-bind" && a[i+1] == filepath.Join(abs, ".claude") {
			ro = i
		}
	}
	if bind < 0 || ro < bind {
		t.Errorf("--ro-bind %s/.claude not after --bind of the copy: %q", abs, a)
	}
}

func TestEnsureProtectedDir_RefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	os.Symlink(t.TempDir(), filepath.Join(dir, ".claude"))
	if _, err := ensureProtectedDir(dir); err == nil {
		t.Error("symlinked .claude accepted")
	}
}
