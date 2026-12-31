package deploy

import (
	"os"
	"path/filepath"
	"testing"
)

// SEC-11 : le dossier du marqueur est créé en 0700.
func TestWriteMarker_ParentDirIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jarvis", "deploy.json")
	if err := WriteMarker(path, Marker{}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{filepath.Dir(path): 0o700, path: 0o600} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s = %o, veut %o", p, got, want)
		}
	}
}
