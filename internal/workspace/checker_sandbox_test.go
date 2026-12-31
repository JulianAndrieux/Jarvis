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
