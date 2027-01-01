package tickets

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ticket « Sécu relecture-diff-masque-par-gitattributes » : une section
// sensible qui ne montre aucune ligne de code n'a pas été vue.
func TestReviewDiff_CodelessSensitiveSectionIsUnseen(t *testing.T) {
	bin := "diff --git a/internal/deploy/x.go b/internal/deploy/x.go\nindex 1111111..2222222 100644\nBinary files a/internal/deploy/x.go and b/internal/deploy/x.go differ\n"
	patch := "diff --git a/scripts/s.sh b/scripts/s.sh\nindex 1111111..2222222 100644\nGIT binary patch\nliteral 3\nKcmZ?wb^rev\n\nliteral 0\nKcmV+b0RR6000031\n\n"
	mode := "diff --git a/scripts/m.sh b/scripts/m.sh\nold mode 100644\nnew mode 100755\n"
	pngBin := "diff --git a/a.png b/a.png\nindex 1111111..2222222 100644\nBinary files a/a.png and b/a.png differ\n"
	for name, c := range map[string]struct {
		diff   string
		unseen []string
	}{
		"Binary files":          {bin + section("a.go", "+a\n"), []string{"internal/deploy/x.go"}},
		"GIT binary patch":      {patch + section("a.go", "+a\n"), []string{"scripts/s.sh"}},
		"sans hunk":             {mode + section("a.go", "+a\n"), []string{"scripts/m.sh"}},
		"binaire non sensible":  {pngBin + section("a.go", "+a\n"), nil},
		"sensible avec hunk":    {section("internal/sandbox/p.go", "+s\n"), nil},
		"marqueur dans un hunk": {section("internal/sandbox/p.go", "+Binary files x differ\n+GIT binary patch\n"), nil},
		"une section sur deux":  {bin + section("internal/deploy/x.go", "+x\n"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, clipped, unseen := ReviewDiff(c.diff, nil, nil)
			if clipped {
				t.Error("clipped")
			}
			if !reflect.DeepEqual(unseen, c.unseen) {
				t.Errorf("unseen = %v, want %v", unseen, c.unseen)
			}
		})
	}
}

// Des attributs git changent ce que montrent les diffs — jamais mis en
// service sans le clic de l'utilisateur.
const gitAttrTicketDiff = "diff --git a/.gitattributes b/.gitattributes\nnew file mode 100644\n--- /dev/null\n+++ b/.gitattributes\n@@ -0,0 +1 @@\n+internal/deploy/** -diff\ndiff --git a/internal/deploy/x.go b/internal/deploy/x.go\n--- a/internal/deploy/x.go\n+++ b/internal/deploy/x.go\n@@ -1 +1 @@\n-func Old() {}\n+func New() {}\n" + "diff --git a/internal/deploy/x_test.go b/internal/deploy/x_test.go\n--- a/internal/deploy/x_test.go\n+++ b/internal/deploy/x_test.go\n@@ -1 +1 @@\n+t\n"

func TestManager_AutopilotHoldsGitattributesChangesForValidation(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: gitAttrTicketDiff}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Review)
	time.Sleep(20 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Fatal("a .gitattributes change was deployed without the user's validation")
	}
	got, _, _ := s.Get(ctx, tk.ID)
	if got.Status != Review {
		t.Errorf("status = %s, want review", got.Status)
	}
	if !strings.Contains(got.Diff, "+func New() {}") {
		t.Errorf("diff does not show the code: %q", got.Diff)
	}
	found := false
	for _, e := range got.Events {
		found = found || (strings.Contains(e.Text, ".gitattributes") && strings.Contains(e.Text, "attend ta validation"))
	}
	if !found {
		t.Errorf("thread does not say .gitattributes waits for validation: %+v", got.Events)
	}
	if err := m.AcceptChanges(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
	if a := dep.Approved(); len(a) != 1 || !a[0] {
		t.Errorf("deploys after the click: %v, want one carrying the approval", a)
	}
}

// Défense en profondeur seule : une section sensible réduite à « Binary
// files … differ » n'a pas été relue.
func TestManager_AutopilotHoldsBinaryMaskedSensitiveDiff(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	bin := "diff --git a/internal/deploy/x.go b/internal/deploy/x.go\nindex 1111111..2222222 100644\nBinary files a/internal/deploy/x.go and b/internal/deploy/x.go differ\n"
	m.Workspace, m.Verifier = &fakeWorkspace{diff: bin + section("x_test.go", "+t\n")}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	got := waitTicket(t, s, tk.ID, Review)
	deadline := time.Now().Add(2 * time.Second)
	for !hasEvent(got, EventStatus, "n'en a vu qu'une partie") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		got, _, _ = s.Get(ctx, tk.ID)
	}
	time.Sleep(20 * time.Millisecond)
	got, _, _ = s.Get(ctx, tk.ID)
	if len(dep.Calls()) != 0 {
		t.Fatal("a binary-masked sensitive diff was deployed automatically")
	}
	if got.Status != Review {
		t.Errorf("status = %s, want review", got.Status)
	}
	if got.Review == nil || !got.Review.Incomplete() || !slices.Contains(got.Review.Unseen, "internal/deploy/x.go") {
		t.Errorf("review = %+v", got.Review)
	}
	if !hasEvent(got, EventStatus, "n'en a vu qu'une partie") {
		t.Errorf("thread: %+v", got.Events)
	}
}

func TestManager_UnattendedRestartKeepsGitattributesReviewTickets(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "r", Status: Review, Diff: gitAttrTicketDiff})
	if n, err := m.RecoverOrphaned(ctx); n != 0 || err != nil {
		t.Fatalf("RecoverOrphaned = %d, %v, want 0", n, err)
	}
	if got, _, _ := s.Get(ctx, "r"); got.Status != Review {
		t.Errorf("gitattributes ticket = %s, want review", got.Status)
	}
}

func TestManager_GitattributesRefusalHoldsForApproval(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	dep := &fakeDeployer{refuseGitAttributes: true}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "d", Status: Deploying, Diff: gitAttrTicketDiff})
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
	got := waitTicket(t, s, "d", Review)
	if !hasEvent(got, EventError, "valide le diff") {
		t.Errorf("thread: %+v", got.Events)
	}
}
