package tickets

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ticket « Sécu relecture-auto-diff-tronque-fichiers-sen » : le diff remis
// au relecteur met les sensibles en tête, ne retire jamais une section
// sensible, et dit ce qu'il ne montre pas en entier.
func TestReviewDiff_OrderClipAndUnseen(t *testing.T) {
	huge := strings.Repeat("+x\n", MaxReviewDiff/3+10)

	small := section("cmd/x.go", "+x\n") + section("internal/sandbox/p.go", "+s\n")
	given, clipped, unseen := ReviewDiff(small, nil, nil)
	if !strings.HasPrefix(given, "diff --git a/internal/sandbox/") || clipped || len(unseen) != 0 {
		t.Errorf("small: prefix %q, clipped %v, unseen %v", given[:40], clipped, unseen)
	}

	d := section("cmd/jarvisapp/a_data.go", huge) + section("internal/sandbox/p.go", "+s\n")
	given, clipped, unseen = ReviewDiff(d, nil, nil)
	if !clipped || len(unseen) != 0 || !strings.HasPrefix(given, "diff --git a/internal/sandbox/") {
		t.Errorf("big ordinary: clipped %v, unseen %v", clipped, unseen)
	}
	if len(given) > MaxReviewDiff+len("\n…") {
		t.Errorf("given length %d", len(given))
	}

	d = section("internal/sandbox/a.go", huge) + section("scripts/deploy.sh", "+d\n")
	_, clipped, unseen = ReviewDiff(d, nil, nil)
	if want := []string{"internal/sandbox/a.go", "scripts/deploy.sh"}; !clipped || !reflect.DeepEqual(unseen, want) {
		t.Errorf("big sensitive: clipped %v, unseen %v, want %v", clipped, unseen, want)
	}

	d = section("internal/sandbox/x_templ.go", "+s\n") + section("cmd/jarvisapp/templates/y.templ", "+templ Y() {}\n") + section("cmd/jarvisapp/templates/y_templ.go", "+g\n")
	given, _, unseen = ReviewDiff(d, nil, []string{"internal/sandbox/x_templ.go", "cmd/jarvisapp/templates/y_templ.go"})
	if !strings.Contains(given, "internal/sandbox/x_templ.go") || strings.Contains(given, "y_templ.go") || len(unseen) != 0 {
		t.Errorf("generated: given %q, unseen %v", given, unseen)
	}
	// Sans preuve (ticket « Sécu relecture-auto-exclusion-templ-go-par-so ») :
	// rien n'est retiré.
	if given, _, _ = ReviewDiff(d, nil, nil); !strings.Contains(given, "y_templ.go") {
		t.Errorf("unproven generated file removed: %q", given)
	}

	// Ticket « Sécu relecture-templ-source-ignoree-hors-diff » : un fichier
	// retiré dont le .templ n'est pas montré en entier rend la relecture
	// incomplète.
	d2 := section("cmd/t/z_templ.go", "+g\n") + section("a.go", "+a\n")
	if _, _, unseen = ReviewDiff(d2, nil, []string{"cmd/t/z_templ.go"}); !reflect.DeepEqual(unseen, []string{"cmd/t/z.templ"}) {
		t.Errorf("templ source absent: unseen %v", unseen)
	}
	d2 = section("cmd/jarvisapp/a_data.go", huge) + section("cmd/t/z.templ", "+t\n") + section("cmd/t/z_templ.go", "+g\n")
	if _, clipped, unseen = ReviewDiff(d2, nil, []string{"cmd/t/z_templ.go"}); !clipped || !slices.Contains(unseen, "cmd/t/z.templ") {
		t.Errorf("templ source clipped: clipped %v, unseen %v", clipped, unseen)
	}

	_, _, unseen = ReviewDiff(section("a.go", "+a\n"), []string{"a.go", "internal/safecmd/z.go"}, nil)
	if !reflect.DeepEqual(unseen, []string{"internal/safecmd/z.go"}) {
		t.Errorf("path outside the diff: unseen %v", unseen)
	}
}

func TestSensitiveOf_DiffThenPaths(t *testing.T) {
	d := section("scripts/a.sh", "+a\n") + section("x.go", "+x\n")
	got := sensitiveOf(d, []string{"x.go", "scripts/a.sh", "internal/sandbox/b.go"})
	if want := []string{"scripts/a.sh", "internal/sandbox/b.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sensitiveOf = %v, want %v", got, want)
	}
}

func TestReviewResult_Incomplete(t *testing.T) {
	for _, c := range []struct {
		r    ReviewResult
		want bool
	}{
		{ReviewResult{Approved: true}, false},
		{ReviewResult{DiffClipped: true}, true},
		{ReviewResult{Unseen: []string{"scripts/a.sh"}}, true},
	} {
		if got := c.r.Incomplete(); got != c.want {
			t.Errorf("%+v.Incomplete() = %v", c.r, got)
		}
	}
}

func TestMultiReviewer_MergesCoverage(t *testing.T) {
	a := &fakeReviewer{results: []ReviewResult{{Approved: true, DiffClipped: true, Unseen: []string{"a"}}}}
	b := &fakeReviewer{results: []ReviewResult{{Approved: true, Unseen: []string{"a", "b"}}}}
	res, err := MultiReviewer{a, b}.Review(context.Background(), ReviewRequest{}, nil)
	if err != nil || !res.DiffClipped || !reflect.DeepEqual(res.Unseen, []string{"a", "b"}) {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

// La faille : en pilote automatique, un diff trop gros pour le relecteur
// cachait les fichiers sensibles placés après la coupure — approuvé, il
// partait en service sans humain. Il attend désormais un clic.
func TestManager_AutopilotNeverDeploysClippedReviewDiff(t *testing.T) {
	huge := strings.Repeat("+x\n", MaxReviewDiff/3+10)
	for name, c := range map[string]struct {
		diff   string
		unseen []string
	}{
		"gros diff anodin puis sandbox": {
			diff: section("cmd/a_big.go", huge) + section("internal/sandbox/policy.go", "+s\n") + section("x_test.go", "+t\n"),
		},
		"sensible au-delà de la coupure": {
			diff:   section("internal/sandbox/a.go", huge) + section("internal/sandbox/b.go", "+s\n") + section("x_test.go", "+t\n"),
			unseen: []string{"internal/sandbox/a.go", "internal/sandbox/b.go"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, s := newManager(&fakeAnalyst{})
			set, _, _, rev := claudeSet()
			m.Claude, m.Autopilot = set, true
			m.Workspace, m.Verifier = &fakeWorkspace{diff: c.diff}, &fakeVerifier{results: []bool{true}}
			dep := &fakeDeployer{}
			m.Deployer, m.DeployPoll = dep, 10*time.Millisecond
			ctx := context.Background()
			tk, _ := m.CreateFor(ctx, "gros", "besoin", "", AgentClaude)
			if err := m.StartAnalysis(ctx, tk.ID); err != nil {
				t.Fatal(err)
			}
			got := waitTicket(t, s, tk.ID, Review)
			deadline := time.Now().Add(2 * time.Second)
			for !hasEvent(got, EventStatus, "attend ta validation") && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
				got, _, _ = s.Get(ctx, tk.ID)
			}
			time.Sleep(100 * time.Millisecond)
			got, _, _ = s.Get(ctx, tk.ID)
			if len(dep.Calls()) != 0 {
				t.Fatal("clipped review diff deployed automatically")
			}
			if got.Status != Review {
				t.Errorf("status = %s, want review", got.Status)
			}
			if got.Review == nil || !got.Review.Approved || !got.Review.DiffClipped {
				t.Errorf("review = %+v", got.Review)
			}
			for _, u := range c.unseen {
				if !slices.Contains(got.Review.Unseen, u) {
					t.Errorf("Unseen = %v, lacks %s", got.Review.Unseen, u)
				}
			}
			reqs := rev.Requests()
			if len(reqs) != 1 {
				t.Fatalf("%d review requests", len(reqs))
			}
			req := reqs[0]
			if !req.DiffClipped || len(req.Diff) > MaxReviewDiff+len("\n…") || !strings.HasPrefix(req.Diff, "diff --git a/internal/sandbox/") {
				t.Errorf("request: clipped %v, length %d, prefix %q", req.DiffClipped, len(req.Diff), req.Diff[:40])
			}
			for _, f := range ChangedFiles(c.diff) {
				if !slices.Contains(req.ChangedFiles, f) {
					t.Errorf("ChangedFiles %v lacks %s", req.ChangedFiles, f)
				}
				if IsSensitivePath(f) && !slices.Contains(req.SensitiveFiles, f) {
					t.Errorf("SensitiveFiles %v lacks %s", req.SensitiveFiles, f)
				}
			}
		})
	}
}

// Défense en profondeur : autoDeploy refuse lui-même une relecture
// incomplète ou absente.
func TestManager_AutoDeployRefusesIncompleteReview(t *testing.T) {
	for name, r := range map[string]*ReviewResult{
		"tronquée": {Approved: true, DiffClipped: true},
		"non vu":   {Approved: true, Unseen: []string{"scripts/a.sh"}},
		"absente":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			m, s := newManager(&fakeAnalyst{})
			m.Autopilot = true
			dep := &fakeDeployer{}
			m.Deployer, m.DeployPoll = dep, time.Millisecond
			ctx := context.Background()
			tk := Ticket{ID: "c", Status: Review, Diff: section("x.go", "+x\n"), Review: r}
			s.Create(ctx, tk)
			m.autoDeploy(ctx, tk)
			time.Sleep(20 * time.Millisecond)
			if len(dep.Calls()) != 0 {
				t.Fatal("deployed an incompletely reviewed diff")
			}
			if got, _, _ := s.Get(ctx, "c"); got.Status != Review {
				t.Errorf("status = %s, want review", got.Status)
			}
		})
	}
}

// Non-régression : un diff sensible vu en entier part toujours seul.
func TestManager_AutopilotDeploysFullySeenSensitiveDiff(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: section("internal/sandbox/p.go", "+s\n") + section("x_test.go", "+t\n")}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, 10*time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "petit", "besoin", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(dep.Calls()) != 1 {
		t.Fatalf("deploys %v", dep.Calls())
	}
	if got, _, _ := s.Get(ctx, tk.ID); got.Review == nil || got.Review.Incomplete() {
		t.Errorf("review = %+v", got.Review)
	}
}
