// Package sandboxtest fournit aux tests des autres paquets un faux
// bubblewrap : il note ses arguments puis lance la commande qui suit
// « -- », sans rien enfermer. Il vérifie le câblage (quelle politique,
// quels dossiers), pas l'isolation — celle-ci est testée contre un vrai
// bwrap (go test -tags=sandbox ./internal/sandbox/).
package sandboxtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
)

// Fake : un bac à sable qui lance un faux bwrap.
type Fake struct {
	Sandbox *sandbox.Sandbox
	log     string
}

// New écrit le faux bwrap dans un dossier temporaire du test.
func New(t testing.TB) *Fake {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "bwrap")
	// Un appel par bloc : ses arguments, un par ligne, puis une ligne
	// « ---- ».
	script := `#!/bin/sh
for a in "$@"; do printf '%s\n' "$a" >> "` + log + `"; done
printf '%s\n' "----" >> "` + log + `"
while [ "$#" -gt 0 ] && [ "$1" != "--" ]; do shift; done
shift
exec "$@"
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Fake{Sandbox: &sandbox.Sandbox{Bwrap: bin}, log: log}
}

// Calls : les arguments reçus par le faux bwrap, un appel par élément.
func (f *Fake) Calls() [][]string {
	b, err := os.ReadFile(f.log)
	if err != nil {
		return nil
	}
	var calls [][]string
	var cur []string
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "----" {
			calls = append(calls, cur)
			cur = nil
			continue
		}
		cur = append(cur, line)
	}
	return calls
}

// Has : args contient la suite seq.
func Has(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		ok := true
		for j, s := range seq {
			if args[i+j] != s {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
