package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// roBound : path est remonté en lecture.
func roBound(args []string, path string) bool {
	for i, a := range args {
		if a == "--ro-bind" && i+2 < len(args) && args[i+1] == path && args[i+2] == path {
			return true
		}
	}
	return false
}

// Sous WSL, /etc/resolv.conf mène à /mnt/wsl/resolv.conf, que le masque de
// /mnt cache : plus aucun nom résolu, donc plus de session Claude.
func TestWrap_KeepsDNSWhenTheNetworkIsShared(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mnt := filepath.Join(root, "mnt")
	target := filepath.Join(mnt, "wsl", "resolv.conf")
	link := filepath.Join(root, "resolv.conf")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("nameserver 10.0.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	old := resolvConf
	resolvConf = link
	t.Cleanup(func() { resolvConf = old })
	wrap := func(p Policy) []string {
		cmd := exec.Command("/bin/true")
		if err := (&Sandbox{Bwrap: "/usr/bin/bwrap"}).Wrap(cmd, p); err != nil {
			t.Fatal(err)
		}
		return cmd.Args
	}

	args := wrap(Policy{Hide: []string{mnt}})
	if !roBound(args, target) {
		t.Errorf("DNS perdu : %q", args)
	}
	if i, j := slices.Index(args, mnt), slices.Index(args, target); i < 0 || j < i {
		t.Errorf("le fichier doit revenir après le masque : %q", args)
	}
	if roBound(args, mnt) || roBound(args, filepath.Dir(target)) {
		t.Errorf("un dossier masqué est revenu en entier : %q", args)
	}
	if roBound(wrap(Policy{Hide: []string{mnt}, Network: None}), target) {
		t.Error("sans réseau, rien à rendre visible")
	}
	resolvConf = filepath.Join(root, "absent")
	wrap(Policy{Hide: []string{mnt}}) // pas de resolv.conf : pas d'erreur
}
