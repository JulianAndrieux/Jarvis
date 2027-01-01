package tickets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// --- Jalon 30 : accepter le diff le déploie ---

type fakeDeployer struct {
	mu    sync.Mutex
	err   error
	calls []string
	// approved : chaque appel portait-il la validation de l'utilisateur
	// pour les fichiers de module (audit SEC-04) ?
	approved []bool
	// refuseModule : refuse, comme deploy.Deployer, un appel sans
	// validation.
	refuseModule bool
	// refuseAgentConfig : refuse, comme deploy.Deployer, des réglages de
	// Claude Code sans validation.
	refuseAgentConfig bool
	// refuseGitAttributes : refuse, comme deploy.Deployer, un
	// .gitattributes sans validation.
	refuseGitAttributes bool
}

func (d *fakeDeployer) Deploy(ctx context.Context, id string, onStep func(text, detail string)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, id)
	d.approved = append(d.approved, ModuleChangesApproved(ctx))
	if d.refuseModule && !ModuleChangesApproved(ctx) {
		return fmt.Errorf("%w : la branche modifie go.mod", ErrModuleChangeNeedsApproval)
	}
	if d.refuseAgentConfig && !ModuleChangesApproved(ctx) {
		return fmt.Errorf("%w : la branche modifie .claude/settings.json", ErrAgentConfigNeedsApproval)
	}
	if d.refuseGitAttributes && !ModuleChangesApproved(ctx) {
		return fmt.Errorf("%w : la branche modifie .gitattributes", ErrGitAttributesNeedsApproval)
	}
	onStep("Vérification complète réussie", "ok")
	return d.err
}

func (d *fakeDeployer) Approved() []bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]bool(nil), d.approved...)
}

func (d *fakeDeployer) Calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func reviewTicket(t *testing.T, dep Deployer) (*Manager, *FakeStore, *fakeWorkspace, Ticket) {
	t.Helper()
	ws := &fakeWorkspace{diff: "+x"}
	m, s, tk := approvedTicket(t, &fakeDeveloper{summaries: []string{"fait"}}, ws, &fakeVerifier{results: []bool{true}})
	m.Deployer = dep
	m.DeployPoll = 10 * time.Millisecond
	m.ApprovePlan(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Review)
	return m, s, ws, tk
}

func hasEvent(tk Ticket, kind EventKind, substr string) bool {
	for _, e := range tk.Events {
		if e.Kind == kind && strings.Contains(e.Text+"\n"+e.Detail, substr) {
			return true
		}
	}
	return false
}

func TestManager_AcceptDeploysAndRecordsSteps(t *testing.T) {
	dep := &fakeDeployer{}
	m, s, _, tk := reviewTicket(t, dep)
	if err := m.AcceptChanges(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	got, _, _ := s.Get(context.Background(), tk.ID)
	// Le vrai déployeur remplace le processus ; c'est la nouvelle version
	// qui confirme. Ici le ticket attend cette confirmation.
	if got.Status != Deploying || !hasEvent(got, EventStep, "Vérification complète réussie") {
		t.Errorf("status %s, events %+v", got.Status, got.Events)
	}
	if !got.Status.Active() {
		t.Error("a deploying ticket is active (the page polls)")
	}
}

func TestManager_DeployFailureReturnsToReview(t *testing.T) {
	dep := &fakeDeployer{err: errors.New("conflit avec main dans a.go")}
	m, s, _, tk := reviewTicket(t, dep)
	m.AcceptChanges(context.Background(), tk.ID)
	got := waitTicket(t, s, tk.ID, Review)
	if !hasEvent(got, EventError, "conflit avec main dans a.go") {
		t.Errorf("events = %+v", got.Events)
	}
}

// Le redémarrage couperait un document en cours de traitement ou un autre
// ticket : le déploiement attend, et le dit.
func TestManager_DeployWaitsUntilIdle(t *testing.T) {
	dep := &fakeDeployer{}
	m, s, _, tk := reviewTicket(t, dep)
	var mu sync.Mutex
	busy := "1 document en cours de traitement"
	m.Busy = func(ctx context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		return busy
	}
	m.AcceptChanges(context.Background(), tk.ID)
	time.Sleep(80 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Fatal("deployed while busy")
	}
	got, _, _ := s.Get(context.Background(), tk.ID)
	if !hasEvent(got, EventStatus, "1 document en cours de traitement") {
		t.Errorf("waiting not reported: %+v", got.Events)
	}
	mu.Lock()
	busy = ""
	mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(dep.Calls()) != 1 {
		t.Error("not deployed once idle")
	}
}

// Au démarrage de la nouvelle version : confirmation, copie supprimée.
func TestManager_ConfirmDeployment(t *testing.T) {
	m, s, ws, tk := reviewTicket(t, &fakeDeployer{})
	m.AcceptChanges(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	if err := m.ConfirmDeployment(context.Background(), tk.ID, "abc1234def"); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(context.Background(), tk.ID)
	if got.Status != Deployed || !hasEvent(got, EventStatus, "abc1234") {
		t.Errorf("status %s, events %+v", got.Status, got.Events)
	}
	if len(ws.discarded) != 1 || ws.discarded[0] != tk.ID {
		t.Errorf("workspace not discarded: %v", ws.discarded)
	}
}

func TestManager_DeploymentRolledBack(t *testing.T) {
	m, s, _, tk := reviewTicket(t, &fakeDeployer{})
	m.AcceptChanges(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	if err := m.DeploymentRolledBack(context.Background(), tk.ID, "arrêt au démarrage (exit 2)"); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(context.Background(), tk.ID)
	if got.Status != Review || !hasEvent(got, EventError, "exit 2") {
		t.Errorf("status %s, events %+v", got.Status, got.Events)
	}
}

// Sans déployeur configuré, accepter reste une simple validation.
func TestManager_AcceptWithoutDeployerJustAccepts(t *testing.T) {
	m, s, _, tk := reviewTicket(t, nil)
	m.Deployer = nil
	m.AcceptChanges(context.Background(), tk.ID)
	if got, _, _ := s.Get(context.Background(), tk.ID); got.Status != Accepted {
		t.Errorf("status = %s", got.Status)
	}
}

func TestManager_RecoverOrphanedDeployment(t *testing.T) {
	dep := &fakeDeployer{}
	m, s, _, tk := reviewTicket(t, dep)
	m.AcceptChanges(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	// Deploy a commencé (la marque est posée avant l'appel) : c'est un
	// déploiement réellement interrompu, pas une simple attente.
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n, err := m.RecoverOrphaned(context.Background()); err != nil || n != 1 {
		t.Fatalf("RecoverOrphaned() = %d, %v", n, err)
	}
	got, _, _ := s.Get(context.Background(), tk.ID)
	if got.Status != Review || !hasEvent(got, EventError, "Déploiement interrompu") {
		t.Errorf("status %s, events %+v", got.Status, got.Events)
	}
	time.Sleep(50 * time.Millisecond)
	if len(dep.Calls()) != 1 {
		t.Errorf("Deployer called again: %v", dep.Calls())
	}
}

func TestCanTransition_DeploymentPhase(t *testing.T) {
	for _, c := range []struct{ from, to Status }{{Review, Deploying}, {Accepted, Deploying}, {Deploying, Deployed}, {Deploying, Review}} {
		if !CanTransition(c.from, c.to) {
			t.Errorf("%s -> %s refused", c.from, c.to)
		}
	}
	for _, c := range []struct{ from, to Status }{{Deployed, Developing}, {Deployed, Cancelled}, {Deploying, Cancelled}, {PlanApproved, Deploying}} {
		if CanTransition(c.from, c.to) {
			t.Errorf("%s -> %s allowed", c.from, c.to)
		}
	}
}

// Un ticket accepté avant le jalon 30 (ou sans déployeur) se déploie
// ensuite à la demande.
func TestManager_StartDeploymentFromAccepted(t *testing.T) {
	m, s, _, tk := reviewTicket(t, nil)
	m.AcceptChanges(context.Background(), tk.ID)
	if err := m.StartDeployment(context.Background(), tk.ID); err == nil {
		t.Error("StartDeployment without a deployer must fail")
	}
	dep := &fakeDeployer{}
	m.Deployer = dep
	if err := m.StartDeployment(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Deploying)
	deadline := time.Now().Add(2 * time.Second)
	for len(dep.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(dep.Calls()) != 1 {
		t.Error("not deployed")
	}
}

// --- Reprise des déploiements qui n'avaient fait qu'attendre le calme ---

// confirmingDeployer simule un déploiement réussi : la nouvelle version
// confirme. Il note les appels simultanés et si la marque « Deploy a
// commencé » était posée avant l'appel.
type confirmingDeployer struct {
	m           *Manager
	delay       time.Duration
	mu          sync.Mutex
	calls       []string
	seenStarted []bool
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
}

func (d *confirmingDeployer) Deploy(ctx context.Context, id string, onStep func(text, detail string)) error {
	n := d.inFlight.Add(1)
	defer d.inFlight.Add(-1)
	for {
		max := d.maxInFlight.Load()
		if n <= max || d.maxInFlight.CompareAndSwap(max, n) {
			break
		}
	}
	tk, _, _ := d.m.Store.Get(ctx, id)
	d.mu.Lock()
	d.calls = append(d.calls, id)
	d.seenStarted = append(d.seenStarted, !tk.DeployStartedAt.IsZero())
	d.mu.Unlock()
	time.Sleep(d.delay)
	onStep("Vérification complète réussie", "")
	return d.m.ConfirmDeployment(ctx, id, "abc1234def")
}

func (d *confirmingDeployer) Calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func (d *confirmingDeployer) SeenStarted() []bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]bool(nil), d.seenStarted...)
}

func seedDeploying(t *testing.T, s *FakeStore, id string, created, started time.Time) {
	t.Helper()
	if err := s.Create(context.Background(), Ticket{ID: id, Title: id, Status: Deploying, CreatedAt: created, DeployStartedAt: started}); err != nil {
		t.Fatal(err)
	}
}

const interruptedMsg = "Déploiement interrompu par un redémarrage de l'application — vérifie main (git log) avant de relancer."

func TestManager_RecoverOrphaned_ResumesDeploymentThatOnlyWaited(t *testing.T) {
	for _, autopilot := range []bool{false, true} {
		t.Run(map[bool]string{false: "sans pilote", true: "pilote automatique"}[autopilot], func(t *testing.T) {
			m, s := newManager(&fakeAnalyst{})
			m.Autopilot = autopilot
			dep := &confirmingDeployer{m: m}
			m.Deployer = dep
			m.DeployPoll = 10 * time.Millisecond
			seedDeploying(t, s, "a", time.Now(), time.Time{})

			if n, err := m.RecoverOrphaned(context.Background()); err != nil || n != 1 {
				t.Fatalf("RecoverOrphaned() = %d, %v", n, err)
			}
			got := waitTicket(t, s, "a", Deployed)
			if c := dep.Calls(); len(c) != 1 || c[0] != "a" {
				t.Errorf("Deploy calls = %v", c)
			}
			if !hasEvent(got, EventStatus, "repris après redémarrage") {
				t.Errorf("no resume event: %+v", got.Events)
			}
			if hasEvent(got, EventError, "Déploiement interrompu") {
				t.Errorf("sent back to review: %+v", got.Events)
			}
			if seen := dep.SeenStarted(); len(seen) != 1 || !seen[0] {
				t.Errorf("start mark not set before Deploy: %v", seen)
			}
		})
	}
}

func TestManager_RecoverOrphaned_StartedDeploymentGoesBackToReview(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	dep := &confirmingDeployer{m: m}
	m.Deployer = dep
	m.DeployPoll = 10 * time.Millisecond
	seedDeploying(t, s, "a", time.Now(), time.Now().Add(-time.Minute))

	if n, err := m.RecoverOrphaned(context.Background()); err != nil || n != 1 {
		t.Fatalf("RecoverOrphaned() = %d, %v", n, err)
	}
	got := waitTicket(t, s, "a", Review)
	if !hasEvent(got, EventError, interruptedMsg) {
		t.Errorf("events = %+v", got.Events)
	}
	time.Sleep(50 * time.Millisecond)
	if len(dep.Calls()) != 0 {
		t.Errorf("Deployer called again: %v", dep.Calls())
	}
}

func TestManager_RecoverOrphaned_ResumesWaitingDeploymentsOneByOne(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	dep := &confirmingDeployer{m: m, delay: 30 * time.Millisecond}
	m.Deployer = dep
	m.DeployPoll = 10 * time.Millisecond
	now := time.Now()
	seedDeploying(t, s, "b", now.Add(-time.Minute), time.Time{})
	seedDeploying(t, s, "a", now.Add(-2*time.Minute), time.Time{})

	if n, err := m.RecoverOrphaned(context.Background()); err != nil || n != 2 {
		t.Fatalf("RecoverOrphaned() = %d, %v", n, err)
	}
	for _, id := range []string{"a", "b"} {
		got := waitTicket(t, s, id, Deployed)
		if !hasEvent(got, EventStatus, "repris après redémarrage") {
			t.Errorf("%s: no resume event: %+v", id, got.Events)
		}
	}
	if max := dep.maxInFlight.Load(); max != 1 {
		t.Errorf("simultaneous Deploy calls = %d, want 1", max)
	}
	if c := dep.Calls(); len(c) != 2 || c[0] != "a" || c[1] != "b" {
		t.Errorf("Deploy order = %v, want [a b] (oldest first)", c)
	}
}

func TestManager_RecoverOrphaned_WaitingDeploymentWithoutDeployerGoesBackToReview(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	seedDeploying(t, s, "a", time.Now(), time.Time{})
	if n, err := m.RecoverOrphaned(context.Background()); err != nil || n != 1 {
		t.Fatalf("RecoverOrphaned() = %d, %v", n, err)
	}
	got := waitTicket(t, s, "a", Review)
	if !hasEvent(got, EventError, "déploiement n'est plus configuré") {
		t.Errorf("events = %+v", got.Events)
	}
}

func TestManager_DeployMarksStartBeforeDeployer(t *testing.T) {
	dep := &confirmingDeployer{}
	m, s, _, tk := reviewTicket(t, dep)
	dep.m = m
	if err := m.AcceptChanges(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Deployed)
	if seen := dep.SeenStarted(); len(seen) != 1 || !seen[0] {
		t.Errorf("start mark not set before Deploy: %v", seen)
	}
}

// Le scénario réel du 20/12/2026 : un déploiement échoue (marque posée),
// est relancé, attend le calme quand l'application redémarre — il doit
// être repris, pas renvoyé en revue à cause de l'ancienne marque.
func TestManager_NewDeploymentClearsPreviousStartMark(t *testing.T) {
	m, s, _, tk := reviewTicket(t, &fakeDeployer{err: errors.New("conflit")})
	ctx := context.Background()
	m.AcceptChanges(ctx, tk.ID)
	got := waitTicket(t, s, tk.ID, Review)
	if got.DeployStartedAt.IsZero() {
		t.Fatal("failed deployment: start mark not set")
	}

	var mu sync.Mutex
	busy := "occupé"
	m.Busy = func(ctx context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		return busy
	}
	m.Deployer = &fakeDeployer{}
	if err := m.AcceptChanges(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, _, _ = s.Get(ctx, tk.ID)
		if hasEvent(got, EventStatus, "Déploiement en attente : occupé") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("waiting not reported: %+v", got.Events)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got.Status != Deploying || !got.DeployStartedAt.IsZero() {
		t.Fatalf("status %s, start mark %v (want Deploying, cleared)", got.Status, got.DeployStartedAt)
	}

	// Redémarrage : une nouvelle instance sur le même store.
	dep2 := &confirmingDeployer{}
	m2 := &Manager{Store: s, Deployer: dep2, DeployPoll: 10 * time.Millisecond}
	dep2.m = m2
	if _, err := m2.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	got = waitTicket(t, s, tk.ID, Deployed)
	if !hasEvent(got, EventStatus, "repris après redémarrage") {
		t.Errorf("events = %+v", got.Events)
	}
	mu.Lock()
	busy = ""
	mu.Unlock()
}
