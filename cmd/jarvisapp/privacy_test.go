package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SEC-11 : au démarrage, ~/.jarvis et ses journaux existants sont
// ramenés à des droits privés.
func TestTightenJarvisDir_FixesAtStartup(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".jarvis")
	logs := filepath.Join(root, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(root, 0o755)
	os.Chmod(logs, 0o755)
	logPath := filepath.Join(logs, "jarvisapp.log")
	if err := os.WriteFile(logPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chmod(logPath, 0o644)

	var msgs []string
	tightenJarvisDir(home, func(f string, a ...any) { msgs = append(msgs, fmt.Sprintf(f, a...)) })

	for p, want := range map[string]os.FileMode{root: 0o700, logs: 0o700, logPath: 0o600} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s = %o, veut %o", p, got, want)
		}
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "droits") || !strings.Contains(msgs[0], "3 chemin") {
		t.Errorf("journal = %q", msgs)
	}
}

func TestTightenJarvisDir_EmptyHomeIsNoop(t *testing.T) {
	called := false
	tightenJarvisDir("", func(string, ...any) { called = true })
	if called {
		t.Error("rien ne devait être journalisé")
	}
}
