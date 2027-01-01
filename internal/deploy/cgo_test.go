package deploy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Ticket « Sécu deploy-cgo-include-hors-commit » : un diff qui ajoute du
// cgo n'est jamais mis en service, même validé — rien n'est exporté,
// compilé ni promu.
func TestDeploy_RefusesCgo(t *testing.T) {
	h := newHarness(t)
	h.git.diff = "diff --git a/internal/notes/zz.go b/internal/notes/zz.go\nnew file mode 100644\n--- /dev/null\n+++ b/internal/notes/zz.go\n@@ -0,0 +1,4 @@\n+package notes\n+// #cgo LDFLAGS: -L/home/x/.jarvis/worktrees/t/.cache -lx\n+import \"C\"\n"
	ctx := tickets.WithModuleChangesApproved(context.Background())
	err := h.d.Deploy(ctx, "t1", func(text, detail string) {})
	if !errors.Is(err, tickets.ErrCgoRefused) || !strings.Contains(err.Error(), "internal/notes/zz.go") {
		t.Fatalf("Deploy() = %v, want ErrCgoRefused naming the file", err)
	}
	for _, c := range h.git.calls {
		if c == "export" || c == "build" || c == "promote" {
			t.Errorf("calls = %v: nothing may be exported, built or promoted", h.git.calls)
			break
		}
	}
	if got := read(h.bin); got != "ancienne" {
		t.Errorf("binary = %q, want it untouched", got)
	}
	if _, err := os.Stat(h.marker); err == nil {
		t.Error("deploy marker written")
	}
}

// writeTree écrit files (chemin relatif → contenu) sous dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// La compilation de production se fait sans cgo et sans les réglages C
// de l'hôte.
func TestBuildEnv_DisablesCgoAndDropsCompilerSettings(t *testing.T) {
	env := buildEnv([]string{"PATH=/bin", "CGO_ENABLED=1", "CGO_CFLAGS=-I/abs", "CGO_LDFLAGS=-L/abs -lx",
		"CGO_CPPFLAGS=-I/x", "CC=/evil/cc", "CXX=/evil/cxx", "GOMODCACHE=/m"})
	if v, _ := last(env, "CGO_ENABLED"); v != "0" {
		t.Errorf("CGO_ENABLED = %q, want 0", v)
	}
	for _, k := range []string{"CGO_CFLAGS", "CGO_LDFLAGS", "CGO_CPPFLAGS", "CC", "CXX"} {
		if _, ok := last(env, k); ok {
			t.Errorf("%s passed to go build", k)
		}
	}
	if v, _ := last(env, "GOMODCACHE"); v != "/m" {
		t.Errorf("GOMODCACHE = %q, want /m", v)
	}
	for _, kv := range env {
		if kv == "CGO_ENABLED=1" {
			t.Error("host CGO_ENABLED=1 kept")
		}
	}
}

// Le go tool lui-même voit cgo coupé, quoi que dise l'hôte.
func TestBuildEnv_GoSeesCgoDisabled(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go absent")
	}
	cmd := exec.Command("go", "env", "CGO_ENABLED")
	cmd.Env = buildEnv(append(os.Environ(), "CGO_ENABLED=1"))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "0" {
		t.Errorf("go env CGO_ENABLED = %q, want 0", got)
	}
}

// Un paquet cgo (préambule qui inclut un en-tête hors du commit) est
// refusé avant go build : aucun binaire.
func TestGoBuild_RefusesCgoPackage(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go absent")
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"go.mod":                "module example.com/m\n\ngo 1.25\n",
		"cmd/jarvisapp/main.go": "package main\n\nimport \"example.com/m/internal/notes\"\n\nfunc main() { notes.N() }\n",
		"internal/notes/n.go":   "package notes\n\n/*\n#if __has_include(\"/nonexistent/jarvis/x.h\")\n#include \"/nonexistent/jarvis/x.h\"\n#endif\n*/\nimport \"C\"\n\nfunc N() {}\n",
	})
	out := filepath.Join(t.TempDir(), "bin")
	report, err := GoBuild(context.Background(), dir, out)
	if !errors.Is(err, tickets.ErrCgoRefused) {
		t.Fatalf("GoBuild() = %v, want ErrCgoRefused\n%s", err, report)
	}
	if !strings.Contains(report+err.Error(), "internal/notes/n.go") {
		t.Errorf("report %q / err %v: want the cgo file named", report, err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("binary produced")
	}
}

// Un paquet « _x » importé explicitement est compilé par le go tool (seul
// ./... l'ignore) : sa Go assembly, qui accepte #include par chemin
// absolu, est refusée avant go build.
func TestGoBuild_RefusesAssemblyInUnderscoreDirImportedExplicitly(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go absent")
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"go.mod":                        "module example.com/m\n\ngo 1.25\n",
		"cmd/jarvisapp/main.go":         "package main\n\nimport \"example.com/m/internal/notes/_asm\"\n\nfunc main() { asm.F() }\n",
		"internal/notes/_asm/f.go":      "package asm\n\nfunc F()\n",
		"internal/notes/_asm/f_amd64.s": "#include \"textflag.h\"\n\nTEXT ·F(SB),NOSPLIT,$0\n\tRET\n",
		"internal/notes/_asm/f_arm64.s": "#include \"textflag.h\"\n\nTEXT ·F(SB),NOSPLIT,$0\n\tRET\n",
	})
	out := filepath.Join(t.TempDir(), "bin")
	report, err := GoBuild(context.Background(), dir, out)
	if !errors.Is(err, tickets.ErrCgoRefused) || !strings.Contains(err.Error(), "internal/notes/_asm/f_amd64.s") {
		t.Fatalf("GoBuild() = %v, want ErrCgoRefused naming the assembly\n%s", err, report)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("binary produced")
	}
}

// Même sans le refus de l'arbre, la compilation de production ne compile
// jamais un préambule cgo : l'en-tête hors de l'arbre, qui ferait échouer
// la compilation s'il était inclus, reste sans effet.
func TestBuildEnv_CgoPreambleOutsideTreeNeverCompiled(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go absent")
	}
	outside := filepath.Join(t.TempDir(), "x.h")
	if err := os.WriteFile(outside, []byte("#error header hors du commit inclus\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"go.mod":                "module example.com/m\n\ngo 1.25\n",
		"cmd/jarvisapp/main.go": "package main\n\nimport \"example.com/m/internal/notes\"\n\nfunc main() { notes.N() }\n",
		"internal/notes/n.go":   "package notes\n\nfunc N() {}\n",
		"internal/notes/c.go":   "package notes\n\n/*\n#include \"" + outside + "\"\n*/\nimport \"C\"\n",
	})
	cmd := exec.Command("go", "build", "-o", filepath.Join(t.TempDir(), "bin"), "./cmd/jarvisapp")
	cmd.Dir = dir
	cmd.Env = buildEnv(append(os.Environ(), "CGO_ENABLED=1"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build with buildEnv: %v\n%s (the out-of-tree header was compiled)", err, out)
	}
}

func TestCheckNoCgo(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]string
		refuse bool
	}{
		{"import C", map[string]string{"a/a.go": "package a\n\nimport \"C\"\n"}, true},
		{"grouped import C", map[string]string{"a/a.go": "package a\n\nimport (\n\t\"fmt\"\n\t\"C\"\n)\n\nvar _ = fmt.Sprint\n"}, true},
		{"C file", map[string]string{"x/a.c": "int x;\n"}, true},
		{"header", map[string]string{"x/a.h": "int x;\n"}, true},
		{"assembly", map[string]string{"x/a.s": "TEXT ·f(SB),0,$0\n"}, true},
		{"syso", map[string]string{"x/a.syso": "\x7fELF"}, true},
		// testdata, « _x » et vendor restent compilables par un import
		// explicite (ou le vendoring) : seuls les dossiers « . » ne sont
		// pas importables.
		{"testdata", map[string]string{"testdata/a.c": "int x;\n"}, true},
		{"nested testdata", map[string]string{"x/testdata/a.h": "int x;\n"}, true},
		{"underscore dir assembly", map[string]string{"internal/notes/_asm/f_amd64.s": "#include \"/abs/x.s\"\n"}, true},
		{"underscore dir go import C", map[string]string{"_tmp/a.go": "package a\n\nimport \"C\"\n"}, true},
		{"vendor", map[string]string{"vendor/x/a.c": "int x;\n"}, true},
		{"dot dir", map[string]string{".cache/x.h": "int x;\n"}, false},
		{"string C", map[string]string{"a/a.go": "package a\n\nvar s = \"C\"\n"}, false},
		{"unparsable go", map[string]string{"a/a.go": "package a\n\nfunc {\n"}, false},
		{"plain go", map[string]string{"a/a.go": "package a\n\nimport \"fmt\"\n\nvar _ = fmt.Sprint\n"}, false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		writeTree(t, dir, c.files)
		err := checkNoCgo(dir)
		if c.refuse && !errors.Is(err, tickets.ErrCgoRefused) {
			t.Errorf("%s: checkNoCgo() = %v, want ErrCgoRefused", c.name, err)
		}
		if !c.refuse && err != nil {
			t.Errorf("%s: checkNoCgo() = %v, want nil", c.name, err)
		}
	}
}
