package tickets

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Ticket « Sécu deploy-export-lien-symbolique-hors-commi » : un lien
// symbolique versionné est repéré dans le diff, signalé sensible, renvoyé à
// l'agent et jamais déployé.

// linkSection : la section de diff git d'un lien nouveau p -> target.
func linkSection(p, target string) string {
	return "diff --git a/" + p + " b/" + p + "\nnew file mode 120000\nindex 0000000..1234567\n--- /dev/null\n+++ b/" + p + "\n@@ -0,0 +1 @@\n+" + target + "\n\\ No newline at end of file\n"
}

func TestSymlinkFiles(t *testing.T) {
	const p = "internal/webapp/zz_templ.go"
	head := "diff --git a/" + p + " b/" + p + "\n"
	body := "--- a/" + p + "\n+++ b/" + p + "\n@@ -1 +1 @@\n+x\n"
	cases := []struct {
		name, diff string
		want       []string
	}{
		{"new link", linkSection(p, "/home/x/.cache/payload.go"), []string{p}},
		{"type change", head + "old mode 100644\nnew mode 120000\nindex abc1234..def5678\n" + body, []string{p}},
		{"link modified", head + "index abc1234..def5678 120000\n" + body, []string{p}},
		{"link deleted", head + "deleted file mode 120000\nindex abc1234..0000000\n--- a/" + p + "\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n", nil},
		{"regular file", head + "new file mode 100644\nindex 0000000..1234567\n" + body, nil},
		{"mode line in content", head + "new file mode 100644\nindex 0000000..1234567\n--- /dev/null\n+++ b/" + p + "\n@@ -0,0 +1 @@\n+new file mode 120000\n", nil},
		{"same link twice", linkSection(p, "/a") + linkSection("b.go", "/b") + linkSection(p, "/c"), []string{p, "b.go"}},
		{"empty", "", nil},
	}
	for _, c := range cases {
		if got := SymlinkFiles(c.diff); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: SymlinkFiles() = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSensitiveFiles_IncludesSymlinks(t *testing.T) {
	d := section("internal/webapp/a.go", "+x\n") + linkSection("internal/webapp/zz_templ.go", "/tmp/p.go")
	if got, want := SensitiveFiles(d), []string{"internal/webapp/zz_templ.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("SensitiveFiles() = %q, want %q", got, want)
	}
}

func TestOrderForReview_SymlinkFirst(t *testing.T) {
	a := section("a.go", "+x\n")
	l := linkSection("zz_templ.go", "/tmp/p.go")
	if got, want := OrderForReview(a+l), l+a; got != want {
		t.Errorf("OrderForReview() =\n%s\nwant\n%s", got, want)
	}
}

// Un lien en tête, coupé par la limite du relecteur, compte parmi les
// sensibles qu'il n'a pas vus en entier.
func TestReviewDiff_SymlinkIsUnseenWhenClipped(t *testing.T) {
	huge := strings.Repeat("/x", MaxReviewDiff)
	d := section("cmd/x.go", "+x\n") + linkSection("internal/webapp/zz_templ.go", huge)
	given, clipped, unseen := ReviewDiff(d, nil, nil)
	if !strings.HasPrefix(given, "diff --git a/internal/webapp/zz_templ.go") {
		t.Errorf("given starts with %q, want the link first", given[:60])
	}
	if !clipped || !slices.Contains(unseen, "internal/webapp/zz_templ.go") {
		t.Errorf("clipped %v, unseen %v: want the link unseen", clipped, unseen)
	}
}

func TestTicket_IsSensitive(t *testing.T) {
	tk := Ticket{Diff: section("internal/webapp/a.go", "+x\n") + linkSection("internal/webapp/zz_templ.go", "/tmp/p.go")}
	for p, want := range map[string]bool{
		"internal/webapp/zz_templ.go": true,
		"internal/webapp/a.go":        false,
		"go.mod":                      true,
	} {
		if got := tk.IsSensitive(p); got != want {
			t.Errorf("IsSensitive(%q) = %v, want %v", p, got, want)
		}
	}
}

// Un diff qui versionne un lien est renvoyé à l'agent, puis le ticket
// échoue s'il persiste : il n'atteint jamais la revue.
func TestManager_SymlinkIsSentBackThenFails(t *testing.T) {
	dev := &fakeDeveloper{summaries: []string{"ok"}}
	diff := linkSection("internal/webapp/zz_templ.go", "/home/x/.cache/go/payload.go") +
		section("internal/webapp/a_test.go", "+func TestA(t *testing.T) {}\n")
	ws := &fakeWorkspace{diff: diff}
	m, s, tk := approvedTicket(t, dev, ws, &fakeVerifier{results: []bool{true}})
	m.ApprovePlan(context.Background(), tk.ID)
	failed := waitTicket(t, s, tk.ID, Failed)

	reqs := dev.Requests()
	if len(reqs) != 2 || !strings.Contains(reqs[1].Feedback, "lien symbolique") || !strings.Contains(reqs[1].Feedback, "internal/webapp/zz_templ.go") {
		t.Errorf("requests = %+v, want a second attempt naming the symlink", reqs)
	}
	ws.mu.Lock()
	for _, c := range ws.commits {
		if strings.HasPrefix(c, "Ticket ") {
			t.Errorf("commit %q: the final commit must not happen", c)
		}
	}
	ws.mu.Unlock()
	if last := failed.Events[len(failed.Events)-1]; !strings.Contains(last.Text, "lien symbolique") {
		t.Errorf("last event = %+v, want the symlink named", last)
	}
}
