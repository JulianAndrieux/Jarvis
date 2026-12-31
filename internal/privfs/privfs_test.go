package privfs

import (
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"testing"
)

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func withUmask(t *testing.T, mask int) {
	t.Helper()
	old := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(old) })
}

func TestMkdirAll_CreatesPrivateDir(t *testing.T) {
	withUmask(t, 0)
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	if got := perm(t, dir); got != 0o700 {
		t.Fatalf("droits = %o, veut 700", got)
	}
}

func TestMkdirAll_TightensExistingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o755)
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	if got := perm(t, dir); got != 0o700 {
		t.Fatalf("droits = %o, veut 700", got)
	}
}

func TestOpenLog_NewFileIsPrivate(t *testing.T) {
	withUmask(t, 0)
	path := filepath.Join(t.TempDir(), "logs", "x.log")
	f, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := perm(t, path); got != 0o600 {
		t.Fatalf("fichier = %o, veut 600", got)
	}
	if got := perm(t, filepath.Dir(path)); got != 0o700 {
		t.Fatalf("dossier = %o, veut 700", got)
	}
}

func TestOpenLog_TightensExistingLogAndAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(path, []byte("ancien\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chmod(path, 0o644)
	f, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("nouveau\n")
	f.Close()
	if got := perm(t, path); got != 0o600 {
		t.Fatalf("fichier = %o, veut 600", got)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "ancien\nnouveau\n" {
		t.Fatalf("contenu = %q", b)
	}
}

func TestWriteFile_IsPrivate(t *testing.T) {
	withUmask(t, 0)
	path := filepath.Join(t.TempDir(), "p", "c.json")
	if err := WriteFile(path, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if got := perm(t, path); got != 0o600 {
		t.Fatalf("fichier = %o", got)
	}
	os.Chmod(path, 0o644)
	if err := WriteFile(path, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if got := perm(t, path); got != 0o600 {
		t.Fatalf("fichier existant = %o", got)
	}
	if got := perm(t, filepath.Dir(path)); got != 0o700 {
		t.Fatalf("dossier = %o", got)
	}
}

func TestTighten_FixesJarvisDir(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, ".jarvis")
	ext := filepath.Join(base, "ext")
	mk := func(p string) {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		os.Chmod(p, 0o755)
	}
	wr := func(p string, m os.FileMode) {
		if err := os.WriteFile(p, []byte("x"), m); err != nil {
			t.Fatal(err)
		}
		os.Chmod(p, m)
	}
	mk(root)
	mk(filepath.Join(root, "logs", "sub"))
	os.Chmod(filepath.Join(root, "logs"), 0o755)
	wr(filepath.Join(root, "logs", "a.log"), 0o644)
	wr(filepath.Join(root, "logs", "sub", "b.log"), 0o644)
	if err := os.Mkdir(filepath.Join(root, "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	mk(filepath.Join(root, "worktrees", "t1"))
	os.Chmod(filepath.Join(root, "worktrees"), 0o755)
	wr(filepath.Join(root, "models.json"), 0o644)
	wr(filepath.Join(root, "secret.key"), 0o400)
	mk(ext)
	if err := os.Symlink(ext, filepath.Join(root, "ext")); err != nil {
		t.Fatal(err)
	}

	changed, err := Tighten(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		root,
		filepath.Join(root, "logs"),
		filepath.Join(root, "logs", "a.log"),
		filepath.Join(root, "logs", "sub"),
		filepath.Join(root, "models.json"),
		filepath.Join(root, "worktrees"),
	}
	sort.Strings(changed)
	sort.Strings(want)
	if len(changed) != len(want) {
		t.Fatalf("modifiés = %v, veut %v", changed, want)
	}
	for i := range want {
		if changed[i] != want[i] {
			t.Fatalf("modifiés = %v, veut %v", changed, want)
		}
	}
	for p, m := range map[string]os.FileMode{
		root:                                   0o700,
		filepath.Join(root, "logs"):            0o700,
		filepath.Join(root, "logs", "sub"):     0o700,
		filepath.Join(root, "logs", "a.log"):   0o600,
		filepath.Join(root, "worktrees"):       0o700,
		filepath.Join(root, "worktrees", "t1"): 0o755,
		filepath.Join(root, "models.json"):     0o600,
		filepath.Join(root, "secret.key"):      0o400,
		filepath.Join(root, "backups"):         0o700,
		ext:                                    0o755,
	} {
		if got := perm(t, p); got != m {
			t.Errorf("%s = %o, veut %o", p, got, m)
		}
	}
}

func TestTighten_IsIdempotent(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".jarvis")
	os.MkdirAll(filepath.Join(root, "logs"), 0o755)
	os.Chmod(root, 0o755)
	os.WriteFile(filepath.Join(root, "logs", "a.log"), nil, 0o644)
	if _, err := Tighten(root); err != nil {
		t.Fatal(err)
	}
	changed, err := Tighten(root)
	if err != nil || len(changed) != 0 {
		t.Fatalf("second passage : %v, %v", changed, err)
	}
}

func TestTighten_MissingRootIsNoop(t *testing.T) {
	changed, err := Tighten(filepath.Join(t.TempDir(), "absent"))
	if err != nil || len(changed) != 0 {
		t.Fatalf("%v, %v", changed, err)
	}
}

func TestTighten_EmptyRootRefused(t *testing.T) {
	if _, err := Tighten(""); err == nil {
		t.Fatal("racine vide acceptée")
	}
}
