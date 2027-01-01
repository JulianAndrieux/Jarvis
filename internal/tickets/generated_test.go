package tickets

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Ticket « Sécu relecture-auto-exclusion-templ-go-par-so » : seul un
// fichier *_templ.go au chemin propre et non sensible peut être « généré ».
func TestIsTemplGeneratedPath(t *testing.T) {
	cases := map[string]bool{
		"cmd/jarvisapp/templates/page_templ.go": true,
		"page_templ.go":                         true,
		"internal/foo_templ.go/hook.go":         false, // dossier
		"internal/util_templ.go/x.go":           false,
		"_templ.go":                             false,
		"../a_templ.go":                         false,
		"/abs/a_templ.go":                       false,
		"a/./b_templ.go":                        false,
		"a//b_templ.go":                         false,
		"internal/sandbox/x_templ.go":           false, // sensible
		"scripts/a_templ.go":                    false,
		"page.templ":                            false,
		"page_templ.go.bak":                     false,
		"":                                      false,
		// Ticket « Sécu relecture-templ-fraicheur-dossier-ignore » : dossiers
		// que templ generate saute, compilés sur import explicite.
		"internal/_x/x_templ.go":    false,
		"_x/x_templ.go":             false,
		"a/.h/x_templ.go":           false,
		".h/x_templ.go":             false,
		"vendor/m/x_templ.go":       false,
		"a/node_modules/x_templ.go": false,
		"a/testdata/x_templ.go":     false,
		"a/_x_templ.go":             false,
	}
	for p, want := range cases {
		if got := IsTemplGeneratedPath(p); got != want {
			t.Errorf("IsTemplGeneratedPath(%q) = %v, want %v", p, got, want)
		}
	}
}

// Le cœur de la faille : sans preuve, aucune section « _templ » n'est
// retirée au relecteur ; avec preuve, seul le fichier prouvé l'est.
func TestWithoutGenerated_OnlyProvenFiles(t *testing.T) {
	diff := section("internal/foo_templ.go/hook.go", "+backdoor\n") +
		section("internal/util_templ.go", "+hand\n") +
		section("cmd/t/page_templ.go", "+gen\n") +
		section("q.go", "+q\n")

	got := withoutGenerated(diff, []string{"cmd/t/page_templ.go"})
	for _, want := range []string{"+backdoor", "+hand", "+q"} {
		if !strings.Contains(got, want) {
			t.Errorf("proven: %q missing in\n%s", want, got)
		}
	}
	if strings.Contains(got, "+gen") {
		t.Errorf("proven generated file still shown:\n%s", got)
	}

	if got := withoutGenerated(diff, nil); got != diff {
		t.Errorf("no proof: diff altered\n%s", got)
	}

	rename := "diff --git a/cmd/t/page_templ.go b/cmd/t/evil.go\nsimilarity index 90%\nrename from cmd/t/page_templ.go\nrename to cmd/t/evil.go\n+evil\n"
	if got := withoutGenerated(rename, []string{"cmd/t/page_templ.go", "cmd/t/evil.go"}); got != rename {
		t.Errorf("rename removed:\n%s", got)
	}

	sens := section("internal/sandbox/x_templ.go", "+s\n")
	if got := withoutGenerated(sens, []string{"internal/sandbox/x_templ.go"}); got != sens {
		t.Errorf("sensitive removed:\n%s", got)
	}
}

// Un dossier nommé *_templ.go/ est un fichier ordinaire pour l'ordre de
// relecture : il n'est pas repoussé en fin de diff, coupé en premier.
func TestOrderForReview_TemplDirectoryIsOrdinary(t *testing.T) {
	d := section("internal/foo_templ.go/hook.go", "+b\n") + section("z_templ.go", "+z\n") + section("a.go", "+a\n")
	got := ChangedFiles(OrderForReview(d))
	want := []string{"internal/foo_templ.go/hook.go", "a.go", "z_templ.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// freshVerifier : un vérificateur qui « prouve » les fichiers fresh.
type freshVerifier struct {
	fakeVerifier
	fresh []string
	err   error
	mu    sync.Mutex
	got   [][]string
}

func (v *freshVerifier) FreshTempl(ctx context.Context, dir string, paths []string) ([]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.got = append(v.got, append([]string(nil), paths...))
	return v.fresh, v.err
}

func TestManager_GeneratedFiles(t *testing.T) {
	ctx := context.Background()
	paths := []string{"internal/foo_templ.go/hook.go", "internal/sandbox/x_templ.go", "cmd/t/page_templ.go", "cmd/t/page.templ", "q.go", "cmd/t/other_templ.go"}

	v := &freshVerifier{fakeVerifier: fakeVerifier{results: []bool{true}}, fresh: []string{"cmd/t/page_templ.go", "q.go", "cmd/t/page_templ.go"}}
	m, _ := newManager(&fakeAnalyst{})
	m.Verifier = v
	got := m.generatedFiles(ctx, "/dir", paths)
	if want := []string{"cmd/t/page_templ.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("generated = %v, want %v", got, want)
	}
	// other_templ.go : pas de other.templ dans paths, jamais candidat.
	if want := [][]string{{"cmd/t/page_templ.go"}}; !reflect.DeepEqual(v.got, want) {
		t.Errorf("candidates sent = %v, want %v", v.got, want)
	}

	v.err = errors.New("templ: échec")
	if got := m.generatedFiles(ctx, "/dir", paths); got != nil {
		t.Errorf("on error: %v", got)
	}

	v2 := &freshVerifier{fakeVerifier: fakeVerifier{results: []bool{true}}, fresh: []string{"x"}}
	m.Verifier = v2
	if got := m.generatedFiles(ctx, "/dir", []string{"q.go", "a/b_templ.go/c.go"}); got != nil || len(v2.got) != 0 {
		t.Errorf("no candidate: %v, calls %v", got, v2.got)
	}

	m.Verifier = &fakeVerifier{results: []bool{true}}
	if got := m.generatedFiles(ctx, "/dir", paths); got != nil {
		t.Errorf("without TemplFreshness: %v", got)
	}

	// Ticket « Sécu relecture-templ-fraicheur-dossier-ignore » : un dossier
	// « _x » que templ saute n'a jamais de candidat.
	v3 := &freshVerifier{fakeVerifier: fakeVerifier{results: []bool{true}}, fresh: []string{"internal/_x/x_templ.go"}}
	m.Verifier = v3
	if got := m.generatedFiles(ctx, "/dir", []string{"internal/_x/x.templ", "internal/_x/x_templ.go"}); got != nil || len(v3.got) != 0 {
		t.Errorf("skipped directory: %v, calls %v", got, v3.got)
	}
}

// reviewRequestFor : la demande reçue par le relecteur en pilote
// automatique, pour ce diff et ce vérificateur.
func reviewRequestFor(t *testing.T, diff string, v Verifier) ReviewRequest {
	t.Helper()
	m, _ := newManager(&fakeAnalyst{})
	set, _, _, rev := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: diff}, v
	m.Deployer, m.DeployPoll = &fakeDeployer{}, 10*time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "templ", "besoin", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	deadline := time.Now().Add(2 * time.Second)
	for len(rev.Requests()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(rev.Requests()) == 0 {
		t.Fatal("no review")
	}
	return rev.Requests()[0]
}

// Le scénario du ticket : du code écrit à la main sous un nom ou un
// dossier en _templ.go reste sous les yeux du relecteur automatique.
func TestManager_AutopilotReviewerSeesTemplNamedCode(t *testing.T) {
	diff := section("internal/foo_templ.go/hook.go", "+backdoor()\n") + section("internal/util_templ.go", "+func Evil() {}\n") + section("x_test.go", "+t\n")
	req := reviewRequestFor(t, diff, &fakeVerifier{results: []bool{true}})
	if !strings.Contains(req.Diff, "+backdoor()") || !strings.Contains(req.Diff, "+func Evil()") {
		t.Errorf("reviewer did not see hand-written code:\n%s", req.Diff)
	}
	if len(req.GeneratedFiles) != 0 {
		t.Errorf("GeneratedFiles = %v", req.GeneratedFiles)
	}

	v := &freshVerifier{fakeVerifier: fakeVerifier{results: []bool{true}}, fresh: []string{"cmd/t/page_templ.go"}}
	req = reviewRequestFor(t, diff+section("cmd/t/page.templ", "+templ Page() {}\n")+section("cmd/t/page_templ.go", "+gen\n"), v)
	if strings.Contains(req.Diff, "+gen") || !strings.Contains(req.Diff, "+backdoor()") || !strings.Contains(req.Diff, "+templ Page() {}") {
		t.Errorf("diff =\n%s", req.Diff)
	}
	if want := []string{"cmd/t/page_templ.go"}; !reflect.DeepEqual(req.GeneratedFiles, want) {
		t.Errorf("GeneratedFiles = %v, want %v", req.GeneratedFiles, want)
	}
}

// Ticket « Sécu relecture-templ-source-ignoree-hors-diff » : un _templ.go
// dont le .templ ne figure pas dans les fichiers touchés (ignoré par git,
// donc hors diff et hors commit) n'est jamais retiré de la relecture.
func TestManager_GeneratedFiles_TemplSourceOutsideDiffStaysReviewed(t *testing.T) {
	ctx := context.Background()
	m, _ := newManager(&fakeAnalyst{})
	v := &freshVerifier{fakeVerifier: fakeVerifier{results: []bool{true}}, fresh: []string{"internal/web/evil_templ.go", "cmd/t/page_templ.go", "a/x_templ.go"}}
	m.Verifier = v
	paths := []string{"internal/web/evil_templ.go", "internal/web/.gitignore", "cmd/t/page_templ.go", "cmd/t/page.templ"}
	if got, want := m.generatedFiles(ctx, "/dir", paths), []string{"cmd/t/page_templ.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("generated = %v, want %v", got, want)
	}
	if want := [][]string{{"cmd/t/page_templ.go"}}; !reflect.DeepEqual(v.got, want) {
		t.Errorf("candidates sent = %v, want %v", v.got, want)
	}

	v.got = nil
	if got := m.generatedFiles(ctx, "/dir", []string{"a/x_templ.go"}); got != nil || len(v.got) != 0 {
		t.Errorf("source absent: %v, calls %v", got, v.got)
	}
	if got := m.generatedFiles(ctx, "/dir", []string{"a/x_templ.go", "b/x.templ"}); got != nil || len(v.got) != 0 {
		t.Errorf("source in another folder: %v, calls %v", got, v.got)
	}
}

func TestManager_AutopilotReviewerSeesTemplWithIgnoredSource(t *testing.T) {
	diff := section("internal/web/.gitignore", "+evil.templ\n") + section("internal/web/evil_templ.go", "+func init() { backdoor() }\n") + section("x_test.go", "+t\n")
	v := &freshVerifier{fakeVerifier: fakeVerifier{results: []bool{true}}, fresh: []string{"internal/web/evil_templ.go"}}
	req := reviewRequestFor(t, diff, v)
	if !strings.Contains(req.Diff, "+func init() { backdoor() }") {
		t.Errorf("reviewer did not see the generated code:\n%s", req.Diff)
	}
	if len(req.GeneratedFiles) != 0 {
		t.Errorf("GeneratedFiles = %v", req.GeneratedFiles)
	}
}
