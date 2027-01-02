//go:build sandbox

// Tests contre un vrai bubblewrap : go test -tags=sandbox ./internal/sandbox/
// (sautés si bwrap ne fonctionne pas ici).
package sandbox

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain : le binaire de test sert d'aide quand JARVIS_SANDBOX_HELPER est
// posé (read, write, dial, environ : l'argument suit dans
// JARVIS_SANDBOX_ARG).
func TestMain(m *testing.M) {
	if mode := os.Getenv("JARVIS_SANDBOX_HELPER"); mode != "" {
		os.Exit(helper(mode, os.Getenv("JARVIS_SANDBOX_ARG")))
	}
	os.Exit(m.Run())
}

func helper(mode, arg string) int {
	var err error
	switch mode {
	case "read":
		var b []byte
		b, err = os.ReadFile(arg)
		if err == nil && len(b) == 0 {
			err = fmt.Errorf("vide (masqué)")
		}
	case "write":
		err = os.WriteFile(arg, []byte("x"), 0o600)
	case "dial":
		var c net.Conn
		c, err = net.DialTimeout("tcp", arg, 2*time.Second)
		if err == nil {
			c.Close()
		}
	case "environ":
		_, err = os.ReadFile(filepath.Join("/proc", arg, "environ"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func realSandbox(t *testing.T) *Sandbox {
	t.Helper()
	s, _, err := Detect(context.Background(), "on", "bwrap")
	if err != nil {
		t.Skip(err)
	}
	return s
}

func runHelper(t *testing.T, s *Sandbox, p Policy, mode, arg string) error {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), "JARVIS_SANDBOX_HELPER="+mode, "JARVIS_SANDBOX_ARG="+arg)
	p.ReadOnly = append(p.ReadOnly, filepath.Dir(self))
	if err := s.Wrap(cmd, p); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func TestReal_HiddenJarvisUnreadable(t *testing.T) {
	s := realSandbox(t)
	// Hors de /tmp, que le bac à sable remplace : le témoin n'y lirait rien.
	home, err := os.MkdirTemp("/var/tmp", "jarvis-sandbox-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	secret := filepath.Join(home, ".jarvis", "secret.key")
	os.MkdirAll(filepath.Dir(secret), 0o700)
	os.WriteFile(secret, []byte("secret"), 0o600)
	if err := runHelper(t, s, Policy{Network: None}, "read", secret); err != nil {
		t.Fatalf("témoin : fichier illisible sans masque : %v", err)
	}
	if err := runHelper(t, s, Policy{Hide: DefaultHidden(home), Network: None}, "read", secret); err == nil {
		t.Fatal("~/.jarvis lisible dans le bac à sable")
	}
}

func TestReal_OnlyWritableDirsAcceptWrites(t *testing.T) {
	s := realSandbox(t)
	rw, other := t.TempDir(), t.TempDir()
	p := Policy{Writable: []string{rw}, ReadOnly: []string{other}, Network: None}
	if err := runHelper(t, s, p, "write", filepath.Join(rw, "f")); err != nil {
		t.Fatalf("écriture refusée dans un dossier Writable : %v", err)
	}
	if err := runHelper(t, s, p, "write", filepath.Join(other, "f")); err == nil {
		t.Fatal("écriture acceptée hors des dossiers Writable")
	}
	home, _ := os.UserHomeDir()
	if err := runHelper(t, s, p, "write", filepath.Join(home, "jarvis-sandbox-probe")); err == nil {
		os.Remove(filepath.Join(home, "jarvis-sandbox-probe"))
		t.Fatal("écriture acceptée dans HOME")
	}
}

func TestReal_NetworkNoneCannotReachHost(t *testing.T) {
	s := realSandbox(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	if err := runHelper(t, s, Policy{Network: Shared}, "dial", l.Addr().String()); err != nil {
		t.Fatalf("Shared : écouteur de l'hôte injoignable : %v", err)
	}
	if err := runHelper(t, s, Policy{Network: None}, "dial", l.Addr().String()); err == nil {
		t.Fatal("None : écouteur de l'hôte joignable")
	}
}

func TestReal_ParentEnvironUnreadable(t *testing.T) {
	s := realSandbox(t)
	if err := runHelper(t, s, Policy{Network: Shared}, "environ", strconv.Itoa(os.Getpid())); err == nil {
		t.Fatal("/proc/<pid de l'appelant>/environ lisible")
	}
}

// Protect : un fichier protégé reste en lecture dans un dossier en
// écriture. Replace : l'écriture va dans la copie, pas dans l'original.
func TestReal_ProtectInsideWritable(t *testing.T) {
	s := realSandbox(t)
	w := t.TempDir()
	settings := filepath.Join(w, "settings.json")
	os.WriteFile(settings, []byte("{}"), 0o600)
	w2 := t.TempDir()
	state := filepath.Join(w2, "state.json")
	os.WriteFile(state, []byte("orig"), 0o600)
	cp := filepath.Join(t.TempDir(), "copie.json")
	os.WriteFile(cp, []byte("orig"), 0o600)
	p := Policy{Writable: []string{w}, Protect: []string{settings}, Replace: []Bind{{Src: cp, Dst: state}}, Network: None}
	if err := runHelper(t, s, p, "write", settings); err == nil {
		t.Fatal("fichier protégé modifiable dans un dossier en écriture")
	}
	if err := runHelper(t, s, p, "write", filepath.Join(w, "other")); err != nil {
		t.Fatalf("écriture refusée à côté du fichier protégé : %v", err)
	}
	if err := runHelper(t, s, p, "write", state); err != nil {
		t.Fatalf("écriture refusée sur le fichier remplacé : %v", err)
	}
	if b, _ := os.ReadFile(cp); string(b) != "x" {
		t.Errorf("copie = %q, want x", b)
	}
	if b, _ := os.ReadFile(state); string(b) != "orig" {
		t.Errorf("original de l'hôte modifié : %q", b)
	}
}

// Un dossier masqué (Hide) : ce qu'on y écrit dans le bac à sable va dans
// un tmpfs et n'atteint pas l'hôte (ticket « Sécu
// sandbox-claude-config-liste-noire-incomp » : ~/.claude masqué).
func TestReal_WriteUnderHiddenDirDoesNotReachHost(t *testing.T) {
	s := realSandbox(t)
	dir := t.TempDir()
	_ = runHelper(t, s, Policy{Hide: []string{dir}, Network: None}, "write", filepath.Join(dir, "x"))
	if _, err := os.Stat(filepath.Join(dir, "x")); !os.IsNotExist(err) {
		t.Fatalf("écriture sous un dossier masqué arrivée sur l'hôte : %v", err)
	}
}

// Une session qui partage le réseau doit pouvoir lire la configuration DNS
// malgré les masques (sous WSL, elle est dans /mnt), et rien d'autre de /mnt.
func TestReal_DNSConfigReadableWithSharedNetwork(t *testing.T) {
	s := realSandbox(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := runHelper(t, s, Policy{Hide: DefaultHidden(home)}, "read", "/etc/resolv.conf"); err != nil {
		t.Errorf("configuration DNS illisible : %v", err)
	}
	if _, err := os.Stat("/mnt/c/Windows/win.ini"); err == nil {
		if err := runHelper(t, s, Policy{Hide: DefaultHidden(home)}, "read", "/mnt/c/Windows/win.ini"); err == nil {
			t.Error("les fichiers de Windows sont lisibles")
		}
	}
}
