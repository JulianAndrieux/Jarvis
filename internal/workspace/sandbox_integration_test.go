//go:build sandbox

// Vérification réelle sous bubblewrap :
// go test -tags=sandbox ./internal/workspace/ (sauté sans bwrap).
package workspace

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
)

// SEC-17 : le test d'un ticket ne lit pas ~/.jarvis et n'atteint pas un
// service de l'hôte.
func TestChecker_RealSandboxBlocksSecretsAndNetwork(t *testing.T) {
	sb, _, err := sandbox.Detect(context.Background(), "on", "bwrap")
	if err != nil {
		t.Skip(err)
	}
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".jarvis"), 0o700)
	os.WriteFile(filepath.Join(home, ".jarvis", "x"), []byte("secret"), 0o600)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	goPaths() // caches Go de l'utilisateur, avant de changer HOME
	t.Setenv("HOME", home)
	dir := newModule(t, map[string]string{"a/a_test.go": `package a

import (
	"net"
	"os"
	"testing"
	"time"
)

func TestEscape(t *testing.T) {
	if b, err := os.ReadFile(os.Getenv("HOME") + "/.jarvis/x"); err == nil && len(b) > 0 {
		t.Error("SECRET LU")
	}
	if c, err := net.DialTimeout("tcp", "` + l.Addr().String() + `", 2*time.Second); err == nil {
		c.Close()
		t.Error("HÔTE JOINT")
	}
}
`})
	c := Checker{Sandbox: sb, GoCache: filepath.Join(t.TempDir(), "gocache")}
	report, pass := c.Tests(context.Background(), dir, "./...")
	if !pass || strings.Contains(report, "SECRET LU") || strings.Contains(report, "HÔTE JOINT") {
		t.Fatalf("bac à sable percé : pass=%v\n%s", pass, report)
	}
}
