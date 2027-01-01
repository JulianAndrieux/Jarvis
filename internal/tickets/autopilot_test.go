package tickets

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/gate"
)

// Jalon 41 : un agent par ticket (Claude Code ou modèle local), pilote
// automatique (plan et diff validés sans l'utilisateur) et relève des
// brouillons.

func claudeSet() (*AgentSet, *fakeAnalyst, *fakeDeveloper, *fakeReviewer) {
	a := &fakeAnalyst{plan: "## Plan de Claude"}
	d := &fakeDeveloper{summaries: []string{"fait par Claude"}}
	r := &fakeReviewer{results: []ReviewResult{{Approved: true, Summary: "RAS"}}}
	return &AgentSet{Analyst: a, Developer: d, Reviewer: r}, a, d, r
}

func TestManager_EachTicketUsesItsAgent(t *testing.T) {
	local := &fakeAnalyst{plan: "## Plan local"}
	m, s := newManager(local)
	set, claude, _, _ := claudeSet()
	m.Claude = set
	g := gate.New(1)
	var profiles []string
	g.Switch = func(ctx context.Context, p string) error { profiles = append(profiles, p); return nil }
	m.Gate = g
	ctx := context.Background()

	tc, err := m.CreateFor(ctx, "par Claude", "besoin", "", AgentClaude)
	if err != nil || tc.Agent != AgentClaude {
		t.Fatalf("CreateFor = %+v, %v", tc, err)
	}
	m.StartAnalysis(ctx, tc.ID)
	if got := waitTicket(t, s, tc.ID, PlanReady); got.Plan != "## Plan de Claude" {
		t.Errorf("plan = %q, want Claude's", got.Plan)
	}
	if len(local.Requests()) != 0 || len(claude.Requests()) != 1 {
		t.Errorf("analyses: local %d, claude %d", len(local.Requests()), len(claude.Requests()))
	}
	if len(profiles) != 0 {
		t.Errorf("a Claude ticket switched the local models to %v", profiles)
	}

	m.Cancel(ctx, tc.ID) // un ticket à la fois : libère la file
	tl, _ := m.Create(ctx, "en local", "besoin", "")
	if tl.Agent != AgentLocal {
		t.Errorf("default agent = %q, want local", tl.Agent)
	}
	m.StartAnalysis(ctx, tl.ID)
	if got := waitTicket(t, s, tl.ID, PlanReady); got.Plan != "## Plan local" || len(profiles) != 1 {
		t.Errorf("local ticket: plan %q, profiles %v", got.Plan, profiles)
	}

	m.DefaultAgent = AgentClaude
	if tk, _ := m.Create(ctx, "défaut", "", ""); tk.Agent != AgentClaude {
		t.Errorf("DefaultAgent ignored: %q", tk.Agent)
	}
	if _, err := m.CreateFor(ctx, "x", "", "", "gpt"); err == nil {
		t.Error("unknown agent accepted")
	}
	m.Claude = nil
	if _, err := m.CreateFor(ctx, "x", "", "", AgentClaude); err == nil {
		t.Error("Claude ticket accepted while Claude is not configured")
	}
}

func TestManager_SetAgentOnlyWhenIdle(t *testing.T) {
	m, s := newManager(&fakeAnalyst{plan: "p", proceed: make(chan struct{})})
	set, _, _, _ := claudeSet()
	m.Claude = set
	ctx := context.Background()
	tk, _ := m.Create(ctx, "t", "", "")
	if err := m.SetAgent(ctx, tk.ID, AgentClaude); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, tk.ID); got.Agent != AgentClaude || !hasEvent(got, EventStatus, "Claude") {
		t.Errorf("agent = %q, events %+v", got.Agent, got.Events)
	}
	m.SetAgent(ctx, tk.ID, AgentLocal)
	m.StartAnalysis(ctx, tk.ID)
	if err := m.SetAgent(ctx, tk.ID, AgentClaude); err == nil {
		t.Error("agent changed while the agent is working")
	}
}

// Pilote automatique : plan validé, développé, relu, déployé — sans
// l'utilisateur, seulement si la vérification et la relecture passent.
func TestManager_AutopilotGoesAllTheWayToDeployment(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, dev, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, 10*time.Millisecond
	ctx := context.Background()

	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(dep.Calls()) != 1 || len(dev.Requests()) != 1 || dev.Requests()[0].Plan != "## Plan de Claude" {
		t.Fatalf("deploys %v, dev requests %+v", dep.Calls(), dev.Requests())
	}
	got, _, _ := s.Get(ctx, tk.ID)
	for _, want := range []string{"Plan validé automatiquement", "Déploiement automatique"} {
		if !hasEvent(got, EventStatus, want) {
			t.Errorf("thread lacks %q: %+v", want, got.Events)
		}
	}
}

// Personne ne relit : un travail refusé par le relecteur n'est pas mis en
// service et n'attend personne, il passe en échec (donc relancé).
func TestManager_AutopilotFailsWithoutApproval(t *testing.T) {
	for name, rev := range map[string]Reviewer{
		"rejected":    &fakeReviewer{results: []ReviewResult{{Approved: false, Summary: "bug"}}},
		"no reviewer": nil,
	} {
		t.Run(name, func(t *testing.T) {
			m, s := newManager(&fakeAnalyst{})
			set, _, _, _ := claudeSet()
			set.Reviewer = rev
			m.Claude, m.Autopilot, m.MaxReviewRounds = set, true, 1
			m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
			dep := &fakeDeployer{}
			m.Deployer = dep
			ctx := context.Background()
			tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
			m.StartAnalysis(ctx, tk.ID)
			got := waitTicket(t, s, tk.ID, Failed)
			time.Sleep(20 * time.Millisecond)
			if len(dep.Calls()) != 0 {
				t.Error("deployed without an approved review")
			}
			if !hasEvent(got, EventError, "Non déployé") {
				t.Errorf("thread does not say why it stopped: %+v", got.Events)
			}
		})
	}
}

func TestManager_WithoutAutopilotThePlanWaits(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, dev, _ := claudeSet()
	m.Claude = set
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+x"}, &fakeVerifier{results: []bool{true}}
	tk, _ := m.CreateFor(context.Background(), "t", "", "", AgentClaude)
	m.StartAnalysis(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, PlanReady)
	time.Sleep(20 * time.Millisecond)
	if len(dev.Requests()) != 0 {
		t.Error("developed without the plan being approved")
	}
}

// Relève : le plus ancien brouillon, un seul ticket en cours à la fois.
func TestManager_PickUpStartsTheOldestDraftWhenIdle(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	m, s := newManager(analyst)
	ctx := context.Background()
	first, _ := m.Create(ctx, "premier", "", "")
	time.Sleep(2 * time.Millisecond)
	m.Create(ctx, "second", "", "")

	id, err := m.PickUp(ctx)
	if err != nil || id != first.ID {
		t.Fatalf("PickUp = %q, %v, want the oldest draft %s", id, err, first.ID)
	}
	if got, _, _ := s.Get(ctx, first.ID); got.Status != Analyzing || !hasEvent(got, EventStatus, "relève") {
		t.Errorf("picked ticket = %s, events %+v", got.Status, got.Events)
	}
	if id, _ := m.PickUp(ctx); id != "" {
		t.Errorf("PickUp while a ticket is active = %q, want nothing", id)
	}
	close(analyst.proceed)
	waitTicket(t, s, first.ID, PlanReady)
	if id, _ := m.PickUp(ctx); id != "" {
		t.Errorf("PickUp while the first plan waits for approval = %q, want nothing", id)
	}
	m.Cancel(ctx, first.ID)
	if id, _ := m.PickUp(ctx); id == "" || id == first.ID {
		t.Errorf("PickUp after = %q, want the second draft", id)
	}

	empty, _ := newManager(&fakeAnalyst{})
	if id, err := empty.PickUp(ctx); id != "" || err != nil {
		t.Errorf("PickUp without drafts = %q, %v", id, err)
	}
}

// Un déploiement qui échoue toujours : relancé dans la limite du budget,
// jamais sans fin, jamais laissé à valider.
func TestManager_AutopilotDeployFailureIsRetriedWithinBudget(t *testing.T) {
	m, s, clock := retryManager(&fakeAnalyst{})
	set, _, dev, _ := claudeSet()
	dep := &fakeDeployer{err: errors.New("tests en échec après intégration de main")}
	m.Claude, m.Autopilot, m.Deployer, m.DeployPoll = set, true, dep, time.Millisecond
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	for i := 0; i < 5; i++ {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if got, _, _ := s.Get(ctx, tk.ID); got.Status == Failed {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		waitTicket(t, s, tk.ID, Failed)
		time.Sleep(10 * time.Millisecond) // l'événement d'échec suit le statut
		clock.Set(time.Now().Add(time.Duration(i+1) * 24 * time.Hour))
		m.PickUp(ctx)
	}
	if n := len(dep.Calls()); n != 1+m.AutoRetry {
		t.Errorf("deployed %d times, want 1 + %d retries", n, m.AutoRetry)
	}
	if r := dev.Requests(); !strings.Contains(r[len(r)-1].Feedback, "tests en échec après intégration") {
		t.Errorf("retry without the reason: %q", r[len(r)-1].Feedback)
	}
}

// Coupé entre deux étapes par un redémarrage : repris, pas laissé à
// valider.
func TestManager_AutopilotRecoversTicketsWaitingForNobody(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "p", Status: PlanReady})
	s.Create(ctx, Ticket{ID: "r", Status: Review})
	if n, err := m.RecoverOrphaned(ctx); n != 2 || err != nil {
		t.Fatalf("RecoverOrphaned = %d, %v", n, err)
	}
	if l, _ := s.List(ctx, Failed); len(l) != 2 {
		t.Errorf("%d failed tickets, want 2", len(l))
	}
}

const moduleTicketDiff = "diff --git a/go.mod b/go.mod\n+++ b/go.mod\n+require x\n+++ b/x_test.go\n+x"

func waitDeploys(dep *fakeDeployer, n int) {
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) < n && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
}

// Audit SEC-04 : un diff qui touche go.mod n'est jamais déployé seul, même
// en pilote automatique sans DeployHold ; le clic de l'utilisateur porte
// la validation jusqu'au déployeur.
func TestManager_AutopilotHoldsModuleChangesForValidation(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: moduleTicketDiff}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	var mu sync.Mutex
	var notified []Status
	m.OnStatus = func(t Ticket) {
		mu.Lock()
		defer mu.Unlock()
		notified = append(notified, t.Status)
	}
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Review)
	time.Sleep(20 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Fatal("a go.mod change was deployed without the user's validation")
	}
	got, _, _ := s.Get(ctx, tk.ID)
	found := false
	for _, e := range got.Events {
		found = found || (strings.Contains(e.Text, "go.mod") && strings.Contains(e.Text, "attend ta validation") && strings.Contains(e.Text, "make vuln"))
	}
	if !found {
		t.Errorf("thread does not say go.mod waits for validation (with make vuln, audit SEC-15): %+v", got.Events)
	}
	mu.Lock()
	sawReview := false
	for _, st := range notified {
		sawReview = sawReview || st == Review
	}
	mu.Unlock()
	if !sawReview {
		t.Errorf("user not notified: %v", notified)
	}
	if err := m.AcceptChanges(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
	if a := dep.Approved(); len(a) != 1 || !a[0] {
		t.Errorf("deploys after the click: %v, want one carrying the approval", a)
	}
}

// Ticket « Sécu sec04-detection-go-mod-prefixes-git » : avec
// diff.mnemonicPrefix (ou noprefix), les en-têtes du diff n'ont plus
// « a/ » « b/ ». Le contrôle SEC-04 lit la liste stable des fichiers, pas
// le texte du diff : go.mod est toujours retenu.
func TestManager_AutopilotHoldsModuleChangesWithoutGitPrefixes(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace = &fakeWorkspace{
		diff:  "diff --git c/go.mod i/go.mod\n--- c/go.mod\n+++ i/go.mod\n+require x\n+++ i/x_test.go\n+x",
		paths: []string{"go.mod", "x_test.go"},
	}
	m.Verifier = &fakeVerifier{results: []bool{true}}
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
		t.Fatal("a go.mod change was deployed without the user's validation (diff without a/ b/ prefixes)")
	}
	got, _, _ := s.Get(ctx, tk.ID)
	found := false
	for _, e := range got.Events {
		found = found || (strings.Contains(e.Text, "go.mod") && strings.Contains(e.Text, "attend ta validation"))
	}
	if !found {
		t.Errorf("thread does not say go.mod waits for validation: %+v", got.Events)
	}
}

// Sans liste des fichiers modifiés, le contrôle SEC-04 ne peut rien
// affirmer : le ticket ne part pas en service.
func TestManager_ChangedPathsErrorStopsBeforeDeployment(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace = &fakeWorkspace{diff: "diff --git a/x.go b/x.go\n+x\ndiff --git a/x_test.go b/x_test.go\n+x", pathsErr: errors.New("git en panne")}
	m.Verifier = &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Failed)
	time.Sleep(20 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Fatal("deployed although the changed files could not be listed")
	}
}

func TestManager_AutoDeployNeverCarriesModuleApproval(t *testing.T) {
	m, _ := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	waitDeploys(dep, 1)
	if a := dep.Approved(); len(a) != 1 || a[0] {
		t.Errorf("automatic deploys: %v, want one without approval", a)
	}
}

// Un refus du déployeur pour cause de module revient en revue, même en
// pilote automatique : un échec serait relancé et referait le même diff.
func TestManager_ModuleRefusalGoesBackToReviewEvenUnattended(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	dep := &fakeDeployer{refuseModule: true}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "d", Status: Deploying, Diff: moduleTicketDiff})
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
	got := waitTicket(t, s, "d", Review)
	if !hasEvent(got, EventError, "valide le diff") {
		t.Errorf("thread: %+v", got.Events)
	}
	if a := dep.Approved(); len(a) != 1 || a[0] {
		t.Errorf("unattended resume carried an approval: %v", a)
	}
}

// Sans pilote automatique, tout déploiement a été lancé par un clic : sa
// reprise après redémarrage garde la validation.
func TestManager_ResumedDeploymentKeepsApprovalWhenAttended(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "d", Status: Deploying, Diff: moduleTicketDiff})
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
	if a := dep.Approved(); len(a) != 1 || !a[0] {
		t.Errorf("resumed deploys: %v, want the approval kept", a)
	}
}

// Au redémarrage sans surveillance, un diff de module en revue attend
// légitimement l'utilisateur : il n'est pas passé en échec.
func TestManager_UnattendedRestartKeepsModuleReviewTickets(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "r", Status: Review, Diff: moduleTicketDiff})
	s.Create(ctx, Ticket{ID: "r2", Status: Review, Diff: "+++ b/x_test.go\n+x"})
	if n, err := m.RecoverOrphaned(ctx); n != 1 || err != nil {
		t.Fatalf("RecoverOrphaned = %d, %v, want 1", n, err)
	}
	if got, _, _ := s.Get(ctx, "r"); got.Status != Review {
		t.Errorf("module ticket = %s, want review", got.Status)
	}
	if got, _, _ := s.Get(ctx, "r2"); got.Status != Failed {
		t.Errorf("other ticket = %s, want failed", got.Status)
	}
}

// Ticket « Sécu sandbox-claude-project-settings-copie » : des réglages de
// Claude Code seraient chargés par les sessions suivantes — jamais mis en
// service sans le clic de l'utilisateur, comme go.mod (SEC-04).
const agentConfigTicketDiff = "diff --git a/.claude/settings.json b/.claude/settings.json\n+++ b/.claude/settings.json\n+{}\ndiff --git a/x_test.go b/x_test.go\n+++ b/x_test.go\n+x"

func TestManager_AutopilotHoldsAgentConfigChangesForValidation(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.Workspace, m.Verifier = &fakeWorkspace{diff: agentConfigTicketDiff}, &fakeVerifier{results: []bool{true}}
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
		t.Fatal("a .claude/settings.json change was deployed without the user's validation")
	}
	got, _, _ := s.Get(ctx, tk.ID)
	found := false
	for _, e := range got.Events {
		found = found || (strings.Contains(e.Text, ".claude/settings.json") && strings.Contains(e.Text, "attend ta validation"))
	}
	if !found {
		t.Errorf("thread does not say .claude/settings.json waits for validation: %+v", got.Events)
	}
	if err := m.AcceptChanges(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
	if a := dep.Approved(); len(a) != 1 || !a[0] {
		t.Errorf("deploys after the click: %v, want one carrying the approval", a)
	}
}

func TestManager_UnattendedRestartKeepsAgentConfigReviewTickets(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "r", Status: Review, Diff: agentConfigTicketDiff})
	if n, err := m.RecoverOrphaned(ctx); n != 0 || err != nil {
		t.Fatalf("RecoverOrphaned = %d, %v, want 0", n, err)
	}
	if got, _, _ := s.Get(ctx, "r"); got.Status != Review {
		t.Errorf("agent config ticket = %s, want review", got.Status)
	}
}

func TestManager_AgentConfigRefusalHoldsForApproval(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot = true
	dep := &fakeDeployer{refuseAgentConfig: true}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "d", Status: Deploying, Diff: agentConfigTicketDiff})
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	waitDeploys(dep, 1)
	got := waitTicket(t, s, "d", Review)
	if !hasEvent(got, EventError, "valide le diff") {
		t.Errorf("thread: %+v", got.Events)
	}
}

// Audit SEC-05 : sans authentification (DeployHold), le pilote automatique
// valide encore le plan et développe, mais le diff prêt attend
// l'utilisateur — jamais déployé seul.
func TestManager_AutopilotWithDeployHoldWaitsForValidation(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, dev, _ := claudeSet()
	m.Claude, m.Autopilot = set, true
	m.DeployHold = "authentification désactivée"
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	var mu sync.Mutex
	var notified []Status
	m.OnStatus = func(t Ticket) {
		mu.Lock()
		defer mu.Unlock()
		notified = append(notified, t.Status)
	}
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Review)
	time.Sleep(20 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Fatal("deployed without the user's validation")
	}
	if len(dev.Requests()) != 1 {
		t.Errorf("developer called %d times, want 1 (plan approved automatically)", len(dev.Requests()))
	}
	got, _, _ := s.Get(ctx, tk.ID)
	if !hasEvent(got, EventStatus, "Plan validé automatiquement") || !hasEvent(got, EventStatus, "attend ta validation") {
		t.Errorf("thread: %+v", got.Events)
	}
	mu.Lock()
	sawReview := false
	for _, st := range notified {
		sawReview = sawReview || st == Review
	}
	mu.Unlock()
	if !sawReview {
		t.Errorf("user not notified of the waiting diff: %v", notified)
	}
	if err := m.AcceptChanges(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Deploying)
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(dep.Calls()) != 1 {
		t.Errorf("validation did not deploy: %v", dep.Calls())
	}
}

// Sous DeployHold, un déploiement raté revient à la revue (quelqu'un
// valide), au lieu de l'échec du pilote automatique.
func TestManager_DeployHoldFailedDeployGoesBackToReview(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude, m.Autopilot, m.DeployHold = set, true, "authentification désactivée"
	m.Workspace, m.Verifier = &fakeWorkspace{diff: "+++ b/x_test.go\n+x"}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{err: errors.New("x")}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "auto", "besoin", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	waitTicket(t, s, tk.ID, Review)
	time.Sleep(20 * time.Millisecond)
	if err := m.AcceptChanges(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if got := waitTicket(t, s, tk.ID, Review); got.Status != Review {
		t.Errorf("status %s, want review", got.Status)
	}
}

// Sous DeployHold, un diff en revue attend l'utilisateur : un redémarrage
// ne le passe pas en échec.
func TestManager_DeployHoldKeepsReviewTicketsOnRestart(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	m.Autopilot, m.DeployHold = true, "authentification désactivée"
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "p", Status: PlanReady})
	s.Create(ctx, Ticket{ID: "r", Status: Review})
	if n, err := m.RecoverOrphaned(ctx); n != 1 || err != nil {
		t.Fatalf("RecoverOrphaned = %d, %v", n, err)
	}
	if got, _, _ := s.Get(ctx, "p"); got.Status != Failed {
		t.Errorf("p: %s, want failed", got.Status)
	}
	if got, _, _ := s.Get(ctx, "r"); got.Status != Review {
		t.Errorf("r: %s, want review", got.Status)
	}
}

// Audit SEC-15 : un diff qui modifie go.mod rappelle de lancer `make vuln`
// avant de le valider, avec ou sans pilote automatique.
func TestManager_ModuleDiffWithoutAutopilotMentionsVuln(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	set, _, _, _ := claudeSet()
	m.Claude = set
	m.Workspace, m.Verifier = &fakeWorkspace{diff: moduleTicketDiff}, &fakeVerifier{results: []bool{true}}
	dep := &fakeDeployer{}
	m.Deployer, m.DeployPoll = dep, time.Millisecond
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "manuel", "besoin", "", AgentClaude)
	if err := m.StartAnalysis(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, PlanReady)
	if err := m.ApprovePlan(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Review)
	time.Sleep(20 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Fatal("deployed without the user's validation")
	}
	got, _, _ := s.Get(ctx, tk.ID)
	found := false
	for _, e := range got.Events {
		found = found || (strings.Contains(e.Text, "go.mod") && strings.Contains(e.Text, "make vuln"))
	}
	if !found {
		t.Errorf("thread does not ask to run make vuln: %+v", got.Events)
	}
}
