package main

import (
	"log"
	"os"
	"path/filepath"
	"testing"
)

// SEC-11 : le journal du lanceur est privé.
func TestSetupLogging_LogIsPrivate(t *testing.T) {
	w, flags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		log.SetOutput(w)
		log.SetFlags(flags)
	})
	path := filepath.Join(t.TempDir(), "logs", "launcher.log")
	f, err := setupLogging(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s = %o, veut %o", p, got, want)
		}
	}
}
