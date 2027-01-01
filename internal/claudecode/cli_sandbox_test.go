package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// okClaude : un faux `claude` qui écrit son environnement dans envFile.
func okClaude(t *testing.T, envFile string) string {
	t.Helper()
	return shScript(t, "cat > /dev/null\nenv > '"+envFile+"'\n"+
		`printf '{"type":"result","subtype":"success","is_error":false,"result":"ok"}\n'`+"\n")
}

// SEC-17 : une session d'un ticket est enfermée — ~/.jarvis masqué,
// l'authentification de Claude (~/.claude, ~/.claude.json) gardée en
// écriture, la copie de travail et le cache Go dédié en écriture pour le
// développement, réseau partagé (l'API d'Anthropic).
func TestCLI_SandboxedRequest_HidesJarvisKeepsClaude(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{".jarvis", ".claude", ".ssh", ".local/share/claude"} {
		os.MkdirAll(filepath.Join(home, d), 0o700)
	}
	os.WriteFile(filepath.Join(home, ".claude.json"), []byte("{}"), 0o600)
	t.Setenv("HOME", home)
	envFile := filepath.Join(t.TempDir(), "env")
	fake := sandboxtest.New(t)
	cache := filepath.Join(t.TempDir(), "gocache")
	cli := CLI{Binary: okClaude(t, envFile), Sandbox: fake.Sandbox, GoCache: cache}
	work := t.TempDir()
	if _, err := cli.Run(context.Background(), Request{Dir: work, Prompt: "x", Edit: true, Sandboxed: true}, noStep); err != nil {
		t.Fatal(err)
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("appels du bac à sable = %d", len(calls))
	}
	a := calls[0]
	for _, seq := range [][]string{
		{"--tmpfs", filepath.Join(home, ".jarvis")},
		{"--tmpfs", filepath.Join(home, ".ssh")},
		{"--bind", work, work},
		{"--bind", cache, cache},
		{"--bind", filepath.Join(home, ".claude"), filepath.Join(home, ".claude")},
	} {
		if !sandboxtest.Has(a, seq...) {
			t.Errorf("%q absent : %q", seq, a)
		}
	}
	// Les binaires de Claude : lisibles (--ro-bind / /), jamais en écriture.
	share := filepath.Join(home, ".local/share/claude")
	if sandboxtest.Has(a, "--bind", share, share) {
		t.Errorf("binaires de Claude en écriture : %q", a)
	}
	// ~/.claude.json : une copie jetable, effacée après la session.
	state := filepath.Join(home, ".claude.json")
	src, ok := bindSource(a, state)
	if !ok || src == state {
		t.Fatalf("~/.claude.json pas remplacé par une copie : %q", a)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("copie de ~/.claude.json pas effacée après la session : %v", err)
	}
	if sandboxtest.Has(a, "--tmpfs", filepath.Join(home, ".claude")) || sandboxtest.Has(a, "--unshare-net") {
		t.Errorf("authentification masquée ou réseau coupé : %q", a)
	}
	env, _ := os.ReadFile(envFile)
	if !strings.Contains(string(env), "GOCACHE="+cache+"\n") || !strings.Contains(string(env), "-buildvcs=false") {
		t.Errorf("environnement Go du bac à sable :\n%s", env)
	}
}

// Une session en lecture seule : la copie de travail en lecture, pas de
// cache Go.
func TestCLI_SandboxedReadOnlyRequest(t *testing.T) {
	fake := sandboxtest.New(t)
	cli := CLI{Binary: okClaude(t, filepath.Join(t.TempDir(), "env")), Sandbox: fake.Sandbox, GoCache: filepath.Join(t.TempDir(), "c")}
	work := t.TempDir()
	if _, err := cli.Run(context.Background(), Request{Dir: work, Prompt: "x", Sandboxed: true}, noStep); err != nil {
		t.Fatal(err)
	}
	a := fake.Calls()[0]
	if !sandboxtest.Has(a, "--ro-bind", work, work) || sandboxtest.Has(a, "--bind", work, work) {
		t.Errorf("dossier de travail : %q", a)
	}
}

// L'assistant (sans outil intégré) n'est pas enfermé : Sandboxed faux.
func TestCLI_AssistantRequestNotWrapped(t *testing.T) {
	fake := sandboxtest.New(t)
	envFile := filepath.Join(t.TempDir(), "env")
	cli := CLI{Binary: okClaude(t, envFile), Sandbox: fake.Sandbox}
	if _, err := cli.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x", NoBuiltins: true}, noStep); err != nil {
		t.Fatal(err)
	}
	if n := len(fake.Calls()); n != 0 {
		t.Fatalf("requête non marquée enfermée : %d appels", n)
	}
}

func TestAgents_RequestsAreSandboxed(t *testing.T) {
	snap := func(context.Context) (string, func(), error) { return "/snap", func() {}, nil }
	r := &fakeRunner{res: Result{Text: "plan"}}
	Analyst{Runner: r, Snapshot: snap}.Analyze(context.Background(), tickets.AnalysisRequest{Title: "t"}, noStep)
	if !r.got.Sandboxed {
		t.Error("analyse hors du bac à sable")
	}
	r = &fakeRunner{res: Result{Text: "ok"}}
	Developer{Runner: r}.Develop(context.Background(), tickets.DevRequest{Title: "t", Dir: "/ws"}, noStep)
	if !r.got.Sandboxed {
		t.Error("développement hors du bac à sable")
	}
	r = &fakeRunner{res: Result{Structured: []byte(`{"approved":true,"summary":"ok","issues":[]}`)}}
	Reviewer{Runner: r}.Review(context.Background(), tickets.ReviewRequest{Title: "t", Dir: "/ws"}, noStep)
	if !r.got.Sandboxed {
		t.Error("relecture hors du bac à sable")
	}
	r = &fakeRunner{res: Result{Structured: []byte(`{"summary":"","findings":[]}`)}}
	SecurityAuditor{Runner: r, Snapshot: snap}.Audit(context.Background(), secaudit.Request{Commit: "abc"}, noStep)
	if !r.got.Sandboxed {
		t.Error("audit hors du bac à sable")
	}
}
