package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func indexOf(args []string, s string) int { return slices.Index(args, s) }

// pairIndex : position de « flag a b » dans args (-1 : absent).
func pairIndex(args []string, flag, a, b string) int {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == flag && args[i+1] == a && args[i+2] == b {
			return i
		}
	}
	return -1
}

func TestArgs_Order(t *testing.T) {
	s := &Sandbox{Bwrap: "/usr/bin/bwrap"}
	p := Policy{
		Hide:      []string{"/home/u/.jarvis"},
		HideFiles: []string{"/home/u/.netrc"},
		ReadOnly:  []string{"/tmp/bin"},
		Writable:  []string{"/home/u/.jarvis/worktrees/t"},
		Network:   None,
		Chdir:     "/home/u/.jarvis/worktrees/t",
	}
	args := s.Args(p, []string{"/usr/bin/go", "test", "./..."})
	if args[0] != "--die-with-parent" {
		t.Fatalf("premier argument = %q", args[0])
	}
	root := pairIndex(args, "--ro-bind", "/", "/")
	hide := indexOf(args, "/home/u/.jarvis")
	if hide < 1 || args[hide-1] != "--tmpfs" {
		t.Fatalf("masque sans --tmpfs : %q", args)
	}
	file := pairIndex(args, "--ro-bind", "/dev/null", "/home/u/.netrc")
	ro := pairIndex(args, "--ro-bind", "/tmp/bin", "/tmp/bin")
	rw := pairIndex(args, "--bind", "/home/u/.jarvis/worktrees/t", "/home/u/.jarvis/worktrees/t")
	sep := indexOf(args, "--")
	if root < 0 || hide < 0 || file < 0 || ro < 0 || rw < 0 || sep < 0 {
		t.Fatalf("arguments incomplets : %q", args)
	}
	if !(root < hide && hide < ro && file < ro && ro < rw && rw < sep) {
		t.Fatalf("ordre faux (racine, masques, lecture, écriture, --) : %q", args)
	}
	if got := args[sep+1:]; !slices.Equal(got, []string{"/usr/bin/go", "test", "./..."}) {
		t.Fatalf("commande après -- = %q", got)
	}
	if i := indexOf(args, "--chdir"); i < 0 || i > sep || args[i+1] != p.Chdir {
		t.Fatalf("--chdir absent ou mal placé : %q", args)
	}
}

func TestArgs_NetworkNoneAndShared(t *testing.T) {
	s := &Sandbox{Bwrap: "bwrap"}
	if a := s.Args(Policy{Network: None}, []string{"true"}); indexOf(a, "--unshare-net") < 0 {
		t.Fatalf("None sans --unshare-net : %q", a)
	}
	if a := s.Args(Policy{Network: Shared}, []string{"true"}); indexOf(a, "--unshare-net") >= 0 {
		t.Fatalf("Shared avec --unshare-net : %q", a)
	}
}

func TestArgs_AlwaysNewPIDAndProcAndTmp(t *testing.T) {
	a := (&Sandbox{Bwrap: "bwrap"}).Args(Policy{Network: Shared}, []string{"true"})
	for _, want := range []string{"--unshare-pid", "--new-session", "--die-with-parent", "--unshare-ipc"} {
		if indexOf(a, want) < 0 {
			t.Errorf("%s absent : %q", want, a)
		}
	}
	if i := indexOf(a, "--proc"); i < 0 || a[i+1] != "/proc" {
		t.Errorf("--proc /proc attendu : %q", a)
	}
	if i := indexOf(a, "--tmpfs"); i < 0 || a[i+1] != "/tmp" {
		t.Errorf("--tmpfs /tmp attendu en premier tmpfs : %q", a)
	}
}

func TestWrap_NilIsNoop(t *testing.T) {
	var s *Sandbox
	cmd := exec.Command("true", "x")
	before := slices.Clone(cmd.Args)
	if err := s.Wrap(cmd, Policy{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cmd.Args, before) {
		t.Fatalf("commande modifiée sans bac à sable : %q", cmd.Args)
	}
	if s.Enabled() {
		t.Fatal("nil activé")
	}
	if s.Describe() != "aucun" {
		t.Fatalf("Describe = %q", s.Describe())
	}
}

func TestWrap_RewritesPathKeepsEnvDir(t *testing.T) {
	dir := t.TempDir()
	s := &Sandbox{Bwrap: "/opt/bwrap"}
	cmd := exec.Command("sh", "-c", "echo hi")
	cmd.Dir = dir
	cmd.Env = []string{"A=1"}
	target := cmd.Path
	if err := s.Wrap(cmd, Policy{Writable: []string{dir}, Network: None}); err != nil {
		t.Fatal(err)
	}
	if cmd.Path != "/opt/bwrap" || cmd.Args[0] != "/opt/bwrap" {
		t.Fatalf("Path/Args[0] = %q / %q", cmd.Path, cmd.Args[0])
	}
	sep := indexOf(cmd.Args, "--")
	if !filepath.IsAbs(cmd.Args[sep+1]) || cmd.Args[sep+1] != target {
		t.Fatalf("binaire cible = %q, attendu %q", cmd.Args[sep+1], target)
	}
	if !slices.Equal(cmd.Args[sep+2:], []string{"-c", "echo hi"}) {
		t.Fatalf("arguments = %q", cmd.Args[sep+2:])
	}
	if cmd.Dir != dir || !slices.Equal(cmd.Env, []string{"A=1"}) {
		t.Fatalf("Dir/Env modifiés : %q %q", cmd.Dir, cmd.Env)
	}
	// Chdir par défaut : le dossier de la commande.
	if i := indexOf(cmd.Args, "--chdir"); i < 0 || cmd.Args[i+1] != dir {
		t.Fatalf("--chdir = %q", cmd.Args)
	}
}

func TestWrap_MissingHiddenSkipped_FileUsesDevNull(t *testing.T) {
	home := t.TempDir()
	os.Mkdir(filepath.Join(home, ".jarvis"), 0o700)
	os.WriteFile(filepath.Join(home, ".netrc"), []byte("x"), 0o600)
	s := &Sandbox{Bwrap: "/opt/bwrap"}
	cmd := exec.Command("true")
	err := s.Wrap(cmd, Policy{Hide: []string{
		filepath.Join(home, ".jarvis"), filepath.Join(home, ".netrc"), filepath.Join(home, ".absent"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	a := cmd.Args
	if i := indexOf(a, filepath.Join(home, ".jarvis")); i < 1 || a[i-1] != "--tmpfs" {
		t.Fatalf("dossier masqué sans --tmpfs : %q", a)
	}
	if pairIndex(a, "--ro-bind", "/dev/null", filepath.Join(home, ".netrc")) < 0 {
		t.Fatalf("fichier masqué sans /dev/null : %q", a)
	}
	if indexOf(a, filepath.Join(home, ".absent")) >= 0 {
		t.Fatalf("chemin absent monté : %q", a)
	}
}

// Les masques de l'instance (--sandbox-hide) s'ajoutent à chaque politique.
func TestWrap_SandboxHideAddedToEveryPolicy(t *testing.T) {
	extra := t.TempDir()
	s := &Sandbox{Bwrap: "/opt/bwrap", Hide: []string{extra}}
	cmd := exec.Command("true")
	if err := s.Wrap(cmd, Policy{}); err != nil {
		t.Fatal(err)
	}
	if i := indexOf(cmd.Args, extra); i < 1 || cmd.Args[i-1] != "--tmpfs" {
		t.Fatalf("masque de l'instance absent : %q", cmd.Args)
	}
}

func TestWrap_WritableAndReadOnlyMustExist(t *testing.T) {
	s := &Sandbox{Bwrap: "/opt/bwrap"}
	missing := filepath.Join(t.TempDir(), "absent")
	if err := s.Wrap(exec.Command("true"), Policy{Writable: []string{missing}}); err == nil {
		t.Fatal("Writable absent accepté")
	}
	if err := s.Wrap(exec.Command("true"), Policy{ReadOnly: []string{missing}}); err == nil {
		t.Fatal("ReadOnly absent accepté")
	}
	if err := s.Wrap(exec.Command("true"), Policy{Writable: []string{"relatif"}}); err == nil {
		t.Fatal("chemin relatif accepté")
	}
}

func TestWrap_BinaryNotFound(t *testing.T) {
	s := &Sandbox{Bwrap: "/opt/bwrap"}
	if err := s.Wrap(exec.Command("jarvis-binaire-introuvable-xyz"), Policy{}); err == nil {
		t.Fatal("binaire introuvable accepté")
	}
}

func TestDefaultHidden_CoversJarvisSSHClaudeMnt(t *testing.T) {
	h := DefaultHidden("/home/u")
	for _, want := range []string{"/home/u/.jarvis", "/home/u/.ssh", "/home/u/.claude", "/home/u/.claude.json",
		"/home/u/.aws", "/home/u/.git-credentials", "/home/u/.config/gh", "/mnt", "/run/user"} {
		if !slices.Contains(h, want) {
			t.Errorf("%s non masqué", want)
		}
	}
	if slices.Contains(DefaultHidden(""), "/.jarvis") {
		t.Error("HOME vide : chemins relatifs à la racine")
	}
}

func TestWrapTool_InputReadOnlyOutputsWritableNoNetwork(t *testing.T) {
	in := filepath.Join(t.TempDir(), "doc.pdf")
	os.WriteFile(in, []byte("x"), 0o600)
	out := t.TempDir()
	s := &Sandbox{Bwrap: "/opt/bwrap"}
	cmd := exec.Command("true")
	if err := s.WrapTool(cmd, in, out); err != nil {
		t.Fatal(err)
	}
	a := cmd.Args
	if indexOf(a, "--unshare-net") < 0 || pairIndex(a, "--ro-bind", filepath.Dir(in), filepath.Dir(in)) < 0 ||
		pairIndex(a, "--bind", out, out) < 0 {
		t.Fatalf("politique = %q", a)
	}
	var none *Sandbox
	plain := exec.Command("true")
	if err := none.WrapTool(plain, in); err != nil || len(plain.Args) != 1 {
		t.Fatalf("nil : %q %v", plain.Args, err)
	}
}

func TestWrapTool_RelativeInputResolved(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.WriteFile("doc.pdf", []byte("x"), 0o600)
	cmd := exec.Command("true")
	if err := (&Sandbox{Bwrap: "/opt/bwrap"}).WrapTool(cmd, "doc.pdf"); err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(".")
	if pairIndex(cmd.Args, "--ro-bind", abs, abs) < 0 {
		t.Fatalf("dossier courant non lisible : %q", cmd.Args)
	}
}

func TestWithout(t *testing.T) {
	got := Without([]string{"/a", "/b", "/c"}, "/b")
	if !slices.Equal(got, []string{"/a", "/c"}) {
		t.Fatalf("Without = %q", got)
	}
}

// fakeBwrap écrit un faux bwrap : exit 1 (fail) ou saute jusqu'à « -- »
// puis exécute la suite.
func fakeBwrap(t *testing.T, fail bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bwrap")
	script := "#!/bin/sh\nwhile [ \"$#\" -gt 0 ] && [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if fail {
		script = "#!/bin/sh\necho 'bwrap: setting up uid map: Permission denied' >&2\nexit 1\n"
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func skipDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("bubblewrap : Linux seulement")
	}
}

func TestDetect_Off(t *testing.T) {
	s, msg, err := Detect(context.Background(), "off", "bwrap")
	if s != nil || err != nil || !strings.Contains(msg, "désactivé") {
		t.Fatalf("off : %v %q %v", s, msg, err)
	}
}

func TestDetect_UnknownMode(t *testing.T) {
	if _, _, err := Detect(context.Background(), "parfois", "bwrap"); err == nil {
		t.Fatal("mode inconnu accepté")
	}
}

func TestDetect_AutoWithoutBwrap(t *testing.T) {
	s, msg, err := Detect(context.Background(), "auto", "/nulle/part/bwrap")
	if s != nil || err != nil || !strings.HasPrefix(msg, "ATTENTION") {
		t.Fatalf("auto sans bwrap : %v %q %v", s, msg, err)
	}
}

func TestDetect_OnWithoutBwrap(t *testing.T) {
	if _, _, err := Detect(context.Background(), "on", "/nulle/part/bwrap"); err == nil {
		t.Fatal("on sans bwrap accepté")
	}
}

func TestDetect_ProbeFails(t *testing.T) {
	skipDarwin(t)
	bin := fakeBwrap(t, true)
	s, msg, err := Detect(context.Background(), "auto", bin)
	if s != nil || err != nil || !strings.Contains(msg, "Permission denied") {
		t.Fatalf("auto, sonde en échec : %v %q %v", s, msg, err)
	}
	if _, _, err := Detect(context.Background(), "on", bin); err == nil {
		t.Fatal("on, sonde en échec : accepté")
	}
}

func TestDetect_ProbeOK(t *testing.T) {
	skipDarwin(t)
	bin := fakeBwrap(t, false)
	s, msg, err := Detect(context.Background(), "auto", bin)
	if err != nil || s == nil || s.Bwrap != bin || !s.Enabled() {
		t.Fatalf("sonde réussie : %v %q %v", s, msg, err)
	}
	if s.Describe() != "bubblewrap" {
		t.Fatalf("Describe = %q", s.Describe())
	}
}

// Protect et Replace passent après Writable : pour bwrap, le dernier
// montage l'emporte — un réglage de Claude reste en lecture dans un dossier
// en écriture, le fichier d'état est une copie.
func TestArgs_ProtectAndReplaceAfterWritable(t *testing.T) {
	s := &Sandbox{Bwrap: "/usr/bin/bwrap"}
	p := Policy{
		Writable: []string{"/h/.claude"},
		Protect:  []string{"/h/.claude/settings.json"},
		Replace:  []Bind{{Src: "/tmp/s/claude.json", Dst: "/h/.claude.json"}},
		Chdir:    "/w",
	}
	args := s.Args(p, []string{"/bin/true"})
	rw := pairIndex(args, "--bind", "/h/.claude", "/h/.claude")
	prot := pairIndex(args, "--ro-bind", "/h/.claude/settings.json", "/h/.claude/settings.json")
	repl := pairIndex(args, "--bind", "/tmp/s/claude.json", "/h/.claude.json")
	chdir := indexOf(args, "--chdir")
	sep := indexOf(args, "--")
	if rw < 0 || prot < 0 || repl < 0 || chdir < 0 || sep < 0 {
		t.Fatalf("arguments incomplets : %q", args)
	}
	if !(rw < repl && repl < prot && prot < chdir && chdir < sep) {
		t.Fatalf("ordre faux (écriture, remplacement, protection, --chdir, --) : %q", args)
	}
}

func TestWrap_ProtectAndReplaceMustExist(t *testing.T) {
	s := &Sandbox{Bwrap: "/opt/bwrap"}
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent")
	file := filepath.Join(dir, "f")
	src := filepath.Join(dir, "src")
	os.WriteFile(file, []byte("{}"), 0o600)
	os.WriteFile(src, []byte("{}"), 0o600)
	for name, p := range map[string]Policy{
		"Protect absent":      {Protect: []string{missing}},
		"Protect relatif":     {Protect: []string{"relatif"}},
		"Replace Src absent":  {Replace: []Bind{{Src: missing, Dst: file}}},
		"Replace Dst absent":  {Replace: []Bind{{Src: src, Dst: missing}}},
		"Replace Src relatif": {Replace: []Bind{{Src: "relatif", Dst: file}}},
		"Replace Dst relatif": {Replace: []Bind{{Src: src, Dst: "relatif"}}},
	} {
		err := s.Wrap(exec.Command("true"), p)
		if err == nil || !strings.HasPrefix(err.Error(), "sandbox: ") {
			t.Errorf("%s : err = %v", name, err)
		}
	}
	cmd := exec.Command("true")
	if err := s.Wrap(cmd, Policy{Protect: []string{file}, Replace: []Bind{{Src: src, Dst: file}}}); err != nil {
		t.Fatal(err)
	}
	if pairIndex(cmd.Args, "--ro-bind", file, file) < 0 || pairIndex(cmd.Args, "--bind", src, file) < 0 {
		t.Fatalf("Protect ou Replace perdu par Wrap : %q", cmd.Args)
	}
}
