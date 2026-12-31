package tickets

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakePusher struct {
	err    error
	pushes int
}

func (p *fakePusher) Push(ctx context.Context) (string, error) {
	p.pushes++
	return "abc1234ffff", p.err
}

func deployedTicket(t *testing.T) (*Manager, *FakeStore, Ticket) {
	t.Helper()
	m, s, _, tk := reviewTicket(t, &fakeDeployer{})
	m.AcceptChanges(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	if err := m.ConfirmDeployment(context.Background(), tk.ID, "abc1234ffff"); err != nil {
		t.Fatal(err)
	}
	return m, s, tk
}

func TestManager_PushDeployedTicket(t *testing.T) {
	m, s, tk := deployedTicket(t)
	p := &fakePusher{}
	m.Pusher = p
	if err := m.Push(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(context.Background(), tk.ID)
	if got.Pushed != "abc1234ffff" || !hasEvent(got, EventStatus, "Poussé vers GitHub") {
		t.Errorf("pushed %q, events %+v", got.Pushed, got.Events)
	}
}

// Un refus (GitHub a avancé, pas de réseau) s'affiche dans le fil ; le
// ticket reste déployé, on peut réessayer.
func TestManager_PushFailureIsReported(t *testing.T) {
	m, s, tk := deployedTicket(t)
	m.Pusher = &fakePusher{err: errors.New("GitHub a des commits que main n'a pas")}
	if err := m.Push(context.Background(), tk.ID); err != nil {
		t.Fatalf("Push() = %v, want the failure recorded in the thread", err)
	}
	got, _, _ := s.Get(context.Background(), tk.ID)
	if got.Status != Deployed || got.Pushed != "" || !hasEvent(got, EventError, "GitHub a des commits") {
		t.Errorf("status %s pushed %q events %+v", got.Status, got.Pushed, got.Events)
	}
}

func TestManager_PushOnlyDeployedTickets(t *testing.T) {
	m, _, _, tk := reviewTicket(t, &fakeDeployer{})
	p := &fakePusher{}
	m.Pusher = p
	if err := m.Push(context.Background(), tk.ID); err == nil || p.pushes != 0 {
		t.Errorf("push of a ticket in review: err=%v pushes=%d", err, p.pushes)
	}
	m.Pusher = nil
	if err := m.Push(context.Background(), tk.ID); err == nil {
		t.Error("push without a pusher must fail")
	}
}

// Après un déploiement confirmé, main part seul vers GitHub.
func TestManager_AutoPushAfterDeployment(t *testing.T) {
	m, s, _, tk := reviewTicket(t, &fakeDeployer{})
	m.Pusher, m.AutoPush = &fakePusher{}, true
	ctx := context.Background()
	m.AcceptChanges(ctx, tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	if err := m.ConfirmDeployment(ctx, tk.ID, "abc1234ffff"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got, _, _ := s.Get(ctx, tk.ID); got.Pushed != "" {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Error("main not pushed after the deployment")
}

func TestTicket_SummaryAndPushFailed(t *testing.T) {
	tk := Ticket{Events: []Event{{Kind: EventPlan, Text: "Plan proposé"}, {Kind: EventPlan, Text: summaryPrefix + "premier"}, {Kind: EventPlan, Text: summaryPrefix + "second"}, {Kind: EventError, Text: pushFailedText}}}
	if tk.Summary() != "second" || !tk.PushFailed() {
		t.Errorf("summary %q, push failed %v", tk.Summary(), tk.PushFailed())
	}
	tk.Pushed = "abc"
	if tk.PushFailed() || (Ticket{}).Summary() != "" {
		t.Error("pushed ticket reported as failed, or summary invented")
	}
}

// Audit SEC-05 : sans authentification, main ne part pas seul vers GitHub ;
// le bouton reste possible.
func TestManager_NoAutoPushWithDeployHold(t *testing.T) {
	m, s, _, tk := reviewTicket(t, &fakeDeployer{})
	p := &fakePusher{}
	m.Pusher, m.AutoPush, m.DeployHold = p, true, "authentification désactivée"
	ctx := context.Background()
	m.AcceptChanges(ctx, tk.ID)
	waitTicket(t, s, tk.ID, Deploying)
	if err := m.ConfirmDeployment(ctx, tk.ID, "abc1234ffff"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	got, _, _ := s.Get(ctx, tk.ID)
	if p.pushes != 0 || got.Pushed != "" {
		t.Fatalf("pushed automatically: %d, %q", p.pushes, got.Pushed)
	}
	if !hasEvent(got, EventStatus, "Pas d'envoi automatique vers GitHub") {
		t.Errorf("thread does not say it: %+v", got.Events)
	}
	if err := m.Push(ctx, tk.ID); err != nil || p.pushes != 1 {
		t.Errorf("manual push: %v, %d", err, p.pushes)
	}
}
