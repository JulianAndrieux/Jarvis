package models

import (
	"os"
	"path/filepath"
	"testing"
)

func permOf(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// SEC-11 : journaux des serveurs de modèles privés. Le binaire de test,
// sans MODELS_FAKE_SERVER_PORT et sans test à lancer, se termine aussitôt.
func TestProcessRunner_LogIsPrivate(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	r := ProcessRunner{Binary: os.Args[0], LogDir: logDir}
	if err := r.Start(Server{Name: "x", Args: []string{"-test.run=^$"}}); err != nil {
		t.Fatal(err)
	}
	if got := permOf(t, filepath.Join(logDir, "x.log")); got != 0o600 {
		t.Errorf("journal = %o, veut 600", got)
	}
	if got := permOf(t, logDir); got != 0o700 {
		t.Errorf("dossier = %o, veut 700", got)
	}
}

func TestSaveConfig_IsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jarvis", "models.json")
	if err := SaveConfig(path, Config{}); err != nil {
		t.Fatal(err)
	}
	if got := permOf(t, path); got != 0o600 {
		t.Errorf("fichier = %o, veut 600", got)
	}
	if got := permOf(t, filepath.Dir(path)); got != 0o700 {
		t.Errorf("dossier = %o, veut 700", got)
	}
	os.Chmod(path, 0o644)
	if err := SaveConfig(path, Config{}); err != nil {
		t.Fatal(err)
	}
	if got := permOf(t, path); got != 0o600 {
		t.Errorf("fichier existant = %o, veut 600", got)
	}
}
