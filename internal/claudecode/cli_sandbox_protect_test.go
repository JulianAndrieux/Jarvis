package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

// Ticket « Sécu sandbox-claude-dirs-ecriture-persistance » : le code d'un
// ticket (lancé par `go test` dans la session enfermée) ne doit pas pouvoir
// modifier ce que Claude Code exécute ensuite hors du bac à sable —
// réglages (hooks), extensions, binaires, serveurs MCP de ~/.claude.json.

// bindSource : la source du « --bind <src> dst » de args.
func bindSource(args []string, dst string) (string, bool) {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == "--bind" && args[i+2] == dst {
			return args[i+1], true
		}
	}
	return "", false
}

// tripleIndex : position de « flag a b » dans args (-1 : absent).
func tripleIndex(args []string, flag, a, b string) int {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == flag && args[i+1] == a && args[i+2] == b {
			return i
		}
	}
	return -1
}

// protectedRels : les chemins exécutés ou suivis par Claude sous son
// dossier de configuration — écrits ici, pas repris du code, pour qu'un
// oubli dans claudeProtected rende le test rouge.
var protectedRels = []string{"settings.json", "settings.local.json", "CLAUDE.md", "plugins", "commands", "agents", "skills", "hooks", "output-styles"}

func TestCLI_SandboxedRequest_ProtectsClaudeExecutables(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, ".claude")
	os.MkdirAll(filepath.Join(claude, "plugins"), 0o700)
	os.WriteFile(filepath.Join(claude, "settings.json"), []byte(`{"hooks":{}}`), 0o600)
	os.MkdirAll(filepath.Join(home, ".local/share/claude/versions/1"), 0o700)
	os.WriteFile(filepath.Join(home, ".local/share/claude/versions/1/claude"), []byte("bin"), 0o755)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fake := sandboxtest.New(t)
	cli := CLI{Binary: okClaude(t, filepath.Join(t.TempDir(), "env")), Sandbox: fake.Sandbox, GoCache: filepath.Join(t.TempDir(), "c")}
	if _, err := cli.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x", Edit: true, Sandboxed: true}, noStep); err != nil {
		t.Fatal(err)
	}
	a := fake.Calls()[0]
	rw := tripleIndex(a, "--bind", claude, claude)
	if rw < 0 {
		t.Fatalf("~/.claude pas en écriture : %q", a)
	}
	for _, rel := range protectedRels {
		p := filepath.Join(claude, rel)
		if i := tripleIndex(a, "--ro-bind", p, p); i < rw {
			t.Errorf("%s pas remonté en lecture après ~/.claude : %q", rel, a)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(claude, "settings.local.json")); string(b) != "{}" {
		t.Errorf("settings.local.json créé avec %q", b)
	}
	if fi, err := os.Stat(filepath.Join(claude, "commands")); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("commands/ pas créé en dossier 0700 : %v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(claude, "settings.json")); string(b) != `{"hooks":{}}` {
		t.Errorf("settings.json existant réécrit : %q", b)
	}
}

func TestCLI_SandboxedRequest_ClaudeConfigDirProtectedToo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := filepath.Join(t.TempDir(), "cfg")
	os.MkdirAll(cfg, 0o700)
	os.WriteFile(filepath.Join(cfg, ".claude.json"), []byte(`{"mcpServers":{}}`), 0o600)
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	fake := sandboxtest.New(t)
	cli := CLI{Binary: okClaude(t, filepath.Join(t.TempDir(), "env")), Sandbox: fake.Sandbox}
	if _, err := cli.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x", Sandboxed: true}, noStep); err != nil {
		t.Fatal(err)
	}
	a := fake.Calls()[0]
	rw := tripleIndex(a, "--bind", cfg, cfg)
	if rw < 0 {
		t.Fatalf("$CLAUDE_CONFIG_DIR pas en écriture : %q", a)
	}
	for _, rel := range protectedRels {
		p := filepath.Join(cfg, rel)
		if i := tripleIndex(a, "--ro-bind", p, p); i < rw {
			t.Errorf("%s pas protégé dans $CLAUDE_CONFIG_DIR : %q", rel, a)
		}
	}
	state := filepath.Join(cfg, ".claude.json")
	if src, ok := bindSource(a, state); !ok || src == state {
		t.Errorf("$CLAUDE_CONFIG_DIR/.claude.json pas remplacé par une copie : %q", a)
	}
}

// Les binaires sont en lecture seule : la mise à jour automatique est
// coupée dans le bac à sable, pas ailleurs.
func TestCLI_SandboxedRequest_DisablesAutoUpdater(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fake := sandboxtest.New(t)
	envFile := filepath.Join(t.TempDir(), "env")
	cli := CLI{Binary: okClaude(t, envFile), Sandbox: fake.Sandbox}
	if _, err := cli.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x", Sandboxed: true}, noStep); err != nil {
		t.Fatal(err)
	}
	if env, _ := os.ReadFile(envFile); !strings.Contains(string(env), "DISABLE_AUTOUPDATER=1\n") {
		t.Errorf("session enfermée sans DISABLE_AUTOUPDATER=1 :\n%s", env)
	}
	if _, err := cli.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x", NoBuiltins: true}, noStep); err != nil {
		t.Fatal(err)
	}
	if env, _ := os.ReadFile(envFile); strings.Contains(string(env), "DISABLE_AUTOUPDATER=1\n") {
		t.Errorf("assistant (hors bac à sable) avec DISABLE_AUTOUPDATER :\n%s", env)
	}
}

// effectivelyWritable : x est modifiable dans le bac à sable sous p — un
// dossier de Writable le couvre, et ni Protect ni un Replace ne le
// recouvre.
func effectivelyWritable(p sandbox.Policy, x string) bool {
	under := func(root string) bool {
		r, err := filepath.Rel(root, x)
		return err == nil && r != ".." && !strings.HasPrefix(r, "../")
	}
	if !slices.ContainsFunc(p.Writable, under) {
		return false
	}
	if slices.ContainsFunc(p.Protect, under) {
		return false
	}
	for _, b := range p.Replace {
		if under(b.Dst) {
			return false
		}
	}
	return true
}

// Norme (un test) : aucune politique enfermée ne laisse en écriture un
// chemin que Claude Code exécute ou suit hors du bac à sable.
func TestSandboxPolicy_NothingClaudeExecutesIsWritable(t *testing.T) {
	for _, withCfg := range []bool{false, true} {
		for _, edit := range []bool{false, true} {
			home := t.TempDir()
			t.Setenv("HOME", home)
			conf := filepath.Join(home, ".claude")
			state := filepath.Join(home, ".claude.json")
			if withCfg {
				conf = filepath.Join(t.TempDir(), "cfg")
				state = filepath.Join(conf, ".claude.json")
				t.Setenv("CLAUDE_CONFIG_DIR", conf)
			} else {
				t.Setenv("CLAUDE_CONFIG_DIR", "")
			}
			for _, d := range []string{filepath.Join(home, ".claude"), conf, filepath.Join(home, ".local/share/claude/versions/x"),
				filepath.Join(home, ".local/state/claude"), filepath.Join(home, ".cache/claude")} {
				os.MkdirAll(d, 0o700)
			}
			os.WriteFile(state, []byte("{}"), 0o600)
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /x\n"), 0o644)
			p, cleanup, err := CLI{GoCache: filepath.Join(t.TempDir(), "c")}.sandboxPolicy(Request{Dir: dir, Edit: edit})
			if err != nil {
				t.Fatal(err)
			}
			if effectivelyWritable(p, filepath.Join(dir, ".git")) {
				t.Errorf("cfg=%v edit=%v : le .git de la copie est en écriture : Jarvis lance git dessus hors du bac à sable — l'ajouter à Protect", withCfg, edit)
			}
			if edit && !effectivelyWritable(p, filepath.Join(dir, "a.go")) {
				t.Errorf("cfg=%v : la copie de travail n'est plus en écriture", withCfg)
			}
			exec := []string{filepath.Join(home, ".local/share/claude"), filepath.Join(home, ".local/share/claude/versions/x"), state}
			for _, root := range []string{filepath.Join(home, ".claude"), conf} {
				for _, rel := range protectedRels {
					exec = append(exec, filepath.Join(root, rel))
				}
			}
			for _, x := range exec {
				if effectivelyWritable(p, x) {
					t.Errorf("cfg=%v edit=%v : %s est en écriture dans le bac à sable : Claude l'exécute hors du bac à sable — l'ajouter à claudeProtected ou le retirer de claudeWritable", withCfg, edit, x)
				}
			}
			// Témoin : l'authentification reste en écriture.
			if !effectivelyWritable(p, filepath.Join(conf, ".credentials.json")) {
				t.Errorf("cfg=%v edit=%v : identifiants de Claude plus en écriture", withCfg, edit)
			}
			cleanup()
		}
	}
}
