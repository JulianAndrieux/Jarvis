package tickets

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// Ticket « Sécu deploy-cgo-include-hors-commit » : un diff qui ajoute du
// cgo (import "C", directive #cgo) ou un source non Go est repéré, renvoyé
// à l'agent et jamais déployé.

// deletedSection : la section de diff git qui supprime p.
func deletedSection(p string) string {
	return "diff --git a/" + p + " b/" + p + "\ndeleted file mode 100644\nindex 1234567..0000000\n--- a/" + p + "\n+++ /dev/null\n@@ -1 +0,0 @@\n-int x;\n"
}

// newSection : la section de diff git qui crée p avec body (lignes « + »).
func newSection(p, body string) string {
	return "diff --git a/" + p + " b/" + p + "\nnew file mode 100644\nindex 0000000..1234567\n--- /dev/null\n+++ b/" + p + "\n@@ -0,0 +1 @@\n" + body
}

func TestCgoFiles(t *testing.T) {
	const g = "internal/notes/n.go"
	cases := []struct {
		name, diff string
		want       []string
	}{
		{"import C", section(g, "+import \"C\"\n"), []string{g}},
		{"grouped import", section(g, "+import (\n+\t\"fmt\"\n+\t\"C\"\n+)\n"), []string{g}},
		{"named import", section(g, "+import C \"C\"\n"), []string{g}},
		{"cgo CFLAGS", section(g, "+// #cgo CFLAGS: -I/abs\n"), []string{g}},
		{"cgo LDFLAGS in block comment", section(g, "+ * #cgo LDFLAGS: -lx\n"), []string{g}},
		{"cgo pkg-config", section(g, "+#cgo pkg-config: x\n"), []string{g}},
		{"new C file", newSection("internal/x/a.c", "+int x;\n"), []string{"internal/x/a.c"}},
		{"header modified", section("a.h", "+int y;\n"), []string{"a.h"}},
		{"binary syso", "diff --git a/a.syso b/a.syso\nnew file mode 100644\nindex 0000000..1234567\nBinary files /dev/null and b/a.syso differ\n", []string{"a.syso"}},
		{"assembly", section("a.s", "+TEXT ·f(SB),0,$0\n"), []string{"a.s"}},
		{"removed import", section(g, "-import \"C\"\n"), nil},
		{"string C", section(g, "+var s = \"C\"\n"), nil},
		{"markdown", section("doc.md", "+import \"C\"\n"), nil},
		{"file header", section(g, "++++ b/x.go\n"), nil},
		// testdata, « _x » et vendor restent compilables par un import
		// explicite : seuls les dossiers « . » sont exemptés.
		{"testdata C", newSection("testdata/a.c", "+int x;\n"), []string{"testdata/a.c"}},
		{"nested testdata header", newSection("a/testdata/b.h", "+int x;\n"), []string{"a/testdata/b.h"}},
		{"underscore dir assembly", newSection("internal/x/_asm/f_amd64.s", "+#include \"/abs/x.s\"\n"), []string{"internal/x/_asm/f_amd64.s"}},
		{"underscore dir go import C", section("internal/x/_c/a.go", "+import \"C\"\n"), []string{"internal/x/_c/a.go"}},
		{"testdata syso", "diff --git a/x/testdata/a.syso b/x/testdata/a.syso\nnew file mode 100644\nBinary files /dev/null and b/x/testdata/a.syso differ\n", []string{"x/testdata/a.syso"}},
		{"dot dir header", newSection(".cache/x.h", "+int x;\n"), nil},
		{"C deleted", deletedSection("a.c"), nil},
		{"go deleted with import C", "diff --git a/" + g + " b/" + g + "\ndeleted file mode 100644\n--- a/" + g + "\n+++ /dev/null\n@@ -1 +0,0 @@\n-import \"C\"\n", nil},
		{"no duplicate, order kept", section(g, "+import \"C\"\n") + section("b.c", "+x\n") + section(g, "+// #cgo LDFLAGS: -lx\n"), []string{g, "b.c"}},
		{"empty", "", nil},
	}
	for _, c := range cases {
		if got := CgoFiles(c.diff); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: CgoFiles() = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIsNonGoSourcePath(t *testing.T) {
	for p, want := range map[string]bool{
		"a.c": true, "x/a.h": true, "x/a.s": true, "x/a.S": true, "x/a.syso": true, "x/a.cpp": true, "x/a.swig": true,
		"x/a.go": false, "x/a.md": false, "testdata/a.c": true, "x/testdata/a.h": true,
		"_tmp/a.c": true, "x/_asm/a.s": true, "vendor/x/a.c": true, ".cache/x.h": false, "x/.y/a.s": false,
	} {
		if got := IsNonGoSourcePath(p); got != want {
			t.Errorf("IsNonGoSourcePath(%q) = %v, want %v", p, got, want)
		}
	}
}

// Un diff qui ajoute du cgo est renvoyé à l'agent, puis le ticket échoue
// s'il persiste : il n'atteint jamais la revue.
func TestManager_CgoIsSentBackThenFails(t *testing.T) {
	dev := &fakeDeveloper{summaries: []string{"ok"}}
	diff := section("internal/notes/n.go", "+import \"C\"\n") +
		section("internal/notes/n_test.go", "+func TestN(t *testing.T) {}\n")
	ws := &fakeWorkspace{diff: diff}
	m, s, tk := approvedTicket(t, dev, ws, &fakeVerifier{results: []bool{true}})
	m.ApprovePlan(context.Background(), tk.ID)
	failed := waitTicket(t, s, tk.ID, Failed)

	reqs := dev.Requests()
	if len(reqs) != 2 || !strings.Contains(reqs[1].Feedback, "cgo") || !strings.Contains(reqs[1].Feedback, "internal/notes/n.go") {
		t.Errorf("requests = %+v, want a second attempt naming the cgo file", reqs)
	}
	ws.mu.Lock()
	for _, c := range ws.commits {
		if strings.HasPrefix(c, "Ticket ") {
			t.Errorf("commit %q: the final commit must not happen", c)
		}
	}
	ws.mu.Unlock()
	if last := failed.Events[len(failed.Events)-1]; !strings.Contains(last.Text, "cgo") {
		t.Errorf("last event = %+v, want cgo named", last)
	}
}
