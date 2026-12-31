package launcher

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

// SEC-11 : le journal (lien de secours compris) n'est lisible que du
// propriétaire, même s'il existait avant en 0644.
func TestStartProcess_LogIsPrivate(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "logs", "x.log")
	cmd, err := StartProcess("/bin/echo", []string{"x"}, nil, dir, logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	if got := permOf(t, logPath); got != 0o600 {
		t.Errorf("journal = %o, veut 600", got)
	}
	if got := permOf(t, filepath.Dir(logPath)); got != 0o700 {
		t.Errorf("dossier = %o, veut 700", got)
	}

	os.Chmod(logPath, 0o644)
	os.Chmod(filepath.Dir(logPath), 0o755)
	cmd, err = StartProcess("/bin/echo", []string{"y"}, nil, dir, logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	if got := permOf(t, logPath); got != 0o600 {
		t.Errorf("journal existant = %o, veut 600", got)
	}
	if got := permOf(t, filepath.Dir(logPath)); got != 0o700 {
		t.Errorf("dossier existant = %o, veut 700", got)
	}
}

func TestSaveConfig_ParentDirIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jarvis", "launcher.json")
	if err := SaveConfig(path, Config{}); err != nil {
		t.Fatal(err)
	}
	if got := permOf(t, filepath.Dir(path)); got != 0o700 {
		t.Errorf("dossier = %o, veut 700", got)
	}
	if got := permOf(t, path); got != 0o600 {
		t.Errorf("fichier = %o, veut 600", got)
	}
}
