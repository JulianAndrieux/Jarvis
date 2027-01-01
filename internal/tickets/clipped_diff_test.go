package tickets

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

func section(p, body string) string {
	return "diff --git a/" + p + " b/" + p + "\n--- a/" + p + "\n+++ b/" + p + "\n@@ -1 +1 @@\n" + body
}

// Ticket « Sécu fichiers-sensibles-masques-par-diff-tronque » : avant la
// coupure, les fichiers sensibles passent en tête, les générés à la fin.
func TestOrderForReview_SensitiveFirstGeneratedLast(t *testing.T) {
	d := section("cmd/jarvisapp/a_data.go", "+a\n") +
		section("cmd/jarvisapp/templates/x_templ.go", "+t\n") +
		section("internal/sandbox/policy.go", "+s\n") +
		section("z.go", "+z\n")
	got := OrderForReview(d)
	want := []string{"internal/sandbox/policy.go", "cmd/jarvisapp/a_data.go", "z.go", "cmd/jarvisapp/templates/x_templ.go"}
	if files := ChangedFiles(got); !reflect.DeepEqual(files, want) {
		t.Errorf("order = %v, want %v", files, want)
	}
	if len(got) != len(d) {
		t.Errorf("length %d, want %d", len(got), len(d))
	}
	a, b := strings.SplitAfter(d, "\n"), strings.SplitAfter(got, "\n")
	sort.Strings(a)
	sort.Strings(b)
	if !reflect.DeepEqual(a, b) {
		t.Error("sections not reproduced byte for byte")
	}
	if !strings.Contains(got, section("internal/sandbox/policy.go", "+s\n")) {
		t.Error("sensitive section altered")
	}
	// Préambule gardé en tête ; texte sans en-tête inchangé.
	if got := OrderForReview("préambule\n" + d); !strings.HasPrefix(got, "préambule\ndiff --git a/internal/sandbox/") {
		t.Errorf("preamble not kept first: %q", got[:60])
	}
	for _, s := range []string{"", "+++ b/x_test.go\n+x", "rien"} {
		if got := OrderForReview(s); got != s {
			t.Errorf("OrderForReview(%q) = %q", s, got)
		}
	}
}

func TestTicket_FilesHiddenAndClipped(t *testing.T) {
	old := Ticket{Diff: "diff --git a/x.go b/x.go\n+x\n"}
	if got := old.Files(); !reflect.DeepEqual(got, []string{"x.go"}) {
		t.Errorf("Files fallback = %v", got)
	}
	if old.DiffClipped() || len(old.HiddenFiles()) != 0 {
		t.Error("unclipped ticket seen clipped")
	}
	tk := Ticket{Diff: "diff --git a/x.go b/x.go\n+x\n…", ChangedFiles: []string{"x.go", "internal/webguard/g.go"}}
	if got := tk.Files(); !reflect.DeepEqual(got, tk.ChangedFiles) {
		t.Errorf("Files = %v", got)
	}
	if got := tk.HiddenFiles(); !reflect.DeepEqual(got, []string{"internal/webguard/g.go"}) {
		t.Errorf("HiddenFiles = %v", got)
	}
	if !tk.DiffClipped() {
		t.Error("DiffClipped = false")
	}
}

// La faille : un gros fichier en tête poussait un fichier sensible après
// la coupure — il disparaissait de la liste et du diff.
func TestManager_ClippedDiffKeepsAllChangedFiles(t *testing.T) {
	big := section("cmd/jarvisapp/a_data.go", strings.Repeat("+x\n", MaxStoredDiff/3+10))
	d := big + section("internal/sandbox/policy.go", "+s\n") + section("x_test.go", "+t\n")
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude = set
	m.Workspace, m.Verifier = &fakeWorkspace{diff: d}, &fakeVerifier{results: []bool{true}}
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "gros", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, PlanReady)
	if err := m.ApprovePlan(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	got := waitTicket(t, s, tk.ID, Review)
	if !slices.Contains(got.ChangedFiles, "internal/sandbox/policy.go") {
		t.Errorf("ChangedFiles = %v, want the sensitive file", got.ChangedFiles)
	}
	if !got.DiffClipped() {
		t.Error("diff not clipped")
	}
	if !slices.Contains(ChangedFiles(got.Diff), "internal/sandbox/policy.go") {
		t.Error("sensitive file cut out of the stored diff")
	}
	// Le gros fichier ordinaire passe après le sensible ; celui qui le suit
	// tombe après la coupure, et la page doit le dire.
	if h := got.HiddenFiles(); !reflect.DeepEqual(h, []string{"x_test.go"}) {
		t.Errorf("HiddenFiles = %v, want [x_test.go]", h)
	}
}

func TestManager_AcceptChangesRefusesEmptyDiff(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "e", Status: Review})
	if err := m.AcceptChanges(ctx, "e"); !errors.Is(err, ErrNoDiff) {
		t.Fatalf("err = %v, want ErrNoDiff", err)
	}
	if strings.Contains(ErrNoDiff.Error(), "introuvable") || strings.Contains(ErrClippedDiffNotConfirmed.Error(), "introuvable") {
		t.Error("messages would turn into a 404")
	}
	time.Sleep(10 * time.Millisecond)
	if got, _, _ := s.Get(ctx, "e"); got.Status != Review {
		t.Errorf("status = %s", got.Status)
	}
	if len(dep.Calls()) != 0 {
		t.Error("deployed an empty diff")
	}
}

func TestManager_AcceptChangesClippedNeedsConfirmation(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "c", Status: Review, Diff: section("x.go", "+x\n") + "\n…"})
	if err := m.AcceptChanges(ctx, "c"); !errors.Is(err, ErrClippedDiffNotConfirmed) {
		t.Fatalf("err = %v, want ErrClippedDiffNotConfirmed", err)
	}
	time.Sleep(10 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Fatal("deployed a clipped diff without confirmation")
	}
	if err := m.AcceptReviewed(ctx, "c", true); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
}

func TestManager_RecoverKeepsModuleTicketFromChangedFiles(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "r", Status: Review, Diff: section("x.go", "+x\n") + "\n…", ChangedFiles: []string{"x.go", "go.mod"}})
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, "r"); got.Status != Review {
		t.Errorf("status = %s, want review (go.mod beyond the cut)", got.Status)
	}
}

func TestManager_ResurrectForgetsChangedFiles(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "x", Status: Cancelled, ChangedFiles: []string{"a.go"}})
	if err := m.Resurrect(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, "x"); len(got.ChangedFiles) != 0 {
		t.Errorf("ChangedFiles = %v", got.ChangedFiles)
	}
}

// testStoreChangedFiles : contrat Fake/Mongo de la liste des fichiers.
func testStoreChangedFiles(t *testing.T, s Store, id string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Truncate(time.Millisecond)
	tk := Ticket{ID: id, Title: "Fichiers", Status: Draft, CreatedAt: now, UpdatedAt: now}
	if err := s.Create(ctx, tk); err != nil {
		t.Fatal(err)
	}
	tk.ChangedFiles = []string{"a.go", "internal/sandbox/p.go"}
	if err := s.Update(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, id); !reflect.DeepEqual(got.ChangedFiles, tk.ChangedFiles) {
		t.Fatalf("ChangedFiles = %v, want %v", got.ChangedFiles, tk.ChangedFiles)
	}
	tk.ChangedFiles = nil
	if err := s.Update(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, id); len(got.ChangedFiles) != 0 {
		t.Fatalf("ChangedFiles after clear = %v", got.ChangedFiles)
	}
}

func TestFakeStore_ChangedFilesContract(t *testing.T) {
	testStoreChangedFiles(t, NewFakeStore(), "t-files")
}
