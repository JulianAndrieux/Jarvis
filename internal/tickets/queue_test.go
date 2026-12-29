package tickets

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// Décision de l'utilisateur (29/12/2026) : un ticket à la fois, y compris
// quand il en lance plusieurs à la main.
func TestManager_SecondStartIsQueuedThenRunsWhenFree(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	m, s := newManager(analyst)
	ctx := context.Background()
	first, _ := m.Create(ctx, "premier", "", "")
	second, _ := m.Create(ctx, "second", "", "")
	if err := m.StartAnalysis(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.StartAnalysis(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, second.ID)
	if got.Status != Queued || got.PausedStage != Analyzing || !hasEvent(got, EventStatus, "« premier » passe d'abord") {
		t.Fatalf("second = %s (%s), events %+v", got.Status, got.PausedStage, got.Events)
	}
	close(analyst.proceed)
	waitTicket(t, s, first.ID, PlanReady)
	if len(analyst.Requests()) != 1 {
		t.Errorf("%d analyses, want only the first", len(analyst.Requests()))
	}

	// Un ticket qui attend une validation occupe encore la file.
	if id, err := m.PickUp(ctx); id != "" || err != nil {
		t.Errorf("PickUp while a plan waits = %q, %v", id, err)
	}
	if err := m.Cancel(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if id, err := m.PickUp(ctx); id != second.ID || err != nil {
		t.Fatalf("PickUp once free = %q, %v, want %s", id, err, second.ID)
	}
	waitTicket(t, s, second.ID, PlanReady)
}

// Des lancements simultanés ne donnent jamais deux agents au travail.
func TestManager_ConcurrentStartsRunOnlyOne(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	m, s := newManager(analyst)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		tk, _ := m.Create(ctx, "t", "", "")
		wg.Add(1)
		go func() { defer wg.Done(); m.StartAnalysis(ctx, tk.ID) }()
	}
	wg.Wait()
	active, _ := s.List(ctx, Analyzing)
	queued, _ := s.List(ctx, Queued)
	if len(active) != 1 || len(queued) != 7 {
		t.Errorf("%d active, %d queued, want 1 and 7", len(active), len(queued))
	}
}

// Une demande de changements mise en file garde son retour.
func TestManager_QueuedDevelopmentKeepsFeedback(t *testing.T) {
	dev := &fakeDeveloper{summaries: []string{"fait"}}
	m, s, tk := approvedTicket(t, dev, &fakeWorkspace{diff: "+x"}, &fakeVerifier{results: []bool{true}})
	ctx := context.Background()
	m.ApprovePlan(ctx, tk.ID)
	waitTicket(t, s, tk.ID, Review)
	other := Ticket{ID: "other", Title: "autre", Status: Developing, CreatedAt: time.Now()}
	s.Create(ctx, other)
	if err := m.RequestChanges(ctx, tk.ID, "renomme le bouton"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, tk.ID); got.Status != Queued {
		t.Fatalf("status = %s, want queued", got.Status)
	}
	other.Status = Failed
	s.Update(ctx, other)
	if id, err := m.PickUp(ctx); id != tk.ID || err != nil {
		t.Fatalf("PickUp = %q, %v", id, err)
	}
	waitTicket(t, s, tk.ID, Review)
	if r := dev.Requests(); len(r) != 2 || !strings.Contains(r[1].Feedback, "renomme le bouton") {
		t.Errorf("requests = %+v", r)
	}
}

// Un développement interrompu est commité sur la branche du ticket.
func TestManager_InterruptedDevelopmentIsCommitted(t *testing.T) {
	ws := &fakeWorkspace{diff: "+x"}
	m, s, tk := approvedTicket(t, &fakeDeveloper{err: errors.New("coupé")}, ws, &fakeVerifier{results: []bool{true}})
	m.ApprovePlan(context.Background(), tk.ID)
	waitTicket(t, s, tk.ID, Failed)
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if len(ws.commits) == 0 || !strings.HasPrefix(ws.commits[len(ws.commits)-1], "WIP ticket "+tk.ID) {
		t.Errorf("commits = %q, want a WIP commit", ws.commits)
	}
	if ws.merges != 1 {
		t.Errorf("main integrated %d times, want 1", ws.merges)
	}
}

// Les conflits avec main vont au développeur, et un marqueur oublié
// n'atteint jamais la revue.
func TestManager_ConflictsWithMainAreGivenToTheDeveloper(t *testing.T) {
	dev := &fakeDeveloper{summaries: []string{"fait"}}
	ws := &fakeWorkspace{diff: "+++ b/CLAUDE.md\n+" + strings.Repeat("<", 7) + " HEAD\n+x", conflicts: []string{"CLAUDE.md"}}
	m, s, tk := approvedTicket(t, dev, ws, &fakeVerifier{results: []bool{true}})
	m.ApprovePlan(context.Background(), tk.ID)
	got := waitTicket(t, s, tk.ID, Failed)
	if r := dev.Requests(); len(r) != 2 || !strings.Contains(r[0].Feedback, "CLAUDE.md") || !strings.Contains(r[1].Feedback, "marqueurs") {
		t.Errorf("requests = %+v", r)
	}
	if !hasEvent(got, EventError, "Marqueurs de conflit") {
		t.Errorf("events = %+v", got.Events)
	}
}

func TestCurrent_PrefersTheActiveTicket(t *testing.T) {
	list := []Ticket{{ID: "f", Status: Failed}, {ID: "r", Status: Review}, {ID: "a", Status: Developing}}
	if cur, ok := Current(list); !ok || cur.ID != "a" {
		t.Errorf("Current = %s, %v", cur.ID, ok)
	}
	if _, ok := Current([]Ticket{{Status: Failed}, {Status: Draft}, {Status: Queued}, {Status: Deployed}}); ok {
		t.Error("failed, draft, queued and deployed tickets must not hold the queue")
	}
}
