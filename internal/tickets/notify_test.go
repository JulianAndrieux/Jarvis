package tickets

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// statusRecorder enregistre les statuts annoncés par OnStatus.
type statusRecorder struct {
	mu   sync.Mutex
	seen []Status
}

func (r *statusRecorder) hook(t Ticket) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, t.Status)
}

func (r *statusRecorder) get() []Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Status(nil), r.seen...)
}

func (r *statusRecorder) count(st Status) int {
	n := 0
	for _, s := range r.get() {
		if s == st {
			n++
		}
	}
	return n
}

func settle() { time.Sleep(30 * time.Millisecond) }

// notifyReviewTicket : reviewTicket, avec le crochet posé dès le départ
// (le poser après coup ferait une course avec les goroutines du ticket).
func notifyReviewTicket(t *testing.T, rec *statusRecorder, dep Deployer) (*Manager, *FakeStore, Ticket) {
	t.Helper()
	m, s := newManager(&fakeAnalyst{plan: "## Étapes\n1. x"})
	m.OnStatus = rec.hook
	m.Developer, m.Workspace, m.Verifier = &fakeDeveloper{summaries: []string{"fait"}}, &fakeWorkspace{diff: "+x"}, &fakeVerifier{results: []bool{true}}
	m.Deployer, m.DeployPoll = dep, 10*time.Millisecond
	tk, _ := m.Create(context.Background(), "T", "besoin", "critère")
	m.StartAnalysis(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, PlanReady)
	m.ApprovePlan(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Review)
	settle()
	return m, s, tk
}

func TestNotify_PlanReadyOnlyWithoutAutopilot(t *testing.T) {
	m, s := newManager(&fakeAnalyst{plan: "p"})
	rec := &statusRecorder{}
	m.OnStatus = rec.hook
	tk, _ := m.Create(context.Background(), "T", "b", "")
	m.StartAnalysis(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, PlanReady)
	settle()
	if got := rec.get(); len(got) != 1 || got[0] != PlanReady {
		t.Fatalf("annoncés = %v", got)
	}

	// Pilote automatique : le plan n'attend personne.
	m2, s2 := newManager(&fakeAnalyst{plan: "p"})
	rec2 := &statusRecorder{}
	m2.OnStatus, m2.Autopilot = rec2.hook, true
	tk2, _ := m2.Create(context.Background(), "T", "b", "")
	m2.StartAnalysis(context.Background(), tk2.ID)
	waitTicket(t, s2, tk2.ID, PlanApproved)
	settle()
	if rec2.count(PlanReady) != 0 {
		t.Fatalf("plan annoncé sous pilote automatique : %v", rec2.get())
	}
}

func TestNotify_AnalysisFailure(t *testing.T) {
	m, s := newManager(&fakeAnalyst{err: errors.New("llm down")})
	rec := &statusRecorder{}
	m.OnStatus = rec.hook
	tk, _ := m.Create(context.Background(), "T", "b", "")
	m.StartAnalysis(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Failed)
	settle()
	if rec.count(Failed) != 1 {
		t.Fatalf("annoncés = %v", rec.get())
	}
}

func TestNotify_DiffReadyAndDeployment(t *testing.T) {
	rec := &statusRecorder{}
	m, s, tk := notifyReviewTicket(t, rec, &fakeDeployer{})
	if rec.count(PlanReady) != 1 || rec.count(Review) != 1 {
		t.Fatalf("diff à valider : %v", rec.get())
	}
	m.AcceptChanges(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	if err := m.ConfirmDeployment(context.Background(), tk.ID, "abc1234"); err != nil {
		t.Fatal(err)
	}
	if rec.count(Deployed) != 1 {
		t.Fatalf("déployé : %v", rec.get())
	}
}

func TestNotify_DeploymentRolledBackAndDeployFailure(t *testing.T) {
	rec := &statusRecorder{}
	m, s, tk := notifyReviewTicket(t, rec, &fakeDeployer{})
	m.AcceptChanges(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	if err := m.DeploymentRolledBack(context.Background(), tk.ID, "exit 2"); err != nil {
		t.Fatal(err)
	}
	if rec.count(Review) != 2 {
		t.Fatalf("retour arrière : %v", rec.get())
	}

	rec2 := &statusRecorder{}
	m2, _, tk2 := notifyReviewTicket(t, rec2, &fakeDeployer{err: errors.New("conflit")})
	m2.AcceptChanges(context.Background(), tk2.ID)
	deadline := time.Now().Add(2 * time.Second)
	for rec2.count(Review) < 2 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if rec2.count(Review) != 2 {
		t.Fatalf("échec du déploiement : %v", rec2.get())
	}
}

func TestNotify_RecoverStartedDeploymentBackToReview(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	rec := &statusRecorder{}
	m.OnStatus = rec.hook
	m.Deployer = &fakeDeployer{}
	seedDeploying(t, s, "d1", time.Now().Add(-time.Hour), time.Now().Add(-time.Minute))
	if _, err := m.RecoverOrphaned(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec.count(Review) != 1 {
		t.Fatalf("annoncés = %v", rec.get())
	}
}

// Pilote automatique : le diff part en service, personne n'est sollicité.
func TestNotify_AutopilotDeploysWithoutWaiting(t *testing.T) {
	m, _ := newManager(&fakeAnalyst{})
	rec := &statusRecorder{}
	m.OnStatus = rec.hook
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, 10*time.Millisecond
	tk, _ := m.CreateFor(context.Background(), "auto", "besoin", "", AgentClaude)
	m.StartAnalysis(context.Background(), tk.ID)
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	settle()
	if got := rec.get(); len(got) != 0 {
		t.Fatalf("annoncés sous pilote automatique : %v", got)
	}
}

// Pilote automatique, relecture refusée : un échec, annoncé une fois.
func TestNotify_AutopilotRejectedIsAFailure(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	rec := &statusRecorder{}
	m.OnStatus = rec.hook
	set, _, _, _ := claudeSet()
	set.Reviewer = &fakeReviewer{results: []ReviewResult{{Approved: false, Summary: "bug"}}}
	m.Claude, m.Autopilot, m.MaxReviewRounds = set, true, 1
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
	m.Deployer = &fakeDeployer{}
	tk, _ := m.CreateFor(context.Background(), "auto", "besoin", "", AgentClaude)
	m.StartAnalysis(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Failed)
	settle()
	if rec.count(Failed) != 1 || rec.count(Review) != 0 || rec.count(PlanReady) != 0 {
		t.Fatalf("annoncés = %v", rec.get())
	}
}

// Un crochet qui panique ne casse pas le cycle du ticket.
func TestNotify_PanickingHookIsContained(t *testing.T) {
	m, s := newManager(&fakeAnalyst{plan: "p"})
	m.OnStatus = func(Ticket) { panic("aïe") }
	tk, _ := m.Create(context.Background(), "T", "b", "")
	m.StartAnalysis(context.Background(), tk.ID)
	got := waitTicket(t, s, tk.ID, PlanReady)
	settle()
	if !hasEvent(got, EventPlan, "Plan proposé") {
		t.Fatalf("fil = %+v", got.Events)
	}
}
