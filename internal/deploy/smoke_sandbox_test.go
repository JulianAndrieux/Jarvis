package deploy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

// SEC-17 : l'essai à blanc lance la nouvelle version dans le bac à sable —
// sans réseau, ~/.jarvis masqué, le
// dossier du binaire en lecture.
func TestSmoke_RunsInsideSandbox(t *testing.T) {
	addr, err := FreeAddr()
	if err != nil {
		t.Fatal(err)
	}
	fake := sandboxtest.New(t)
	bin, _ := filepath.Abs(os.Args[0])
	s := Smoke{Args: []string{"--addr=" + addr}, Env: helperEnv("serve"), Addr: addr, Paths: []string{"/"},
		Timeout: 20 * time.Second, Sandbox: fake.Sandbox}
	if out, err := s.Run(context.Background(), bin); err != nil {
		t.Fatalf("Smoke.Run() = %v\n%s", err, out)
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("appels du bac à sable = %d", len(calls))
	}
	a := calls[0]
	// Sécu relecture-visuelle-env-hote-code-non-rel : réseau coupé ;
	// l'instance joint sa base jetable et répond par des sockets Unix.
	if !sandboxtest.Has(a, "--unshare-net") {
		t.Errorf("réseau partagé : le code non relu joindrait la base de référence : %q", a)
	}
	if !sandboxtest.Has(a, "--ro-bind", filepath.Dir(bin), filepath.Dir(bin)) {
		t.Errorf("dossier du binaire non monté : %q", a)
	}
	home, _ := os.UserHomeDir()
	if fi, err := os.Stat(filepath.Join(home, ".jarvis")); err == nil && fi.IsDir() && !sandboxtest.Has(a, "--tmpfs", filepath.Join(home, ".jarvis")) {
		t.Errorf("~/.jarvis non masqué : %q", a)
	}
}

func TestIsolatedPolicy(t *testing.T) {
	p := IsolatedPolicy("/opt/jarvis/bin/jarvisapp", []string{"/c"})
	if p.Network != sandbox.None || len(p.ReadOnly) != 1 || p.ReadOnly[0] != "/opt/jarvis/bin" ||
		len(p.Writable) != 1 || p.Writable[0] != "/c" || len(p.Hide) == 0 {
		t.Fatalf("politique = %+v", p)
	}
}
